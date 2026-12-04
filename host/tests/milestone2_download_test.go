package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"breebly/host/internal/jobs"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
)

// createMockYtdlpBinary builds a small script or Go program acting as yt-dlp for integration testing.
func createMockYtdlp(t *testing.T, dir string) string {
	scriptPath := filepath.Join(dir, "mock-yt-dlp.sh")
	outFile := filepath.Join(dir, "mock_sample_video.mp4")
	scriptContent := fmt.Sprintf(`#!/bin/sh
# Check if cancelled
trap 'exit 130' TERM INT

# Simulate progress lines
echo "[download] Destination: %s"
echo "[download]   0.0%% of ~  10.00MiB at    2.50MiB/s ETA 00:04"
sleep 0.05
echo "[download]  50.0%% of ~  10.00MiB at    5.00MiB/s ETA 00:02"
sleep 0.05
echo "[download] 100.0%% of 10.00MiB in 00:02"
echo "[Merger] Merging formats into \"%s\""

# Touch the destination file
touch "%s"
exit 0
`, outFile, outFile, outFile)
	if err := os.WriteFile(scriptPath, []byte(scriptContent), 0755); err != nil {
		t.Fatalf("failed to create mock yt-dlp: %v", err)
	}
	return scriptPath
}

func TestMilestone2OneWorkingDownload(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m2-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mockYtdlpPath := createMockYtdlp(t, tempDir)

	outPipeR, outPipeW := io.Pipe()
	defer outPipeR.Close()
	defer outPipeW.Close()

	writer := protocol.NewWriter(outPipeW, 0)
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)

	spec := &protocol.CanonicalJobSpec{
		JobID:     "m2-job-12345",
		URL:       "https://example.com/test-media/video.mp4",
		Title:     "Sample Authorized Test Video",
		Format:    "mp4",
		Quality:   "best",
		OutputDir: tempDir,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Run job in goroutine
	done := make(chan error, 1)
	go func() {
		done <- jobs.ExecuteJob(ctx, mockYtdlpPath, "", spec, writer, logger)
		_ = outPipeW.Close()
	}()

	// Read events emitted by runner
	reader := protocol.NewReader(outPipeR, 0)
	var events []map[string]any
	var completedEvent *protocol.JobCompleteEvent

	for {
		msg, err := reader.ReadMessage()
		if err != nil {
			break
		}
		var parsed map[string]any
		_ = json.Unmarshal(msg, &parsed)
		events = append(events, parsed)

		if parsed["event"] == "job_complete" {
			var comp protocol.JobCompleteEvent
			_ = json.Unmarshal(msg, &comp)
			completedEvent = &comp
		}
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ExecuteJob failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("ExecuteJob timed out")
	}

	if completedEvent == nil {
		t.Fatalf("expected job_complete event, got events: %+v", events)
	}
	if completedEvent.JobID != "m2-job-12345" {
		t.Errorf("job_id mismatch: got %s, want m2-job-12345", completedEvent.JobID)
	}
	if completedEvent.State != "completed" {
		t.Errorf("state mismatch: got %s, want completed", completedEvent.State)
	}

	// Verify that progress events were emitted
	hasProgress := false
	for _, ev := range events {
		if ev["event"] == "job_update" && ev["percent"] != nil {
			hasProgress = true
			break
		}
	}
	if !hasProgress {
		t.Errorf("expected at least one job_update progress event")
	}
}

func TestMilestone2JobCancellation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m2-cancel-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create long-running mock script
	scriptPath := filepath.Join(tempDir, "slow-yt-dlp.sh")
	scriptContent := `#!/bin/sh
trap 'exit 130' TERM INT
echo "[download]  10.0% of ~ 100.00MiB at 1.00MiB/s ETA 01:30"
for i in $(seq 1 50); do
  sleep 0.1
done
exit 0
`
	_ = os.WriteFile(scriptPath, []byte(scriptContent), 0755)

	outPipeR, outPipeW := io.Pipe()
	defer outPipeR.Close()
	defer outPipeW.Close()

	writer := protocol.NewWriter(outPipeW, 0)
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)

	spec := &protocol.CanonicalJobSpec{
		JobID:     "cancel-job-999",
		URL:       "https://example.com/slow-video.mp4",
		Format:    "mp4",
		OutputDir: tempDir,
	}

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- jobs.ExecuteJob(ctx, scriptPath, "", spec, writer, logger)
		_ = outPipeW.Close()
	}()

	// Wait briefly for process to start, then cancel
	time.Sleep(100 * time.Millisecond)
	cancel()

	// Read events
	reader := protocol.NewReader(outPipeR, 0)
	var gotCancelError bool

	for {
		msg, err := reader.ReadMessage()
		if err != nil {
			break
		}
		var ev protocol.JobErrorEvent
		_ = json.Unmarshal(msg, &ev)
		if ev.Event == "job_error" && ev.Code == protocol.ErrCodeCancelled {
			gotCancelError = true
		}
	}

	<-done

	if !gotCancelError {
		t.Errorf("expected job_error event with code CANCELLED")
	}
}
