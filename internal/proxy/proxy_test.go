package proxy_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/hub"
	"github.com/Cospk/figma-mcp/internal/protocol"
	"github.com/Cospk/figma-mcp/internal/proxy"
)

func TestClientCallsRunningHubOverUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "fmcp-p-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)

	cfg := config.ForBaseDir(dir)
	cfg.WSPortStart = 29500
	cfg.WSPortEnd = 29509
	cfg.IdleTimeout = 5 * time.Second

	h, err := hub.New(cfg)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.WSPort() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	client := proxy.NewClient(cfg)
	resp, err := client.Call(context.Background(), protocol.Request{
		ID:              "p1",
		ProtocolVersion: protocol.Version,
		Op:              "status",
		Args:            json.RawMessage(`{}`),
		TimeoutMs:       3000,
	})
	if err != nil {
		t.Fatalf("client.Call: %v", err)
	}
	if !resp.OK {
		t.Fatalf("expected OK status response, got %+v", resp)
	}
}

func TestClientReturnsErrorWhenHubUnreachable(t *testing.T) {
	cfg := config.ForBaseDir(t.TempDir())
	client := proxy.NewClient(cfg)
	client.DisableAutoStart = true

	_, err := client.Call(context.Background(), protocol.Request{
		ID:              "p2",
		ProtocolVersion: protocol.Version,
		Op:              "status",
		TimeoutMs:       500,
	})
	if err == nil {
		t.Fatal("expected error when hub socket is missing and auto-start disabled")
	}
}
