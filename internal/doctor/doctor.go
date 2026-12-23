package doctor

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

type Report struct {
	HubRunning     bool
	PID            int
	WSPort         int
	SocketPath     string
	ConnectedFiles []protocol.ConnectedFile
	ActiveFile     string
	LogTail        []string
	Message        string
}

func Check(cfg config.Config) Report {
	r := Report{
		SocketPath: cfg.SocketPath,
	}

	if raw, err := os.ReadFile(cfg.MetaPath); err == nil {
		var meta protocol.HubMeta
		if json.Unmarshal(raw, &meta) == nil {
			r.PID = meta.PID
			r.WSPort = meta.WSPort
		}
	}

	conn, err := net.DialTimeout("unix", cfg.SocketPath, 300*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		r.HubRunning = true
	}

	if r.HubRunning && r.WSPort > 0 {
		client := &http.Client{Timeout: 500 * time.Millisecond}
		if resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", r.WSPort)); err == nil {
			defer resp.Body.Close()
			var status struct {
				ActiveFile     string                   `json:"active_file"`
				ConnectedFiles []protocol.ConnectedFile `json:"connected_files"`
			}
			if json.NewDecoder(resp.Body).Decode(&status) == nil {
				r.ActiveFile = status.ActiveFile
				r.ConnectedFiles = status.ConnectedFiles
			}
		}
	}

	if !r.HubRunning {
		r.Message = "Hub is offline (not running). It will auto-start when an MCP client connects, or run `figma-mcp hub`."
	} else if len(r.ConnectedFiles) == 0 {
		r.Message = "Hub is running, waiting for Figma plugin. Open Figma Desktop and run Plugins -> Development -> figma-mcp Bridge."
	} else {
		r.Message = "OK"
	}

	r.LogTail = readTail(cfg.LogPath, 20)
	return r
}

func (r Report) String() string {
	var b strings.Builder
	state := "offline"
	if r.HubRunning {
		state = "running"
	}
	fmt.Fprintf(&b, "Hub status : %s\n", state)
	fmt.Fprintf(&b, "Socket     : %s\n", r.SocketPath)
	if r.PID > 0 {
		fmt.Fprintf(&b, "PID        : %d\n", r.PID)
	}
	if r.WSPort > 0 {
		fmt.Fprintf(&b, "WS port    : %d\n", r.WSPort)
	}
	fmt.Fprintf(&b, "Files      : %d connected\n", len(r.ConnectedFiles))
	for _, f := range r.ConnectedFiles {
		mark := " "
		if f.Active {
			mark = "*"
		}
		fmt.Fprintf(&b, "  [%s] %s (%s) — %s\n", mark, f.FileName, f.FileKey, f.PageName)
	}
	fmt.Fprintf(&b, "Hint       : %s\n", r.Message)
	if len(r.LogTail) > 0 {
		b.WriteString("\nRecent logs:\n")
		for _, line := range r.LogTail {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}

func readTail(path string, maxLines int) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines
}
