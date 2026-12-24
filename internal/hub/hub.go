package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  64 * 1024,
	WriteBufferSize: 64 * 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type pluginConn struct {
	fileKey     string
	fileName    string
	pageName    string
	connectedAt time.Time
	revision    atomic.Uint64
	conn        *websocket.Conn
	writeMu     sync.Mutex
	cmdMu       sync.Mutex // serializes commands per file_key
	pendingMu   sync.Mutex
	pending     map[string]chan protocol.Response
	closed      atomic.Bool
}

func isWriteOp(op string) bool {
	switch op {
	case "execute", "update_nodes", "delete_nodes":
		return true
	default:
		return false
	}
}

func (p *pluginConn) close() {
	if p.closed.CompareAndSwap(false, true) {
		_ = p.conn.Close()
		p.pendingMu.Lock()
		for id, ch := range p.pending {
			ch <- protocol.NewErrorResponse(id, protocol.CodePluginDisconnected, "Figma plugin disconnected while request was in flight.", "Re-open the figma-mcp plugin in Figma Desktop.")
			close(ch)
			delete(p.pending, id)
		}
		p.pendingMu.Unlock()
	}
}

func (p *pluginConn) send(req protocol.Request) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.conn.WriteJSON(req)
}

func (p *pluginConn) ping() error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(2*time.Second))
}

type Hub struct {
	cfg    config.Config
	logger *log.Logger

	mu         sync.RWMutex
	plugins    map[string]*pluginConn
	activeFile string
	wsPort     atomic.Int32
	startedAt  time.Time

	proxyConns atomic.Int32
	lastActive atomic.Int64 // unix nano

	lock *FileLock
}

func New(cfg config.Config) (*Hub, error) {
	if err := os.MkdirAll(cfg.BaseDir, 0o700); err != nil {
		return nil, fmt.Errorf("create base dir: %w", err)
	}
	logFile, err := os.OpenFile(cfg.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	var logger *log.Logger
	if err == nil {
		logger = log.New(logFile, "[figma-mcp-hub] ", log.LstdFlags|log.Lmicroseconds)
	} else {
		logger = log.New(os.Stderr, "[figma-mcp-hub] ", log.LstdFlags|log.Lmicroseconds)
	}

	h := &Hub{
		cfg:       cfg,
		logger:    logger,
		plugins:   make(map[string]*pluginConn),
		startedAt: time.Now().UTC(),
	}
	h.touch()
	return h, nil
}

func (h *Hub) touch() {
	h.lastActive.Store(time.Now().UnixNano())
}

func (h *Hub) WSPort() int {
	return int(h.wsPort.Load())
}

func (h *Hub) SetActiveFile(fileKey string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.plugins[fileKey]; !ok {
		return fmt.Errorf("file %q is not connected", fileKey)
	}
	h.activeFile = fileKey
	return nil
}

func (h *Hub) StatusSnapshot() map[string]any {
	h.mu.RLock()
	defer h.mu.RUnlock()

	files := make([]protocol.ConnectedFile, 0, len(h.plugins))
	for key, p := range h.plugins {
		files = append(files, protocol.ConnectedFile{
			FileKey:     key,
			FileName:    p.fileName,
			PageName:    p.pageName,
			ConnectedAt: p.connectedAt.Format(time.RFC3339),
			Active:      key == h.activeFile,
			Revision:    p.revision.Load(),
		})
	}
	return map[string]any{
		"hub_running":      true,
		"pid":              os.Getpid(),
		"ws_port":          h.WSPort(),
		"socket_path":      h.cfg.SocketPath,
		"protocol_version": protocol.Version,
		"active_file":      h.activeFile,
		"connected_files":  files,
		"proxy_count":      h.proxyConns.Load(),
	}
}

func (h *Hub) Run(ctx context.Context) error {
	lock, err := AcquireLock(h.cfg.LockPath)
	if err != nil {
		return err
	}
	h.lock = lock
	defer lock.Release()

	// Remove stale socket if present.
	_ = os.Remove(h.cfg.SocketPath)
	if err := os.MkdirAll(filepath.Dir(h.cfg.SocketPath), 0o700); err != nil {
		return fmt.Errorf("create socket dir: %w", err)
	}
	ipcLn, err := net.Listen("unix", h.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("listen unix socket: %w", err)
	}
	defer func() {
		_ = ipcLn.Close()
		_ = os.Remove(h.cfg.SocketPath)
		_ = os.Remove(h.cfg.MetaPath)
	}()

	wsLns, wsPort, err := h.listenWSPort()
	if err != nil {
		return err
	}
	h.wsPort.Store(int32(wsPort))
	if err := h.writeMeta(wsPort); err != nil {
		h.logger.Printf("warning: write meta failed: %v", err)
	}
	h.logger.Printf("hub started pid=%d ws_port=%d socket=%s", os.Getpid(), wsPort, h.cfg.SocketPath)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", h.handleWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h.StatusSnapshot())
	})
	httpSrv := &http.Server{Handler: mux}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	for _, ln := range wsLns {
		ln := ln
		go func() {
			if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				h.logger.Printf("ws server error on %s: %v", ln.Addr(), err)
			}
		}()
	}

	go h.acceptIPC(runCtx, ipcLn)
	go h.idleWatcher(runCtx, cancel)

	<-runCtx.Done()

	h.logger.Printf("hub shutting down")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	_ = httpSrv.Shutdown(shutCtx)

	h.mu.Lock()
	for k, p := range h.plugins {
		p.close()
		delete(h.plugins, k)
	}
	h.mu.Unlock()
	return nil
}

