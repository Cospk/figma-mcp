package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mark3labs/mcp-go/server"
	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/doctor"
	"github.com/Cospk/figma-mcp/internal/hub"
	"github.com/Cospk/figma-mcp/internal/mcpserver"
	"github.com/Cospk/figma-mcp/internal/protocol"
	"github.com/Cospk/figma-mcp/internal/proxy"
)

const appVersion = "0.1.0"

func main() {
	cfg := config.Default()

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "hub":
			if len(os.Args) > 2 && os.Args[2] == "stop" {
				if err := stopHub(cfg); err != nil {
					fmt.Fprintf(os.Stderr, "stop hub failed: %v\n", err)
					os.Exit(1)
				}
				return
			}
			runHub(cfg)
			return
		case "doctor":
			fmt.Print(doctor.Check(cfg).String())
			return
		case "version":
			fmt.Printf("figma-mcp %s (protocol %s)\n", appVersion, protocol.Version)
			return
		}
	}

	// Default mode: stdio MCP proxy backed by the singleton Hub.
	client := proxy.NewClient(cfg)
	srv := mcpserver.New(cfg, client)
	if err := server.ServeStdio(srv.MCPServer()); err != nil {
		fmt.Fprintf(os.Stderr, "mcp stdio server error: %v\n", err)
		os.Exit(1)
	}
}

func runHub(cfg config.Config) {
	h, err := hub.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hub init failed: %v\n", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := h.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "hub exited with error: %v\n", err)
		os.Exit(1)
	}
}

func stopHub(cfg config.Config) error {
	raw, err := os.ReadFile(cfg.MetaPath)
	if err != nil {
		return fmt.Errorf("hub metadata not found (%s): %w", cfg.MetaPath, err)
	}
	var meta protocol.HubMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fmt.Errorf("parse hub metadata: %w", err)
	}
	proc, err := os.FindProcess(meta.PID)
	if err != nil {
		return err
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("signal pid %d: %w", meta.PID, err)
	}
	fmt.Printf("sent SIGTERM to figma-mcp hub (pid %d)\n", meta.PID)
	return nil
}
