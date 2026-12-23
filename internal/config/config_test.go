package config_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cospk/figma-mcp/internal/config"
)

func TestDefaultConfigPathsAndPorts(t *testing.T) {
	cfg := config.Default()

	if cfg.WSPortStart != 19450 || cfg.WSPortEnd != 19459 {
		t.Fatalf("unexpected WS port range: %d-%d", cfg.WSPortStart, cfg.WSPortEnd)
	}
	if !strings.HasSuffix(cfg.SocketPath, filepath.Join(".figma-mcp", "hub.sock")) {
		t.Fatalf("unexpected socket path: %s", cfg.SocketPath)
	}
	if !strings.HasSuffix(cfg.LockPath, filepath.Join(".figma-mcp", "hub.lock")) {
		t.Fatalf("unexpected lock path: %s", cfg.LockPath)
	}
	if !strings.HasSuffix(cfg.MetaPath, filepath.Join(".figma-mcp", "hub.json")) {
		t.Fatalf("unexpected meta path: %s", cfg.MetaPath)
	}
	if !strings.HasSuffix(cfg.LogPath, filepath.Join(".figma-mcp", "hub.log")) {
		t.Fatalf("unexpected log path: %s", cfg.LogPath)
	}
	if !strings.HasSuffix(cfg.ScreenshotDir, filepath.Join(".figma-mcp", "screenshots")) {
		t.Fatalf("unexpected screenshot dir: %s", cfg.ScreenshotDir)
	}
	if cfg.IdleTimeout != 10*time.Minute {
		t.Fatalf("unexpected idle timeout: %v", cfg.IdleTimeout)
	}
	if cfg.HeartbeatInterval != 10*time.Second {
		t.Fatalf("unexpected heartbeat interval: %v", cfg.HeartbeatInterval)
	}
}

func TestConfigWithBaseDir(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.ForBaseDir(tmp)

	if cfg.BaseDir != tmp {
		t.Fatalf("expected BaseDir %q, got %q", tmp, cfg.BaseDir)
	}
	if cfg.SocketPath != filepath.Join(tmp, "hub.sock") {
		t.Fatalf("unexpected socket path: %s", cfg.SocketPath)
	}
	if cfg.LockPath != filepath.Join(tmp, "hub.lock") {
		t.Fatalf("unexpected lock path: %s", cfg.LockPath)
	}
	if cfg.MetaPath != filepath.Join(tmp, "hub.json") {
		t.Fatalf("unexpected meta path: %s", cfg.MetaPath)
	}
}
