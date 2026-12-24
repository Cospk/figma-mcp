package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/hub"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

func testConfig(t *testing.T, portStart, portEnd int) config.Config {
	t.Helper()
	// Use a short path under /tmp to stay well within macOS 104-byte sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "fmcp-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := config.ForBaseDir(dir)
	cfg.WSPortStart = portStart
	cfg.WSPortEnd = portEnd
	cfg.IdleTimeout = 5 * time.Second
	cfg.HeartbeatInterval = 1 * time.Second
	return cfg
}

func startTestHub(t *testing.T, cfg config.Config) (*hub.Hub, func()) {
	t.Helper()
	h, err := hub.New(cfg)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- h.Run(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.WSPort() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.WSPort() == 0 {
		cancel()
		t.Fatalf("hub failed to bind WS port in time")
	}

	return h, func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Log("warning: hub shutdown timed out")
		}
	}
}

func connectMockPlugin(t *testing.T, wsPort int, fileKey, fileName, pageName, version string, handler func(protocol.Request) protocol.Response) *websocket.Conn {
	t.Helper()
	url := fmt.Sprintf("ws://127.0.0.1:%d/ws", wsPort)
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial plugin ws: %v", err)
	}
	hello := protocol.HelloMessage{
		Type:            "hello",
		ProtocolVersion: version,
		FileKey:         fileKey,
		FileName:        fileName,
		PageName:        pageName,
	}
	if err := conn.WriteJSON(hello); err != nil {
		_ = conn.Close()
		t.Fatalf("write hello: %v", err)
	}

	if handler != nil {
		go func() {
			for {
				var req protocol.Request
				if err := conn.ReadJSON(&req); err != nil {
					return
				}
				resp := handler(req)
				if err := conn.WriteJSON(resp); err != nil {
					return
				}
			}
		}()
	}
	return conn
}

func TestFlockSingletonRejectsSecondLock(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "hub.lock")
	l1, err := hub.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("first lock should succeed: %v", err)
	}
	defer l1.Release()

	if _, err := hub.AcquireLock(lockPath); err == nil {
		t.Fatal("second lock should fail while first lock is held")
	}
}

func TestPortFallbackWhenFirstPortOccupied(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp port: %v", err)
	}
	defer ln.Close()
	occupiedPort := ln.Addr().(*net.TCPAddr).Port

	cfg := testConfig(t, occupiedPort, occupiedPort+5)
	h, stop := startTestHub(t, cfg)
	defer stop()

	if h.WSPort() == occupiedPort {
		t.Fatalf("expected hub to fall back from occupied port %d", occupiedPort)
	}
	if h.WSPort() < occupiedPort+1 || h.WSPort() > occupiedPort+5 {
		t.Fatalf("unexpected fallback port: %d", h.WSPort())
	}
}

func TestPluginProtocolMismatchRejected(t *testing.T) {
	cfg := testConfig(t, 29450, 29459)
	h, stop := startTestHub(t, cfg)
	defer stop()

	conn := connectMockPlugin(t, h.WSPort(), "f1", "App", "Page 1", "999", nil)
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var resp protocol.Response
	if err := conn.ReadJSON(&resp); err != nil {
		t.Fatalf("expected mismatch error response: %v", err)
	}
	if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeProtocolMismatch {
		t.Fatalf("expected PROTOCOL_MISMATCH, got %+v", resp)
	}
}

func TestActiveFileRoutingAndDuplicateReplacement(t *testing.T) {
	cfg := testConfig(t, 29460, 29469)
	h, stop := startTestHub(t, cfg)
	defer stop()

	echoHandler := func(tag string) func(protocol.Request) protocol.Response {
		return func(req protocol.Request) protocol.Response {
			return protocol.NewOKResponse(req.ID, json.RawMessage(fmt.Sprintf(`{"from":%q}`, tag)))
		}
	}

	c1 := connectMockPlugin(t, h.WSPort(), "file_a", "File A", "Main", protocol.Version, echoHandler("a_old"))
	defer c1.Close()
	c2 := connectMockPlugin(t, h.WSPort(), "file_b", "File B", "Main", protocol.Version, echoHandler("b"))
	defer c2.Close()

	time.Sleep(50 * time.Millisecond)

	// Default active file should be file_a (first connected).
	resp := h.Dispatch(context.Background(), protocol.Request{
		ID:              "r1",
		ProtocolVersion: protocol.Version,
		Op:              "get_context",
	})
	if !resp.OK || string(resp.Data) != `{"from":"a_old"}` {
		t.Fatalf("expected response from a_old, got %+v", resp)
	}

	// Replace file_a with a new connection.
	c1New := connectMockPlugin(t, h.WSPort(), "file_a", "File A", "Main", protocol.Version, echoHandler("a_new"))
	defer c1New.Close()
	time.Sleep(50 * time.Millisecond)

	resp = h.Dispatch(context.Background(), protocol.Request{
		ID:              "r2",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_a",
		Op:              "get_context",
	})
	if !resp.OK || string(resp.Data) != `{"from":"a_new"}` {
		t.Fatalf("expected response from a_new, got %+v", resp)
	}

	// Switch active file to file_b.
	if err := h.SetActiveFile("file_b"); err != nil {
		t.Fatalf("SetActiveFile: %v", err)
	}
	resp = h.Dispatch(context.Background(), protocol.Request{
		ID:              "r3",
		ProtocolVersion: protocol.Version,
		Op:              "get_context",
	})
	if !resp.OK || string(resp.Data) != `{"from":"b"}` {
		t.Fatalf("expected response from b, got %+v", resp)
	}
}

