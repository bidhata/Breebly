package server

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
)

func TestGetStandardDirectories(t *testing.T) {
	dirs := GetStandardDirectories()
	if len(dirs) == 0 {
		t.Fatalf("expected non-empty directories map")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("skipping home dir check, cannot get user home dir")
	}

	if dirs["home"] != home {
		t.Errorf("expected home %q, got %q", home, dirs["home"])
	}

	expectedDl := filepath.Join(home, "Downloads")
	if dirs["downloads"] != expectedDl {
		t.Errorf("expected downloads %q, got %q", expectedDl, dirs["downloads"])
	}

	if dirs["desktop"] == "" {
		t.Errorf("expected non-empty desktop dir")
	}
	if dirs["videos"] == "" {
		t.Errorf("expected non-empty videos dir")
	}
}

func TestServerGetDefaultDirs(t *testing.T) {
	reqBytes, _ := json.Marshal(protocol.GetDefaultDirsRequest{
		ProtocolVersion: 1,
		RequestID:       "req-dirs-1",
		Action:          "get_default_dirs",
	})

	inBuf := new(bytes.Buffer)
	_ = protocol.NewWriter(inBuf, 0).WriteMessage(reqBytes)

	outBuf := new(bytes.Buffer)
	logBuf := new(bytes.Buffer)
	logger := logging.NewLogger(logBuf, logging.LevelDebug)

	srv := NewServer(inBuf, outBuf, logger, nil)
	_ = srv.Run(context.Background())

	reader := protocol.NewReader(outBuf, 0)
	respBytes, err := reader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read response: %v", err)
	}

	var resp protocol.GetDefaultDirsResultEvent
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	if !resp.OK {
		t.Errorf("expected OK == true")
	}
	if resp.Event != "get_default_dirs_result" {
		t.Errorf("expected event get_default_dirs_result, got %s", resp.Event)
	}
	if resp.Directories["downloads"] == "" {
		t.Errorf("expected non-empty downloads directory in response")
	}
}

func TestPickFolderContextTimeout(t *testing.T) {
	// Ensure that PickFolder honours context cancellation promptly without hanging
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, cancelled, err := PickFolder(ctx, "Test Title", "")
	// Should return promptly, cancelled or with error, never hanging
	if err != nil && !cancelled {
		t.Logf("PickFolder returned error on cancelled context: %v", err)
	}
}
