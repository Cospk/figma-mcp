package mcpserver_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/Cospk/figma-mcp/internal/config"
	"github.com/Cospk/figma-mcp/internal/mcpserver"
	"github.com/Cospk/figma-mcp/internal/protocol"
)

type fakeCaller struct {
	lastReq protocol.Request
	fn      func(context.Context, protocol.Request) (protocol.Response, error)
}

func (f *fakeCaller) Call(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	f.lastReq = req
	return f.fn(ctx, req)
}

func TestRegistersAllTenTools(t *testing.T) {
	cfg := config.ForBaseDir(t.TempDir())
	srv := mcpserver.New(cfg, &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.NewOKResponse(req.ID, json.RawMessage(`{}`)), nil
		},
	})

	expected := []string{
		"figma_status",
		"figma_set_active_file",
		"figma_get_context",
		"figma_get_selection",
		"figma_get_tokens",
		"figma_screenshot",
		"figma_execute",
		"figma_update_nodes",
		"figma_delete_nodes",
		"figma_export_assets",
	}

	got := srv.ToolNames()
	if len(got) != len(expected) {
		t.Fatalf("expected %d tools, got %d: %v", len(expected), len(got), got)
	}
	nameSet := map[string]bool{}
	for _, n := range got {
		nameSet[n] = true
	}
	for _, want := range expected {
		if !nameSet[want] {
			t.Errorf("missing tool %q", want)
		}
	}
}

func TestScreenshotSavesFileAndHonorsReturnImage(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.ForBaseDir(tmp)
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	b64 := base64.StdEncoding.EncodeToString(pngBytes)

	caller := &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			payload, _ := json.Marshal(map[string]any{
				"node_id":   "1:2",
				"mime_type": "image/png",
				"base64":    b64,
			})
			return protocol.NewOKResponse(req.ID, payload), nil
		},
	}
	srv := mcpserver.New(cfg, caller)

	// 1. Default return_image=true
	outPath := filepath.Join(tmp, "shot1.png")
	res, err := srv.InvokeTool(context.Background(), "figma_screenshot", map[string]any{
		"node_id":     "1:2",
		"output_path": outPath,
	})
	if err != nil {
		t.Fatalf("figma_screenshot failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res)
	}
	saved, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("expected saved screenshot at %s: %v", outPath, err)
	}
	if string(saved) != string(pngBytes) {
		t.Fatalf("saved bytes mismatch")
	}
	hasImage := false
	for _, c := range res.Content {
		if _, ok := mcp.AsImageContent(c); ok {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatalf("expected image content when return_image=true")
	}

	// 2. return_image=false skips base64 image content
	outPath2 := filepath.Join(tmp, "shot2.png")
	res2, err := srv.InvokeTool(context.Background(), "figma_screenshot", map[string]any{
		"node_id":      "1:2",
		"output_path":  outPath2,
		"return_image": false,
	})
	if err != nil {
		t.Fatalf("figma_screenshot(no image) failed: %v", err)
	}
	for _, c := range res2.Content {
		if _, ok := mcp.AsImageContent(c); ok {
			t.Fatalf("did not expect image content when return_image=false")
		}
	}
}

func TestExportAssetsSanitizesFilenames(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.ForBaseDir(tmp)
	outDir := filepath.Join(tmp, "exports")
	svgB64 := base64.StdEncoding.EncodeToString([]byte("<svg/>"))

	caller := &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			payload, _ := json.Marshal(map[string]any{
				"assets": []map[string]any{
					{"node_id": "1:1", "name": "../../evil/icon", "format": "svg", "base64": svgB64},
				},
			})
			return protocol.NewOKResponse(req.ID, payload), nil
		},
	}
	srv := mcpserver.New(cfg, caller)

	res, err := srv.InvokeTool(context.Background(), "figma_export_assets", map[string]any{
		"node_ids":   []any{"1:1"},
		"format":     "svg",
		"output_dir": outDir,
	})
	if err != nil || res.IsError {
		t.Fatalf("figma_export_assets failed: err=%v res=%+v", err, res)
	}

	// Must never write outside outDir.
	if _, err := os.Stat(filepath.Join(tmp, "evil")); !os.IsNotExist(err) {
		t.Fatalf("path traversal detected!")
	}
	entries, err := os.ReadDir(outDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 exported file in %s, got entries=%v err=%v", outDir, entries, err)
	}
}