func TestPerFileSerialQueueAndCrossFileParallelism(t *testing.T) {
	cfg := testConfig(t, 29470, 29479)
	h, stop := startTestHub(t, cfg)
	defer stop()

	var inFlightA atomic.Int32
	var maxInFlightA atomic.Int32

	cA := connectMockPlugin(t, h.WSPort(), "file_a", "File A", "Main", protocol.Version, func(req protocol.Request) protocol.Response {
		cur := inFlightA.Add(1)
		for {
			prev := maxInFlightA.Load()
			if cur <= prev || maxInFlightA.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlightA.Add(-1)
		return protocol.NewOKResponse(req.ID, json.RawMessage(`{"ok":true}`))
	})
	defer cA.Close()
	time.Sleep(50 * time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp := h.Dispatch(context.Background(), protocol.Request{
				ID:              fmt.Sprintf("seq_%d", idx),
				ProtocolVersion: protocol.Version,
				FileKey:         "file_a",
				Op:              "execute",
				TimeoutMs:       5000,
			})
			if !resp.OK {
				t.Errorf("request %d failed: %+v", idx, resp)
			}
		}(i)
	}
	wg.Wait()

	if maxInFlightA.Load() > 1 {
		t.Fatalf("expected serial execution per file_key, maxInFlight=%d", maxInFlightA.Load())
	}
}

func TestRequestTimeoutDoesNotBlockNextRequest(t *testing.T) {
	cfg := testConfig(t, 29480, 29489)
	h, stop := startTestHub(t, cfg)
	defer stop()

	c := connectMockPlugin(t, h.WSPort(), "file_t", "Slow", "Main", protocol.Version, func(req protocol.Request) protocol.Response {
		if req.ID == "slow" {
			time.Sleep(250 * time.Millisecond)
			return protocol.NewOKResponse(req.ID, json.RawMessage(`{"late":true}`))
		}
		return protocol.NewOKResponse(req.ID, json.RawMessage(`{"fast":true}`))
	})
	defer c.Close()
	time.Sleep(50 * time.Millisecond)

	respSlow := h.Dispatch(context.Background(), protocol.Request{
		ID:              "slow",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_t",
		Op:              "get_context",
		TimeoutMs:       80,
	})
	if respSlow.OK || respSlow.Error == nil || respSlow.Error.Code != protocol.CodeTimeout {
		t.Fatalf("expected TIMEOUT, got %+v", respSlow)
	}

	respFast := h.Dispatch(context.Background(), protocol.Request{
		ID:              "fast",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_t",
		Op:              "get_context",
		TimeoutMs:       1000,
	})
	if !respFast.OK || string(respFast.Data) != `{"fast":true}` {
		t.Fatalf("expected fast request to succeed after timeout, got %+v", respFast)
	}
}

func TestIdleShutdown(t *testing.T) {
	cfg := testConfig(t, 29490, 29499)
	cfg.IdleTimeout = 120 * time.Millisecond

	h, err := hub.New(cfg)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- h.Run(context.Background())
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean idle shutdown, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hub did not exit after idle timeout")
	}
}

