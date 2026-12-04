package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"breebly/host/internal/jobs"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
	"breebly/host/internal/storage"
)

func TestMilestone4QueueAndConcurrency(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m4-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, err := storage.NewStateStore(tempDir, 50)
	if err != nil {
		t.Fatalf("NewStateStore failed: %v", err)
	}

	mgr := jobs.NewManager(store)
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)

	// Set concurrency to 2
	outBuf := new(bytes.Buffer)
	writer := protocol.NewWriter(outBuf, 0)
	ctx := context.Background()

	if err := mgr.HandleSetConcurrency(ctx, 2, writer, logger); err != nil {
		t.Fatalf("HandleSetConcurrency failed: %v", err)
	}

	// Verify list_jobs returns concurrency 2
	listOut := new(bytes.Buffer)
	listWriter := protocol.NewWriter(listOut, 0)
	req := &protocol.ListJobsRequest{
		ProtocolVersion: 1,
		RequestID:       "req-list-1",
		Action:          "list_jobs",
	}

	if err := mgr.HandleListJobs(ctx, req, listWriter, logger); err != nil {
		t.Fatalf("HandleListJobs failed: %v", err)
	}

	reader := protocol.NewReader(listOut, 0)
	respBytes, err := reader.ReadMessage()
	if err != nil {
		t.Fatalf("read list_jobs response failed: %v", err)
	}

	var parsed map[string]any
	_ = json.Unmarshal(respBytes, &parsed)

	if parsed["concurrency"].(float64) != 2 {
		t.Errorf("expected concurrency 2, got %v", parsed["concurrency"])
	}
}

func TestMilestone4PersistenceAndCrashRecovery(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m4-recover-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// 1. Initial session: store has an interrupted job
	store1, _ := storage.NewStateStore(tempDir, 50)
	_ = store1.SaveJob(&storage.PersistedJob{
		JobID:     "interrupted-job-1",
		URL:       "https://example.com/movie.mp4",
		Title:     "Crash Movie",
		State:     "downloading",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	})

	// 2. New host process starts up and loads from disk
	store2, _ := storage.NewStateStore(tempDir, 50)
	mgr2 := jobs.NewManager(store2)

	// Verify that the interrupted job is reported as "interrupted"
	listOut := new(bytes.Buffer)
	listWriter := protocol.NewWriter(listOut, 0)
	_ = mgr2.HandleListJobs(context.Background(), &protocol.ListJobsRequest{Action: "list_jobs"}, listWriter, logging.NewLogger(new(bytes.Buffer), logging.LevelDebug))

	reader := protocol.NewReader(listOut, 0)
	respBytes, _ := reader.ReadMessage()

	var resp struct {
		History []*storage.PersistedJob `json:"history"`
	}
	_ = json.Unmarshal(respBytes, &resp)

	if len(resp.History) != 1 {
		t.Fatalf("expected 1 history item, got %d", len(resp.History))
	}

	if resp.History[0].JobID != "interrupted-job-1" {
		t.Errorf("job_id mismatch: %s", resp.History[0].JobID)
	}
	if resp.History[0].State != "interrupted" {
		t.Errorf("expected state 'interrupted' after crash recovery, got %q", resp.History[0].State)
	}
	if resp.History[0].ErrorCode != "INTERRUPTED" {
		t.Errorf("expected error code INTERRUPTED, got %q", resp.History[0].ErrorCode)
	}
}

func TestMilestone4ForgetHistory(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m4-forget-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, _ := storage.NewStateStore(tempDir, 50)
	_ = store.SaveJob(&storage.PersistedJob{JobID: "j-done", State: "completed"})

	mgr := jobs.NewManager(store)
	outBuf := new(bytes.Buffer)
	writer := protocol.NewWriter(outBuf, 0)
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)

	if err := mgr.HandleForgetHistory(context.Background(), writer, logger); err != nil {
		t.Fatalf("HandleForgetHistory failed: %v", err)
	}

	// Verify history is empty
	all, _ := store.LoadAll()
	if len(all) != 0 {
		t.Errorf("expected store to be empty after forget_history, got %d items", len(all))
	}
}