func (h *Hub) listenWSPort() ([]net.Listener, int, error) {
	var lastErr error
	for port := h.cfg.WSPortStart; port <= h.cfg.WSPortEnd; port++ {
		ln4, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			lastErr = err
			continue
		}
		lns := []net.Listener{ln4}
		// Also bind IPv6 loopback so macOS `localhost` (which includes ::1) always resolves cleanly.
		if ln6, err := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port)); err == nil {
			lns = append(lns, ln6)
		}
		return lns, port, nil
	}
	return nil, 0, fmt.Errorf("no free WS port in %d-%d: %w", h.cfg.WSPortStart, h.cfg.WSPortEnd, lastErr)
}

func (h *Hub) writeMeta(wsPort int) error {
	meta := protocol.HubMeta{
		PID:             os.Getpid(),
		WSPort:          wsPort,
		SocketPath:      h.cfg.SocketPath,
		ProtocolVersion: protocol.Version,
		StartedAt:       h.startedAt.Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(h.cfg.MetaPath, raw, 0o600)
}

func (h *Hub) idleWatcher(ctx context.Context, cancel context.CancelFunc) {
	if h.cfg.IdleTimeout <= 0 {
		return
	}
	interval := h.cfg.IdleTimeout / 4
	if interval < 20*time.Millisecond {
		interval = 20 * time.Millisecond
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.mu.RLock()
			pluginCount := len(h.plugins)
			h.mu.RUnlock()
			if pluginCount > 0 || h.proxyConns.Load() > 0 {
				h.touch()
				continue
			}
			idleFor := time.Since(time.Unix(0, h.lastActive.Load()))
			if idleFor >= h.cfg.IdleTimeout {
				h.logger.Printf("idle timeout (%v) reached with 0 proxies and 0 plugins; exiting", idleFor)
				cancel()
				return
			}
		}
	}
}

func (h *Hub) acceptIPC(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		go h.handleIPCConn(ctx, conn)
	}
}