func TestRevisionOptimisticLockLifecycle(t *testing.T) {
	cfg := testConfig(t, 29510, 29519)
	h, stop := startTestHub(t, cfg)
	defer stop()

	var pluginCalls atomic.Int32
	conn := connectMockPlugin(t, h.WSPort(), "file_rev", "Rev App", "Main", protocol.Version, func(req protocol.Request) protocol.Response {
		pluginCalls.Add(1)
		if req.Op == "execute" && string(req.Args) == `{"code":"fail"}` {
			return protocol.NewErrorResponse(req.ID, protocol.CodeScriptError, "script exploded", "retry")
		}
		return protocol.NewOKResponse(req.ID, json.RawMessage(`{"ok":true}`))
	})
	defer conn.Close()
	time.Sleep(50 * time.Millisecond)

	// 1. Initial revision is 1 in status connected_files.
	statusResp := h.Dispatch(context.Background(), protocol.Request{
		ID:              "s1",
		ProtocolVersion: protocol.Version,
		Op:              "status",
	})
	if !statusResp.OK {
		t.Fatalf("status failed: %+v", statusResp)
	}
	var st struct {
		ConnectedFiles []protocol.ConnectedFile `json:"connected_files"`
	}
	if err := json.Unmarshal(statusResp.Data, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if len(st.ConnectedFiles) != 1 || st.ConnectedFiles[0].Revision != 1 {
		t.Fatalf("expected initial revision=1 in status, got %+v", st.ConnectedFiles)
	}

	// 2. Read op returns revision=1 and does NOT increment it.
	readResp := h.Dispatch(context.Background(), protocol.Request{
		ID:              "r1",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_rev",
		Op:              "get_context",
	})
	if !readResp.OK || readResp.Revision != 1 {
		t.Fatalf("expected read revision=1, got ok=%v rev=%d", readResp.OK, readResp.Revision)
	}

	// 3. Write op without expected_revision succeeds (backward compatible) and increments revision to 2.
	w1 := h.Dispatch(context.Background(), protocol.Request{
		ID:              "w1",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_rev",
		Op:              "update_nodes",
		Args:            json.RawMessage(`{"updates":[]}`),
	})
	if !w1.OK || w1.Revision != 2 {
		t.Fatalf("expected write revision=2, got ok=%v rev=%d err=%+v", w1.OK, w1.Revision, w1.Error)
	}

	// 4. Failed write op does NOT increment revision (stays 2).
	wFail := h.Dispatch(context.Background(), protocol.Request{
		ID:              "wfail",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_rev",
		Op:              "execute",
		Args:            json.RawMessage(`{"code":"fail"}`),
	})
	if wFail.OK || wFail.Revision != 2 {
		t.Fatalf("expected failed write to keep revision=2, got ok=%v rev=%d", wFail.OK, wFail.Revision)
	}

	// 5. Write op with stale expected_revision=1 is rejected WITHOUT calling plugin.
	callsBeforeStale := pluginCalls.Load()
	staleRev := uint64(1)
	wStale := h.Dispatch(context.Background(), protocol.Request{
		ID:               "wstale",
		ProtocolVersion:  protocol.Version,
		FileKey:          "file_rev",
		Op:               "delete_nodes",
		Args:             json.RawMessage(`{"node_ids":["1:1"]}`),
		ExpectedRevision: &staleRev,
	})
	if wStale.OK || wStale.Error == nil || wStale.Error.Code != protocol.CodeStaleRevision {
		t.Fatalf("expected STALE_REVISION error, got %+v", wStale)
	}
	if wStale.Error.Hint == "" {
		t.Fatalf("expected next_action hint in STALE_REVISION error")
	}
	if wStale.Revision != 2 {
		t.Fatalf("expected current revision=2 in STALE_REVISION response, got %d", wStale.Revision)
	}
	if pluginCalls.Load() != callsBeforeStale {
		t.Fatalf("stale write must not reach plugin canvas")
	}

	// 6. Concurrent writes both expecting revision=2: exactly one wins (rev->3), one gets STALE_REVISION.
	expect2 := uint64(2)
	results := make(chan protocol.Response, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results <- h.Dispatch(context.Background(), protocol.Request{
				ID:               fmt.Sprintf("race_%d", idx),
				ProtocolVersion:  protocol.Version,
				FileKey:          "file_rev",
				Op:               "execute",
				Args:             json.RawMessage(`{"code":"ok"}`),
				ExpectedRevision: &expect2,
			})
		}(i)
	}
	wg.Wait()
	close(results)

	okCount := 0
	staleCount := 0
	for r := range results {
		if r.OK && r.Revision == 3 {
			okCount++
		} else if !r.OK && r.Error != nil && r.Error.Code == protocol.CodeStaleRevision {
			staleCount++
		} else {
			t.Fatalf("unexpected concurrent write result: %+v", r)
		}
	}
	if okCount != 1 || staleCount != 1 {
		t.Fatalf("expected 1 ok and 1 stale, got ok=%d stale=%d", okCount, staleCount)
	}
}

func TestDispatchWaitsBrieflyForReconnectingPlugin(t *testing.T) {
	cfg := testConfig(t, 29520, 29529)
	cfg.ReconnectWait = 500 * time.Millisecond
	h, stop := startTestHub(t, cfg)
	defer stop()

	// Connect mock plugin 120ms after Dispatch begins.
	go func() {
		time.Sleep(120 * time.Millisecond)
		conn := connectMockPlugin(t, h.WSPort(), "file_reconn", "Reconn App", "Main", protocol.Version, func(req protocol.Request) protocol.Response {
			return protocol.NewOKResponse(req.ID, json.RawMessage(`{"recovered":true}`))
		})
		t.Cleanup(func() { _ = conn.Close() })
	}()

	resp := h.Dispatch(context.Background(), protocol.Request{
		ID:              "wait_1",
		ProtocolVersion: protocol.Version,
		Op:              "get_context",
		TimeoutMs:       2000,
	})
	if !resp.OK || string(resp.Data) != `{"recovered":true}` {
		t.Fatalf("expected dispatch to recover after brief reconnect, got %+v", resp)
	}
}

