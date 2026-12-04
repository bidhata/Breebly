package auth

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"breebly/host/internal/logging"
)

func TestTempCookieManagerLifecycle(t *testing.T) {
	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)
	mgr := NewTempCookieManager(logger)

	testCookies := "# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t0\ttest\tval123\n"
	jobID := "job-cookie-test-42"

	filePath, cleanup, err := mgr.WriteTempCookieFile(jobID, testCookies)
	if err != nil {
		t.Fatalf("WriteTempCookieFile failed: %v", err)
	}
	if filePath == "" {
		t.Fatalf("expected non-empty file path")
	}

	// Verify file exists on disk and content matches
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("failed to read created cookie file: %v", err)
	}
	if string(content) != testCookies {
		t.Errorf("content mismatch in temp cookie file")
	}

	// Run cleanup
	cleanup()

	// Verify file is deleted
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Errorf("temp cookie file was not deleted after cleanup: %s", filePath)
	}
}

func TestCleanStaleTempFiles(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-stale-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	logger := logging.NewLogger(new(bytes.Buffer), logging.LevelDebug)
	mgr := &TempCookieManager{
		baseDir: tempDir,
		logger:  logger,
	}

	// Create an old stale cookie file (modTime 3 hours ago)
	staleFile := filepath.Join(tempDir, CookieFilePrefix+"stale-1"+CookieFileSuffix)
	_ = os.WriteFile(staleFile, []byte("stale-data"), 0600)
	threeHoursAgo := time.Now().Add(-3 * time.Hour)
	_ = os.Chtimes(staleFile, threeHoursAgo, threeHoursAgo)

	// Create a fresh cookie file (modTime now)
	freshFile := filepath.Join(tempDir, CookieFilePrefix+"fresh-1"+CookieFileSuffix)
	_ = os.WriteFile(freshFile, []byte("fresh-data"), 0600)

	// Create an unrelated file
	unrelatedFile := filepath.Join(tempDir, "other-file.txt")
	_ = os.WriteFile(unrelatedFile, []byte("keep-me"), 0600)

	cleaned := mgr.CleanStaleTempFiles()
	if cleaned != 1 {
		t.Errorf("expected 1 stale file cleaned, got %d", cleaned)
	}

	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Errorf("stale file was not removed")
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Errorf("fresh file was unexpectedly removed")
	}
	if _, err := os.Stat(unrelatedFile); err != nil {
		t.Errorf("unrelated file was unexpectedly removed")
	}
}

func TestPropCookieCleanupReportsOutcome(t *testing.T) {
	var out bytes.Buffer
	m := &TempCookieManager{baseDir: t.TempDir(), logger: logging.NewLogger(&out, logging.LevelDebug)}
	path, cleanup, err := m.WriteTempCookieFile("fixture", "fixture-content")
	if err != nil {
		t.Fatal(err)
	}
	// Model a removal failure portably, including when tests run as root.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(path, "marker")
	if err := os.WriteFile(child, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if !strings.Contains(out.String(), "[WARN]") || strings.Contains(out.String(), "Cleaned up") {
		t.Fatalf("failed removal: %q", out.String())
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	cleanup()
	if !strings.Contains(out.String(), "Cleaned up") {
		t.Fatalf("successful retry: %q", out.String())
	}
	out.Reset()
	cleanup()
	if out.Len() != 0 {
		t.Fatalf("repeated cleanup: %q", out.String())
	}
}
