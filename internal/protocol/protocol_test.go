package protocol_test

import (
	"encoding/json"
	"testing"

	"github.com/Cospk/figma-mcp/internal/protocol"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	req := protocol.Request{
		ID:              "req_1",
		ProtocolVersion: protocol.Version,
		FileKey:         "file_abc",
		Op:              "get_context",
		Args:            json.RawMessage(`{"depth":2}`),
		TimeoutMs:       5000,
	}

	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var decoded protocol.Request
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	if decoded.ID != req.ID || decoded.ProtocolVersion != protocol.Version || decoded.FileKey != req.FileKey || decoded.Op != req.Op || decoded.TimeoutMs != req.TimeoutMs {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", decoded, req)
	}
}

func TestValidateVersion(t *testing.T) {
	if err := protocol.ValidateVersion(protocol.Version); err != nil {
		t.Fatalf("expected current version %q to be valid, got: %v", protocol.Version, err)
	}
	if err := protocol.ValidateVersion("999"); err == nil {
		t.Fatal("expected mismatched version to return error")
	}
	if err := protocol.ValidateVersion(""); err == nil {
		t.Fatal("expected empty version to return error")
	}
}

func TestErrorResponseHelper(t *testing.T) {
	resp := protocol.NewErrorResponse("req_2", protocol.CodePluginDisconnected, "no plugin", "open figma")
	if resp.OK {
		t.Fatal("expected OK=false")
	}
	if resp.ID != "req_2" || resp.ProtocolVersion != protocol.Version {
		t.Fatalf("unexpected envelope metadata: %+v", resp)
	}
	if resp.Error == nil || resp.Error.Code != protocol.CodePluginDisconnected || resp.Error.Message != "no plugin" || resp.Error.Hint != "open figma" {
		t.Fatalf("unexpected error payload: %+v", resp.Error)
	}
}
