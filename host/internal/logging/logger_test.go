package logging

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestRedaction(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		contains string
		excludes string
	}{
		{
			name:     "Authorization Bearer",
			input:    "Making request with Authorization: Bearer super_secret_token_12345",
			contains: "Authorization: Bearer [REDACTED]",
			excludes: "super_secret_token_12345",
		},
		{
			name:     "Cookie header",
			input:    "Headers: Cookie: session_id=xyz987; user=admin",
			contains: "Cookie: [REDACTED]",
			excludes: "session_id=xyz987",
		},
		{
			name: "Netscape cookie line",
			input: "# Netscape HTTP Cookie File\n" +
				".example.com\tTRUE\t/\tTRUE\t1799999999\tsession_token\tSuperSecretCookieValue123\n",
			contains: "[REDACTED_COOKIE_VALUE]",
			excludes: "SuperSecretCookieValue123",
		},
		{
			name:     "Sensitive URL query parameter",
			input:    "Downloading https://cdn.example.com/stream.m3u8?token=abcdef123456&res=1080p",
			contains: "token=[REDACTED]",
			excludes: "abcdef123456",
		},
		{
			name:     "Harmless URL untouched",
			input:    "Downloading https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			contains: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			excludes: "[REDACTED]",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			redacted := RedactString(tc.input)
			if !strings.Contains(redacted, tc.contains) {
				t.Errorf("expected redacted output to contain %q, got: %q", tc.contains, redacted)
			}
			if tc.excludes != "" && strings.Contains(redacted, tc.excludes) {
				t.Errorf("redacted output still contains sensitive data %q: %q", tc.excludes, redacted)
			}
		})
	}
}

func TestLoggerLevels(t *testing.T) {
	buf := new(bytes.Buffer)
	logger := NewLogger(buf, LevelInfo)

	logger.Debug("test", "this should be suppressed")
	if buf.Len() > 0 {
		t.Errorf("debug message was logged when min level is Info: %s", buf.String())
	}

	logger.Info("test", "user signed in with Authorization: Bearer token123")
	out := buf.String()
	if !strings.Contains(out, "[INFO]") || !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected redacted info message, got: %s", out)
	}
	if strings.Contains(out, "token123") {
		t.Errorf("unredacted token appeared in log: %s", out)
	}
}

func TestFileLoggerRotation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-log-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	logger, err := NewFileLogger(tempDir, LevelDebug)
	if err != nil {
		t.Fatalf("failed to create FileLogger: %v", err)
	}
	logger.maxSize = 200 // Set small threshold to force rotation

	// Write enough entries to exceed 200 bytes
	for i := range 10 {
		logger.Info("rotate_test", "Logging test entry index %d with some padding characters", i)
	}
	_ = logger.Close()

	// Check that backup file was created
	files, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("failed to read temp dir: %v", err)
	}

	foundHostLog := false
	foundBackup := false
	for _, f := range files {
		if f.Name() == "host.log" {
			foundHostLog = true
		}
		if f.Name() == "host.log.1" {
			foundBackup = true
		}
	}

	if !foundHostLog || !foundBackup {
		t.Errorf("expected host.log and host.log.1, found files: %v", files)
	}
}