func TestExecuteRequiresCodeParam(t *testing.T) {
	srv := mcpserver.New(config.ForBaseDir(t.TempDir()), &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.NewOKResponse(req.ID, json.RawMessage(`{}`)), nil
		},
	})

	res, err := srv.InvokeTool(context.Background(), "figma_execute", map[string]any{})
	if err != nil {
		t.Fatalf("unexpected go error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError=true when code is missing")
	}
}

func TestSetActiveFileRequiresFileKey(t *testing.T) {
	srv := mcpserver.New(config.ForBaseDir(t.TempDir()), &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			return protocol.NewOKResponse(req.ID, json.RawMessage(`{}`)), nil
		},
	})

	res, err := srv.InvokeTool(context.Background(), "figma_set_active_file", map[string]any{})
	if err != nil {
		t.Fatalf("unexpected go error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError=true when file_key is missing")
	}
}

func TestWriteToolsForwardExpectedRevisionAndReadToolsIncludeRevision(t *testing.T) {
	caller := &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			resp := protocol.NewOKResponse(req.ID, json.RawMessage(`{"tree":{"id":"0:1"}}`))
			resp.Revision = 7
			return resp, nil
		},
	}
	srv := mcpserver.New(config.ForBaseDir(t.TempDir()), caller)

	// Read tool includes revision in returned JSON text.
	readRes, err := srv.InvokeTool(context.Background(), "figma_get_context", map[string]any{"depth": 2})
	if err != nil || readRes.IsError {
		t.Fatalf("figma_get_context failed: err=%v res=%+v", err, readRes)
	}
	txt, ok := mcp.AsTextContent(readRes.Content[0])
	if !ok {
		t.Fatalf("expected text content")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(txt.Text), &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if parsed["revision"] != float64(7) {
		t.Fatalf("expected revision=7 in get_context output, got %v", parsed["revision"])
	}

	// Write tools forward expected_revision when supplied.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"figma_execute", map[string]any{"code": "return 1;", "expected_revision": float64(7)}},
		{"figma_update_nodes", map[string]any{"updates": []any{}, "expected_revision": float64(7)}},
		{"figma_delete_nodes", map[string]any{"node_ids": []any{"1:1"}, "expected_revision": float64(7)}},
	} {
		res, err := srv.InvokeTool(context.Background(), tc.name, tc.args)
		if err != nil || res.IsError {
			t.Fatalf("%s failed: err=%v res=%+v", tc.name, err, res)
		}
		if caller.lastReq.ExpectedRevision == nil || *caller.lastReq.ExpectedRevision != 7 {
			t.Fatalf("%s did not forward expected_revision=7, got %v", tc.name, caller.lastReq.ExpectedRevision)
		}
	}
}

func TestExecuteErrorPreservesRollbackAndNextAction(t *testing.T) {
	caller := &fakeCaller{
		fn: func(ctx context.Context, req protocol.Request) (protocol.Response, error) {
			resp := protocol.NewErrorResponse(req.ID, protocol.CodeScriptError, "script failed", "cleanup leftover")
			resp.Error.NextAction = "Call figma_delete_nodes for 10:2"
			resp.Error.Rollback = json.RawMessage(`{"status":"partial","removed_nodes":1,"failed_node_ids":["10:2"],"untracked_mutation_warning":false}`)
			return resp, nil
		},
	}
	srv := mcpserver.New(config.ForBaseDir(t.TempDir()), caller)

	res, err := srv.InvokeTool(context.Background(), "figma_execute", map[string]any{"code": "throw new Error('x')"})
	if err != nil {
		t.Fatalf("unexpected go error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError=true")
	}
	txt, ok := mcp.AsTextContent(res.Content[0])
	if !ok {
		t.Fatalf("expected text content")
	}
	if !containsAll(txt.Text, `"status":"partial"`, `"10:2"`, "Call figma_delete_nodes for 10:2") {
		t.Fatalf("expected rollback JSON and next_action in tool error, got:\n%s", txt.Text)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !containsStr(s, sub) {
			return false
		}
	}
	return true
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && (func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})())
}