func (h *Hub) handleIPCConn(ctx context.Context, conn net.Conn) {
	h.proxyConns.Add(1)
	h.touch()
	defer func() {
		if r := recover(); r != nil {
			h.logger.Printf("panic in IPC handler: %v", r)
		}
		h.proxyConns.Add(-1)
		h.touch()
		_ = conn.Close()
	}()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), protocol.MaxWSMessage)
	enc := json.NewEncoder(conn)

	for scanner.Scan() {
		h.touch()
		var req protocol.Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = enc.Encode(protocol.NewErrorResponse("", protocol.CodeInvalidParams, fmt.Sprintf("invalid JSON request: %v", err), ""))
			continue
		}
		resp := h.Dispatch(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			h.logger.Printf("panic in WS handler: %v", rec)
		}
	}()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.logger.Printf("ws upgrade failed: %v", err)
		return
	}
	conn.SetReadLimit(protocol.MaxWSMessage)

	var hello protocol.HelloMessage
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := conn.ReadJSON(&hello); err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	if err := protocol.ValidateVersion(hello.ProtocolVersion); err != nil {
		resp := protocol.NewErrorResponse(
			"",
			protocol.CodeProtocolMismatch,
			err.Error(),
			"Rebuild and reload the Figma plugin from plugin/manifest.json.",
		)
		_ = conn.WriteJSON(resp)
		_ = conn.Close()
		return
	}

	if hello.FileKey == "" {
		hello.FileKey = "default"
	}

	pc := &pluginConn{
		fileKey:     hello.FileKey,
		fileName:    hello.FileName,
		pageName:    hello.PageName,
		connectedAt: time.Now().UTC(),
		conn:        conn,
		pending:     make(map[string]chan protocol.Response),
	}
	pc.revision.Store(1)

	h.mu.Lock()
	if old, exists := h.plugins[pc.fileKey]; exists {
		h.logger.Printf("replacing existing plugin connection for file_key=%s", pc.fileKey)
		go old.close()
	}
	h.plugins[pc.fileKey] = pc
	if h.activeFile == "" {
		h.activeFile = pc.fileKey
	}
	h.mu.Unlock()
	h.touch()

	h.logger.Printf("plugin connected file_key=%s file_name=%q", pc.fileKey, pc.fileName)

	// Start heartbeat loop.
	hbStop := make(chan struct{})
	if h.cfg.HeartbeatInterval > 0 {
		go func() {
			t := time.NewTicker(h.cfg.HeartbeatInterval)
			defer t.Stop()
			for {
				select {
				case <-hbStop:
					return
				case <-t.C:
					if err := pc.ping(); err != nil {
						pc.close()
						return
					}
				}
			}
		}()
	}

	defer func() {
		close(hbStop)
		pc.close()
		h.mu.Lock()
		if cur, ok := h.plugins[pc.fileKey]; ok && cur == pc {
			delete(h.plugins, pc.fileKey)
			if h.activeFile == pc.fileKey {
				h.activeFile = ""
				for k := range h.plugins {
					h.activeFile = k
					break
				}
			}
		}
		h.mu.Unlock()
		h.touch()
		h.logger.Printf("plugin disconnected file_key=%s", pc.fileKey)
	}()

	for {
		var resp protocol.Response
		if err := conn.ReadJSON(&resp); err != nil {
			return
		}
		pc.pendingMu.Lock()
		ch, ok := pc.pending[resp.ID]
		if ok {
			delete(pc.pending, resp.ID)
		}
		pc.pendingMu.Unlock()
		if ok {
			select {
			case ch <- resp:
			default:
			}
			close(ch)
		}
	}
}

