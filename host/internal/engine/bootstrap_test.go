package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"breebly/host/internal/protocol"
)

func TestGetYtdlpDownloadInfo(t *testing.T) {
	tests := []struct {
		goos     string
		goarch   string
		wantFile string
	}{
		{"windows", "amd64", "yt-dlp.exe"},
		{"darwin", "arm64", "yt-dlp"},
		{"linux", "amd64", "yt-dlp"},
		{"linux", "arm64", "yt-dlp"},
	}

	for _, tc := range tests {
		url, filename, err := GetYtdlpDownloadInfo(tc.goos, tc.goarch)
		if err != nil {
			t.Errorf("error for %s/%s: %v", tc.goos, tc.goarch, err)
		}
		if filename != tc.wantFile {
			t.Errorf("filename mismatch for %s/%s: got %s, want %s", tc.goos, tc.goarch, filename, tc.wantFile)
		}
		if url == "" {
			t.Errorf("empty url for %s/%s", tc.goos, tc.goarch)
		}
	}
}

func TestDownloadFileWithProgress(t *testing.T) {
	// Create mock HTTP server with test payload
	payload := []byte(fmt.Sprintf("mock-binary-content-%d-bytes-long-padding", 1024))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer ts.Close()

	tempDir, err := os.MkdirTemp("", "uvd-dl-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	destPath := filepath.Join(tempDir, "test-binary")
	var progressEvents []protocol.BootstrapEvent

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = downloadFileWithProgress(ctx, ts.URL, destPath, "yt-dlp", func(ev protocol.BootstrapEvent) {
		progressEvents = append(progressEvents, ev)
	})

	if err != nil {
		t.Fatalf("download failed: %v", err)
	}

	// Verify file was written
	data, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}
	if string(data) != string(payload) {
		t.Errorf("content mismatch")
	}

	// Verify progress events were emitted
	if len(progressEvents) == 0 {
		t.Errorf("expected progress events, got 0")
	}
}

func TestInstallYtdlpPublishesOnlyVerifiedDownload(t *testing.T) {
	payload := []byte("fixture binary")
	for _, tc := range []struct {
		name, checksum string
		previous       bool
	}{
		{"first install", sumHex(payload), false},
		{"bad checksum", sumHex(nil), false},
		{"failed replacement", sumHex(nil), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "yt-dlp")
			checkPrevious := func() {
				t.Helper()
				data, err := os.ReadFile(target)
				if tc.previous {
					if err != nil || string(data) != "previous" {
						t.Errorf("previous install changed: %q, %v", data, err)
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Errorf("destination visible before verification: %q, %v", data, err)
				}
			}
			if tc.previous {
				if err := os.WriteFile(target, []byte("previous"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /asset", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(payload) })
			mux.HandleFunc("GET /sums", func(w http.ResponseWriter, r *http.Request) {
				checkPrevious()
				fmt.Fprintf(w, "%s  asset\n", tc.checksum)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			err := installYtdlp(t.Context(), srv.URL+"/asset", srv.URL+"/sums", target, nil)
			if tc.checksum == sumHex(payload) {
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(target)
				if err != nil || string(data) != string(payload) {
					t.Fatalf("installed %q, %v", data, err)
				}
				fi, err := os.Stat(target)
				if err != nil || (runtime.GOOS != "windows" && fi.Mode()&0o100 == 0) {
					t.Fatal("installed file is not executable")
				}
			} else {
				var verifyErr *VerifyError
				if !errors.As(err, &verifyErr) {
					t.Fatalf("expected verification failure, got %v", err)
				}
				checkPrevious()
			}
			for _, name := range dirEntries(t, dir) {
				if name != "yt-dlp" {
					t.Errorf("staging file left behind: %s", name)
				}
			}
		})
	}
}
