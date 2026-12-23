package protocol

import (
	"encoding/json"
	"fmt"
)

const Version = "1"

const (
	CodeProtocolMismatch   = "PROTOCOL_MISMATCH"
	CodePluginDisconnected = "PLUGIN_DISCONNECTED"
	CodeFileNotFound       = "FILE_NOT_FOUND"
	CodeTimeout            = "TIMEOUT"
	CodePayloadTooLarge    = "PAYLOAD_TOO_LARGE"
	CodeScriptError        = "SCRIPT_ERROR"
	CodeStaleRevision      = "STALE_REVISION"
	CodeInvalidParams      = "INVALID_PARAMS"
	CodeInternalError      = "INTERNAL_ERROR"
)

const (
	MaxContextBytes = 64 * 1024
	MaxWSMessage    = 16 * 1024 * 1024
)

type Request struct {
	ID               string          `json:"id"`
	ProtocolVersion  string          `json:"protocol_version"`
	FileKey          string          `json:"file_key,omitempty"`
	Op               string          `json:"op"`
	Args             json.RawMessage `json:"args,omitempty"`
	TimeoutMs        int             `json:"timeout_ms,omitempty"`
	ExpectedRevision *uint64         `json:"expected_revision,omitempty"`
}

type ErrorPayload struct {
	Code       string          `json:"code"`
	Message    string          `json:"message"`
	Hint       string          `json:"hint,omitempty"`
	NextAction string          `json:"next_action,omitempty"`
	Rollback   json.RawMessage `json:"rollback,omitempty"`
}

type Response struct {
	ID              string          `json:"id"`
	ProtocolVersion string          `json:"protocol_version"`
	OK              bool            `json:"ok"`
	Revision        uint64          `json:"revision,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
	Error           *ErrorPayload   `json:"error,omitempty"`
}

type HelloMessage struct {
	Type            string `json:"type"`
	ProtocolVersion string `json:"protocol_version"`
	FileKey         string `json:"file_key"`
	FileName        string `json:"file_name"`
	PageName        string `json:"page_name"`
}

type ConnectedFile struct {
	FileKey     string `json:"file_key"`
	FileName    string `json:"file_name"`
	PageName    string `json:"page_name"`
	ConnectedAt string `json:"connected_at"`
	Active      bool   `json:"active"`
	Revision    uint64 `json:"revision"`
}

type HubMeta struct {
	PID             int    `json:"pid"`
	WSPort          int    `json:"ws_port"`
	SocketPath      string `json:"socket_path"`
	ProtocolVersion string `json:"protocol_version"`
	StartedAt       string `json:"started_at"`
}

func ValidateVersion(v string) error {
	if v != Version {
		return fmt.Errorf("protocol version mismatch: got %q, want %q", v, Version)
	}
	return nil
}

func NewOKResponse(id string, data json.RawMessage) Response {
	return Response{
		ID:              id,
		ProtocolVersion: Version,
		OK:              true,
		Data:            data,
	}
}

func NewErrorResponse(id, code, message, hint string) Response {
	return Response{
		ID:              id,
		ProtocolVersion: Version,
		OK:              false,
		Error: &ErrorPayload{
			Code:    code,
			Message: message,
			Hint:    hint,
		},
	}
}
