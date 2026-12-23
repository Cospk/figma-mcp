package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

type Client struct {
	cfg              config.Config
	DisableAutoStart bool
}

func NewClient(cfg config.Config) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) Call(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	if req.ProtocolVersion == "" {
		req.ProtocolVersion = protocol.Version
	}

	conn, err := c.dialOrStart(ctx)
	if err != nil {
		return protocol.Response{}, err
	}
	defer conn.Close()

	timeout := c.cfg.DefaultTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs)*time.Millisecond + 2*time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return protocol.Response{}, fmt.Errorf("send request to hub: %w", err)
	}

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), protocol.MaxWSMessage)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return protocol.Response{}, fmt.Errorf("read response from hub: %w", err)
		}
		return protocol.Response{}, fmt.Errorf("hub closed connection unexpectedly")
	}

	var resp protocol.Response
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return protocol.Response{}, fmt.Errorf("decode hub response: %w", err)
	}
	return resp, nil
}

func (c *Client) dialOrStart(ctx context.Context) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 500 * time.Millisecond}
	if conn, err := dialer.DialContext(ctx, "unix", c.cfg.SocketPath); err == nil {
		return conn, nil
	}

	if c.DisableAutoStart {
		return nil, fmt.Errorf("figma-mcp hub is not running at %s", c.cfg.SocketPath)
	}

	if err := c.spawnHub(); err != nil {
		return nil, fmt.Errorf("auto-start figma-mcp hub: %w", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := dialer.DialContext(ctx, "unix", c.cfg.SocketPath); err == nil {
			return conn, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for figma-mcp hub at %s", c.cfg.SocketPath)
}

func (c *Client) spawnHub() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.cfg.BaseDir, 0o700); err != nil {
		return err
	}
	logFile, _ := os.OpenFile(c.cfg.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)

	cmd := exec.Command(exe, "hub")
	cmd.Stdin = nil
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
