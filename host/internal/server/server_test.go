package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
)

func TestServerHandshakeAndEOF(t *testing.T) {
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	defer inReader.Close()
	defer outReader.Close()

	logBuf := new(bytes.Buffer)
	logger := logging.NewLogger(logBuf, logging.LevelDebug)
	srv := NewServer(inReader, outWriter, logger, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- srv.Run(ctx)
		_ = outWriter.Close()
	}()

	// Write hello request
	protoWriter := protocol.NewWriter(inWriter, 0)
	helloJSON := `{
		"protocol_version": 1,
		"request_id": "req-1",
		"action": "hello",
		"extension": {
			"name": "Breebly",
			"version": "1.0.0",
			"browser": "chrome"
		}
	}`
	if err := protoWriter.WriteMessage([]byte(helloJSON)); err != nil {
		t.Fatalf("failed to write hello: %v", err)
	}

	// Read response
	protoReader := protocol.NewReader(outReader, 0)
	respBytes, err := protoReader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read response: %v", err)
	}

	var resp protocol.HelloResultEvent
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("failed to parse hello_result: %v", err)
	}

	if resp.Event != "hello_result" {
		t.Errorf("expected event=hello_result, got %q", resp.Event)
	}
	if resp.RequestID != "req-1" {
		t.Errorf("expected request_id=req-1, got %q", resp.RequestID)
	}
	if len(resp.Capabilities) == 0 {
		t.Errorf("expected non-empty capabilities")
	}

	// Close stdin to simulate browser closing native port
	_ = inWriter.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("expected clean exit on EOF, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Errorf("server did not exit after EOF")
	}
}

func TestServerOpenFolder(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-openfolder-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	defer inReader.Close()
	defer outReader.Close()

	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)
	srv := NewServer(inReader, outWriter, logger, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	go func() {
		_ = srv.Run(ctx)
		_ = outWriter.Close()
	}()

	protoWriter := protocol.NewWriter(inWriter, 0)
	protoReader := protocol.NewReader(outReader, 0)

	// 1. Valid folder
	req1 := `{
		"protocol_version": 1,
		"request_id": "open-1",
		"action": "open_folder",
		"path": "` + tempDir + `"
	}`
	if err := protoWriter.WriteMessage([]byte(req1)); err != nil {
		t.Fatalf("write req1 failed: %v", err)
	}

	resp1Bytes, err := protoReader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read resp1: %v", err)
	}
	var res1 protocol.OpenFolderResultEvent
	_ = json.Unmarshal(resp1Bytes, &res1)
	if res1.RequestID != "open-1" {
		t.Errorf("expected reqID open-1, got %q", res1.RequestID)
	}

	// 2. Non-existent folder
	req2 := `{
		"protocol_version": 1,
		"request_id": "open-2",
		"action": "open_folder",
		"path": "/path/that/does/not/exist/987654321"
	}`
	if err := protoWriter.WriteMessage([]byte(req2)); err != nil {
		t.Fatalf("write req2 failed: %v", err)
	}

	resp2Bytes, err := protoReader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read resp2: %v", err)
	}
	var res2 protocol.OpenFolderResultEvent
	_ = json.Unmarshal(resp2Bytes, &res2)
	if res2.RequestID != "open-2" {
		t.Errorf("expected reqID open-2, got %q", res2.RequestID)
	}
	if res2.OK {
		t.Errorf("expected ok=false for non-existent directory")
	}
	if res2.Error == nil || *res2.Error == "" {
		t.Errorf("expected non-empty error message")
	}

	_ = inWriter.Close()
}

func TestServerUnknownAction(t *testing.T) {
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	defer inReader.Close()
	defer outReader.Close()

	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)
	srv := NewServer(inReader, outWriter, logger, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	go func() {
		_ = srv.Run(ctx)
		_ = outWriter.Close()
	}()

	protoWriter := protocol.NewWriter(inWriter, 0)
	protoReader := protocol.NewReader(outReader, 0)

	_ = protoWriter.WriteMessage([]byte(`{"action":"bogus_action","request_id":"req-99"}`))

	respBytes, err := protoReader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read response: %v", err)
	}

	var protoErr protocol.ProtocolErrorEvent
	if err := json.Unmarshal(respBytes, &protoErr); err != nil {
		t.Fatalf("failed to unmarshal protocol error: %v", err)
	}

	if protoErr.Event != "protocol_error" || protoErr.Code != protocol.ErrCodeInvalidRequest {
		t.Errorf("unexpected error event: %+v", protoErr)
	}

	_ = inWriter.Close()
}

type listRequestCounter struct {
	JobHandler
	calls int
}

func (h *listRequestCounter) HandleListJobs(context.Context, *protocol.ListJobsRequest, *protocol.Writer, *logging.Logger) error {
	h.calls++
	return nil
}

func TestMalformedActionFields(t *testing.T) {
	// Isolate native tools and app data if dispatch regresses.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, req := range []string{
		`{"action":"hello","request_id":"r","extension":42}`,
		`{"action":"pick_folder","request_id":"r","title":false}`,
		`{"action":"list_jobs","request_id":"r","history_limit":"one"}`,
		`{"action":"list_jobs","request_id":"r","include_history":123}`,
	} {
		var in, out bytes.Buffer
		if err := protocol.NewWriter(&in, 0).WriteMessage([]byte(req)); err != nil {
			t.Fatal(err)
		}
		h := new(listRequestCounter)
		if err := NewServer(&in, &out, logging.NewLogger(io.Discard, logging.LevelDebug), h).Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if h.calls != 0 {
			t.Errorf("%s: delegated malformed request", req)
			continue
		}
		data, err := protocol.NewReader(&out, 0).ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var event protocol.ProtocolErrorEvent
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Event != "protocol_error" || event.Code != protocol.ErrCodeInvalidRequest || event.RequestID != "r" || out.Len() != 0 {
			t.Errorf("%s: got %s", req, data)
		}
	}
}