func (h *Hub) Dispatch(ctx context.Context, req protocol.Request) protocol.Response {
	if err := protocol.ValidateVersion(req.ProtocolVersion); err != nil {
		return protocol.NewErrorResponse(req.ID, protocol.CodeProtocolMismatch, err.Error(), "Restart figma-mcp or check installed binary version.")
	}

	switch req.Op {
	case "status":
		raw, _ := json.Marshal(h.StatusSnapshot())
		return protocol.NewOKResponse(req.ID, raw)
	case "set_active_file":
		var args struct {
			FileKey string `json:"file_key"`
		}
		if len(req.Args) > 0 {
			_ = json.Unmarshal(req.Args, &args)
		}
		if args.FileKey == "" {
			return protocol.NewErrorResponse(req.ID, protocol.CodeInvalidParams, "file_key is required", "")
		}
		if err := h.SetActiveFile(args.FileKey); err != nil {
			return protocol.NewErrorResponse(req.ID, protocol.CodeFileNotFound, err.Error(), "Run figma_status to see connected file_key values.")
		}
		raw, _ := json.Marshal(map[string]any{"active_file": args.FileKey})
		return protocol.NewOKResponse(req.ID, raw)
	}

	// Route command to target plugin (briefly wait if no plugin is connected to absorb short reconnects).
	h.mu.RLock()
	targetKey := req.FileKey
	if targetKey == "" {
		targetKey = h.activeFile
	}
	pc, ok := h.plugins[targetKey]
	pluginCount := len(h.plugins)
	h.mu.RUnlock()

	if pluginCount == 0 && h.cfg.ReconnectWait > 0 {
		deadline := time.Now().Add(h.cfg.ReconnectWait)
		for pluginCount == 0 && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				break
			case <-time.After(50 * time.Millisecond):
			}
			if ctx.Err() != nil {
				break
			}
			h.mu.RLock()
			targetKey = req.FileKey
			if targetKey == "" {
				targetKey = h.activeFile
			}
			pc, ok = h.plugins[targetKey]
			pluginCount = len(h.plugins)
			h.mu.RUnlock()
		}
	}

	if pluginCount == 0 {
		return protocol.NewErrorResponse(
			req.ID,
			protocol.CodePluginDisconnected,
			"No Figma plugin connected.",
			"Open Figma Desktop and run Plugins -> Development -> figma-mcp Bridge. Use `figma-mcp doctor` to verify status.",
		)
	}
	if !ok || pc == nil || pc.closed.Load() {
		return protocol.NewErrorResponse(
			req.ID,
			protocol.CodeFileNotFound,
			fmt.Sprintf("Target file_key %q is not connected.", targetKey),
			"Call figma_status to list currently connected files.",
		)
	}

	timeout := h.cfg.DefaultTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Serialize commands per file_key without allowing a stuck request to block forever.
	pc.cmdMu.Lock()
	defer pc.cmdMu.Unlock()

	curRev := pc.revision.Load()
	if isWriteOp(req.Op) && req.ExpectedRevision != nil && *req.ExpectedRevision != curRev {
		resp := protocol.NewErrorResponse(
			req.ID,
			protocol.CodeStaleRevision,
			fmt.Sprintf("Revision conflict on file %q: expected %d, current is %d. Write rejected without touching canvas.", pc.fileKey, *req.ExpectedRevision, curRev),
			"Call figma_get_context to read the latest canvas state and revision, then retry with the updated expected_revision.",
		)
		resp.Revision = curRev
		return resp
	}

	respCh := make(chan protocol.Response, 1)
	pc.pendingMu.Lock()
	pc.pending[req.ID] = respCh
	pc.pendingMu.Unlock()

	if err := pc.send(req); err != nil {
		pc.pendingMu.Lock()
		delete(pc.pending, req.ID)
		pc.pendingMu.Unlock()
		resp := protocol.NewErrorResponse(req.ID, protocol.CodePluginDisconnected, fmt.Sprintf("failed to send to plugin: %v", err), "Re-open the Figma plugin.")
		resp.Revision = curRev
		return resp
	}

	select {
	case resp := <-respCh:
		if resp.OK && isWriteOp(req.Op) {
			resp.Revision = pc.revision.Add(1)
		} else {
			resp.Revision = pc.revision.Load()
		}
		return resp
	case <-callCtx.Done():
		pc.pendingMu.Lock()
		delete(pc.pending, req.ID)
		pc.pendingMu.Unlock()
		resp := protocol.NewErrorResponse(req.ID, protocol.CodeTimeout, fmt.Sprintf("command %q timed out after %v", req.Op, timeout), "Try narrowing depth or node_id.")
		resp.Revision = pc.revision.Load()
		return resp
	}
}
