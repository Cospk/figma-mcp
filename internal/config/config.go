package config

import (
	"os"
	"path/filepath"
	"time"
)

const (
	DefaultWSPortStart = 19450
	DefaultWSPortEnd   = 19459
)

type Config struct {
	BaseDir           string
	SocketPath        string
	LockPath          string
	MetaPath          string
	LogPath           string
	ScreenshotDir     string
	ExportDir         string
	WSPortStart       int
	WSPortEnd         int
	IdleTimeout       time.Duration
	HeartbeatInterval time.Duration
	DefaultTimeout    time.Duration
	ReconnectWait     time.Duration
}

func Default() Config {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	base := filepath.Join(home, ".figma-mcp")
	if env := os.Getenv("FIGMA_MCP_HOME"); env != "" {
		base = env
	}
	return ForBaseDir(base)
}

func ForBaseDir(baseDir string) Config {
	return Config{
		BaseDir:           baseDir,
		SocketPath:        filepath.Join(baseDir, "hub.sock"),
		LockPath:          filepath.Join(baseDir, "hub.lock"),
		MetaPath:          filepath.Join(baseDir, "hub.json"),
		LogPath:           filepath.Join(baseDir, "hub.log"),
		ScreenshotDir:     filepath.Join(baseDir, "screenshots"),
		ExportDir:         filepath.Join(baseDir, "exports"),
		WSPortStart:       DefaultWSPortStart,
		WSPortEnd:         DefaultWSPortEnd,
		IdleTimeout:       10 * time.Minute,
		HeartbeatInterval: 10 * time.Second,
		DefaultTimeout:    15 * time.Second,
		ReconnectWait:     2 * time.Second,
	}
}
