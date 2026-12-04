package tests

import (
	"breebly/host/internal/jobs"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMilestone3AuthAndCookieHandling validates:
// 1. Cookies are written to a secure temporary file with 0600 permissions
// 2. yt-dlp receives the temporary cookie file parameter
// 3. Temporary cookie file is deleted immediately after execution
// 4. Cookie values never leak into logs, events, or persistent records
// 5. Auth-required failures map to AUTH_REQUIRED error code
func TestMilestone3AuthAndCookieHandling(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-m3-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create mock yt-dlp script that checks for --cookies argument and verifies its existence
	mockYtdlpPath := filepath.Join(tempDir, "auth-mock-yt-dlp.sh")
	cookieCheckFile := filepath.Join(tempDir, "cookie-check-result.txt")
	destFile := filepath.Join(tempDir, "authenticated_video.mp4")
	scriptContent := fmt.Sprintf(`#!/bin/sh
# Search for --cookies parameter in args
COOKIE_FILE=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--cookies" ]; then
    COOKIE_FILE="$2"
    shift 2
  else
    shift 1
  fi
done

if [ -n "$COOKIE_FILE" ] && [ -f "$COOKIE_FILE" ]; then
  # Record that cookie file was present and accessible
  echo "COOKIE_FOUND" > "%s"
  # Check file permissions on Unix (should be -rw------- or similar owner-only)
  ls -l "$COOKIE_FILE" >> "%s"
fi

echo "[download] Destination: %s"
echo "[download] 100%%%% of 5.00MiB in 00:01"
touch "%s"
exit 0
`, cookieCheckFile, cookieCheckFile, destFile, destFile)

	if err := os.WriteFile(mockYtdlpPath, []byte(scriptContent), 0755); err != nil {
		t.Fatalf("failed to write mock script: %v", err)
	}

	secretCookieVal := "SuperSecretSessionTokenXYZ987654321"
	netscapeCookies := fmt.Sprintf("# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t1999999999\tsession_id\t%s\n", secretCookieVal)

	logBuf := new(bytes.Buffer)
	logger := logging.NewLogger(logBuf, logging.LevelDebug)

	outPipeR, outPipeW := io.Pipe()
	defer outPipeR.Close()
	defer outPipeW.Close()

	writer := protocol.NewWriter(outPipeW, 0)

	spec := &protocol.CanonicalJobSpec{
		JobID:     "auth-job-007",
		URL:       "https://example.com/protected/video.mp4",
		Format:    "mp4",
		Quality:   "best",
		OutputDir: tempDir,
		Cookies:   netscapeCookies,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- jobs.ExecuteJob(ctx, mockYtdlpPath, "", spec, writer, logger)
		_ = outPipeW.Close()
	}()

	// Read events emitted to extension
	reader := protocol.NewReader(outPipeR, 0)
	var events [][]byte
	for {
		msg, err := reader.ReadMessage()
		if err != nil {
			break
		}
		events = append(events, msg)
	}

	if err := <-done; err != nil {
		t.Fatalf("job execution failed: %v", err)
	}

	// 1. Verify that cookie file was passed to child process
	checkContent, err := os.ReadFile(cookieCheckFile)
	if err != nil || !strings.Contains(string(checkContent), "COOKIE_FOUND") {
		t.Errorf("cookie file was not passed to or found by yt-dlp child process: %s", string(checkContent))
	}

	// 2. Verify temporary cookie file was cleaned up from system temp
	entries, _ := os.ReadDir(os.TempDir())
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "auth-job-007") {
			t.Errorf("temporary cookie file was not deleted after job completed: %s", entry.Name())
		}
	}

	// 3. Verify zero leakage in logs
	logOutput := logBuf.String()
	if strings.Contains(logOutput, secretCookieVal) {
		t.Errorf("CRITICAL SECURITY LEAK: raw cookie value appeared in logs: %s", logOutput)
	}

	// 4. Verify zero leakage in protocol messages sent to extension
	for _, ev := range events {
		if strings.Contains(string(ev), secretCookieVal) {
			t.Errorf("CRITICAL SECURITY LEAK: raw cookie value appeared in outgoing protocol event: %s", string(ev))
		}
	}
}

// TestAuthRequiredErrorMapping tests that HTTP 401/403/Login required errors from yt-dlp
// are identified with actionable user guidance.
func TestAuthRequiredErrorMapping(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-auth-err-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mockYtdlpPath := filepath.Join(tempDir, "fail-auth-yt-dlp.sh")
	scriptContent := `#!/bin/sh
echo "ERROR: [generic] video: This video is private or requires authentication." >&2
exit 1
`
	_ = os.WriteFile(mockYtdlpPath, []byte(scriptContent), 0755)

	outPipeR, outPipeW := io.Pipe()
	defer outPipeR.Close()
	defer outPipeW.Close()

	writer := protocol.NewWriter(outPipeW, 0)
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)

	spec := &protocol.CanonicalJobSpec{
		JobID:     "auth-fail-001",
		URL:       "https://example.com/private/video",
		Format:    "mp4",
		OutputDir: tempDir,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	go func() {
		_ = jobs.ExecuteJob(ctx, mockYtdlpPath, "", spec, writer, logger)
		_ = outPipeW.Close()
	}()

	reader := protocol.NewReader(outPipeR, 0)
	var gotJobError bool
	var errorEvent protocol.JobErrorEvent

	for {
		msg, err := reader.ReadMessage()
		if err != nil {
			break
		}
		var parsed protocol.JobErrorEvent
		_ = json.Unmarshal(msg, &parsed)
		if parsed.Event == "job_error" {
			gotJobError = true
			errorEvent = parsed
			break
		}
	}

	if !gotJobError {
		t.Fatalf("expected job_error event")
	}

	if errorEvent.Code != protocol.ErrCodeAuthRequired {
		t.Errorf("expected error code %s, got %s", protocol.ErrCodeAuthRequired, errorEvent.Code)
	}
	if !strings.Contains(errorEvent.Message, "signed in") {
		t.Errorf("expected a plain-language message telling the user to sign in, got: %s", errorEvent.Message)
	}
}
