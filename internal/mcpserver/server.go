package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

type Caller interface {
	Call(ctx context.Context, req protocol.Request) (protocol.Response, error)
}

type Server struct {
	cfg       config.Config
	caller    Caller
	mcpServer *server.MCPServer
	handlers  map[string]server.ToolHandlerFunc
	toolNames []string
	seq       atomic.Uint64
}

func New(cfg config.Config, caller Caller) *Server {
	s := &Server{
		cfg:      cfg,
		caller:   caller,
		handlers: make(map[string]server.ToolHandlerFunc),
	}
	s.mcpServer = server.NewMCPServer(
		"figma-mcp",
		"0.1.0",
		server.WithToolCapabilities(true),
	)
	s.registerTools()
	return s
}

func (s *Server) MCPServer() *server.MCPServer {
	return s.mcpServer
}

func (s *Server) ToolNames() []string {
	out := make([]string, len(s.toolNames))
	copy(out, s.toolNames)
	return out
}

func (s *Server) InvokeTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	handler, ok := s.handlers[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	return handler(ctx, req)
}

func (s *Server) addTool(tool mcp.Tool, handler server.ToolHandlerFunc) {
	wrapped := func(ctx context.Context, req mcp.CallToolRequest) (res *mcp.CallToolResult, err error) {
		defer func() {
			if r := recover(); r != nil {
				res = mcp.NewToolResultError(fmt.Sprintf("internal error in %s: %v", tool.Name, r))
				err = nil
			}
		}()
		return handler(ctx, req)
	}
	s.mcpServer.AddTool(tool, wrapped)
	s.handlers[tool.Name] = wrapped
	s.toolNames = append(s.toolNames, tool.Name)
}

func (s *Server) nextID() string {
	return fmt.Sprintf("req_%d_%d", time.Now().UnixNano(), s.seq.Add(1))
}

func (s *Server) callHub(ctx context.Context, fileKey, op string, args any, timeoutMs int, expectedRevision *uint64) (protocol.Response, error) {
	var rawArgs json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return protocol.Response{}, err
		}
		rawArgs = b
	}
	return s.caller.Call(ctx, protocol.Request{
		ID:               s.nextID(),
		ProtocolVersion:  protocol.Version,
		FileKey:          fileKey,
		Op:               op,
		Args:             rawArgs,
		TimeoutMs:        timeoutMs,
		ExpectedRevision: expectedRevision,
	})
}

func optionalExpectedRevision(req mcp.CallToolRequest) *uint64 {
	rawArgs := req.GetArguments()
	v, ok := rawArgs["expected_revision"]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return nil
		}
		u := uint64(n)
		return &u
	case int:
		if n < 0 {
			return nil
		}
		u := uint64(n)
		return &u
	case uint64:
		u := n
		return &u
	case int64:
		if n < 0 {
			return nil
		}
		u := uint64(n)
		return &u
	default:
		return nil
	}
}

func attachRevision(data json.RawMessage, rev uint64) string {
	if rev == 0 || len(data) == 0 {
		return string(data)
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return string(data)
	}
	obj["revision"] = rev
	out, err := json.Marshal(obj)
	if err != nil {
		return string(data)
	}
	return string(out)
}

func formatHubError(err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(fmt.Sprintf("Hub error: %v. Run `figma-mcp doctor` to inspect status.", err))
}

func formatProtoError(e *protocol.ErrorPayload) *mcp.CallToolResult {
	if e == nil {
		return mcp.NewToolResultError("Unknown Figma MCP error")
	}
	msg := fmt.Sprintf("[%s] %s", e.Code, e.Message)
	if e.NextAction != "" {
		msg += "\nnext_action: " + e.NextAction
	} else if e.Hint != "" {
		msg += "\nHint: " + e.Hint
	}
	if len(e.Rollback) > 0 {
		msg += "\nrollback: " + string(e.Rollback)
	}
	return mcp.NewToolResultError(msg)
}

func (s *Server) registerTools() {
	// 1. figma_status
	s.addTool(
		mcp.NewTool("figma_status",
			mcp.WithDescription("Return Hub status, connected Figma files, active file_key, and plugin connection health."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			resp, err := s.callHub(ctx, "", "status", map[string]any{}, 5000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(string(resp.Data)), nil
		},
	)

	// 2. figma_set_active_file
	s.addTool(
		mcp.NewTool("figma_set_active_file",
			mcp.WithDescription("Switch the default target Figma file_key for subsequent tool calls."),
			mcp.WithString("file_key", mcp.Required(), mcp.Description("The connected file_key from figma_status")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			fk := strings.TrimSpace(req.GetString("file_key", ""))
			if fk == "" {
				return mcp.NewToolResultError("file_key is required"), nil
			}
			resp, err := s.callHub(ctx, "", "set_active_file", map[string]any{"file_key": fk}, 5000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(string(resp.Data)), nil
		},
	)

	// 3. figma_get_context
	s.addTool(
		mcp.NewTool("figma_get_context",
			mcp.WithDescription("Read a compressed, LLM-friendly node tree of a node or current page (layout, bounds, Auto Layout, fills, text, fonts)."),
			mcp.WithString("node_id", mcp.Description("Optional target node ID; defaults to current page")),
			mcp.WithNumber("depth", mcp.Description("Traversal depth limit (default 3)")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{
				"depth": req.GetInt("depth", 3),
			}
			if nid := req.GetString("node_id", ""); nid != "" {
				args["node_id"] = nid
			}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "get_context", args, 10000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 4. figma_get_selection
	s.addTool(
		mcp.NewTool("figma_get_selection",
			mcp.WithDescription("Get compressed design context for nodes currently selected in Figma Desktop."),
			mcp.WithNumber("depth", mcp.Description("Traversal depth limit (default 3)")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{"depth": req.GetInt("depth", 3)}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "get_selection", args, 10000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 5. figma_get_tokens
	s.addTool(
		mcp.NewTool("figma_get_tokens",
			mcp.WithDescription("Read local paint/text/effect styles and variable collections/modes from the active Figma file."),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "get_tokens", map[string]any{}, 10000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 6. figma_screenshot
	s.addTool(
		mcp.NewTool("figma_screenshot",
			mcp.WithDescription("Export a PNG screenshot of a node or current page, save to local disk, and optionally return MCP image content for visual verification."),
			mcp.WithString("node_id", mcp.Description("Optional target node ID; defaults to current page")),
			mcp.WithNumber("scale", mcp.Description("Export scale (default 2)")),
			mcp.WithString("output_path", mcp.Description("Optional local file path; defaults to ~/.figma-mcp/screenshots/")),
			mcp.WithBoolean("return_image", mcp.Description("Whether to include base64 image content in the response (default true)")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{
				"scale": req.GetFloat("scale", 2),
			}
			if nid := req.GetString("node_id", ""); nid != "" {
				args["node_id"] = nid
			}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "screenshot", args, 30000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}

			var payload struct {
				NodeID   string `json:"node_id"`
				MimeType string `json:"mime_type"`
				Base64   string `json:"base64"`
			}
			if err := json.Unmarshal(resp.Data, &payload); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("invalid screenshot payload: %v", err)), nil
			}
			if payload.MimeType == "" {
				payload.MimeType = "image/png"
			}
			imgBytes, err := base64.StdEncoding.DecodeString(payload.Base64)
			if err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("decode screenshot base64: %v", err)), nil
			}

			outPath := strings.TrimSpace(req.GetString("output_path", ""))
			if outPath == "" {
				name := sanitizeName(payload.NodeID)
				if name == "" {
					name = "page"
				}
				outPath = filepath.Join(s.cfg.ScreenshotDir, fmt.Sprintf("%s_%d.png", name, time.Now().UnixMilli()))
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("create screenshot dir: %v", err)), nil
			}
			if err := os.WriteFile(outPath, imgBytes, 0o644); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("write screenshot file: %v", err)), nil
			}

			metaJSON, _ := json.Marshal(map[string]any{
				"node_id":   payload.NodeID,
				"path":      outPath,
				"bytes":     len(imgBytes),
				"mime_type": payload.MimeType,
			})

			returnImage := req.GetBool("return_image", true)
			if !returnImage {
				return mcp.NewToolResultText(string(metaJSON)), nil
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					mcp.NewTextContent(string(metaJSON)),
					mcp.NewImageContent(payload.Base64, payload.MimeType),
				},
			}, nil
		},
	)

	// 7. figma_execute
	s.addTool(
		mcp.NewTool("figma_execute",
			mcp.WithDescription("Execute JavaScript inside the Figma Plugin sandbox with (figma, helpers). Includes syntax pre-check, font caching/fallback, helpers.snapshot(node), LIFO rollback on error, and optional optimistic lock expected_revision."),
			mcp.WithString("code", mcp.Required(), mcp.Description("Async JS body receiving (figma, helpers)")),
			mcp.WithNumber("expected_revision", mcp.Description("Optional optimistic lock revision from latest read tool; rejects with STALE_REVISION if stale")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			code := strings.TrimSpace(req.GetString("code", ""))
			if code == "" {
				return mcp.NewToolResultError("code is required"), nil
			}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "execute", map[string]any{"code": code}, 30000, optionalExpectedRevision(req))
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 8. figma_update_nodes
	s.addTool(
		mcp.NewTool("figma_update_nodes",
			mcp.WithDescription("Batch update common properties (text, name, x, y, width, height, visible, fill, cornerRadius) on existing nodes."),
			mcp.WithArray("updates", mcp.Required(), mcp.Description("Array of {node_id, ...fields} objects")),
			mcp.WithNumber("expected_revision", mcp.Description("Optional optimistic lock revision from latest read tool; rejects with STALE_REVISION if stale")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			rawArgs := req.GetArguments()
			updates, ok := rawArgs["updates"]
			if !ok || updates == nil {
				return mcp.NewToolResultError("updates array is required"), nil
			}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "update_nodes", map[string]any{"updates": updates}, 15000, optionalExpectedRevision(req))
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 9. figma_delete_nodes
	s.addTool(
		mcp.NewTool("figma_delete_nodes",
			mcp.WithDescription("Delete nodes by node_id list."),
			mcp.WithArray("node_ids", mcp.Required(), mcp.Description("Array of node IDs to delete")),
			mcp.WithNumber("expected_revision", mcp.Description("Optional optimistic lock revision from latest read tool; rejects with STALE_REVISION if stale")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			rawArgs := req.GetArguments()
			ids, ok := rawArgs["node_ids"]
			if !ok || ids == nil {
				return mcp.NewToolResultError("node_ids array is required"), nil
			}
			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "delete_nodes", map[string]any{"node_ids": ids}, 15000, optionalExpectedRevision(req))
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}
			return mcp.NewToolResultText(attachRevision(resp.Data, resp.Revision)), nil
		},
	)

	// 10. figma_export_assets
	s.addTool(
		mcp.NewTool("figma_export_assets",
			mcp.WithDescription("Batch export PNG/SVG/JPG/PDF assets from Figma nodes to a local directory with sanitized filenames."),
			mcp.WithArray("node_ids", mcp.Required(), mcp.Description("Array of node IDs to export")),
			mcp.WithString("format", mcp.Description("Export format: svg, png, jpg, pdf (default svg)")),
			mcp.WithNumber("scale", mcp.Description("Export scale for raster formats (default 2)")),
			mcp.WithString("output_dir", mcp.Description("Output directory (defaults to ~/.figma-mcp/exports/)")),
			mcp.WithString("file_key", mcp.Description("Optional target file_key")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			rawArgs := req.GetArguments()
			ids, ok := rawArgs["node_ids"]
			if !ok || ids == nil {
				return mcp.NewToolResultError("node_ids array is required"), nil
			}
			format := strings.ToLower(strings.TrimSpace(req.GetString("format", "svg")))
			if format == "" {
				format = "svg"
			}
			scale := req.GetFloat("scale", 2)
			outDir := strings.TrimSpace(req.GetString("output_dir", ""))
			if outDir == "" {
				outDir = s.cfg.ExportDir
			}

			resp, err := s.callHub(ctx, req.GetString("file_key", ""), "export_assets", map[string]any{
				"node_ids": ids,
				"format":   format,
				"scale":    scale,
			}, 30000, nil)
			if err != nil {
				return formatHubError(err), nil
			}
			if !resp.OK {
				return formatProtoError(resp.Error), nil
			}

			var payload struct {
				Assets []struct {
					NodeID string `json:"node_id"`
					Name   string `json:"name"`
					Format string `json:"format"`
					Base64 string `json:"base64"`
				} `json:"assets"`
			}
			if err := json.Unmarshal(resp.Data, &payload); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("invalid export payload: %v", err)), nil
			}
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("create output_dir: %v", err)), nil
			}

			written := make([]map[string]any, 0, len(payload.Assets))
			for _, a := range payload.Assets {
				data, err := base64.StdEncoding.DecodeString(a.Base64)
				if err != nil {
					return mcp.NewToolResultError(fmt.Sprintf("decode asset %s: %v", a.NodeID, err)), nil
				}
				ext := strings.ToLower(strings.TrimPrefix(a.Format, "."))
				if ext == "" {
					ext = format
				}
				baseName := sanitizeName(a.Name)
				if baseName == "" {
					baseName = sanitizeName(a.NodeID)
				}
				if baseName == "" {
					baseName = "asset"
				}
				filename := baseName + "." + ext
				target := filepath.Join(outDir, filename)
				if err := os.WriteFile(target, data, 0o644); err != nil {
					return mcp.NewToolResultError(fmt.Sprintf("write asset %s: %v", target, err)), nil
				}
				written = append(written, map[string]any{
					"node_id": a.NodeID,
					"path":    target,
					"bytes":   len(data),
				})
			}
			summary, _ := json.Marshal(map[string]any{"output_dir": outDir, "files": written})
			return mcp.NewToolResultText(string(summary)), nil
		},
	)
}

var unsafeNameChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "..", "")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	s = unsafeNameChars.ReplaceAllString(s, "_")
	s = strings.Trim(s, "._-")
	return s
}
