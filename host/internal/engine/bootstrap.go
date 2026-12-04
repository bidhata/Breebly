package engine

import (
	"breebly/host/internal/appdir"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"breebly/host/internal/protocol"
)

const ytdlpChecksumsURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/SHA2-256SUMS"

// After a failed ffmpeg install, do not try again (another download of 100+ MB) for every job.
const ffmpegRetryAfter = 10 * time.Minute

// ffmpegInstaller installs ffmpeg when it is missing. It is a variable so that tests can make sure nothing
// is ever downloaded by accident.
var ffmpegInstaller = ensureFFmpeg

// warmVersionCache lets EnsureEngines fill the version cache in the background; tests turn it off so that no
// goroutine outlives a test.
var warmVersionCache = true

var selfUpdateMu sync.Mutex

var (
	ffmpegFailedAt time.Time // guarded by bootstrapMu
	bootstrapMu    sync.Mutex
	httpClient     = &http.Client{Timeout: 5 * time.Minute}
)

type ProgressCallback func(event protocol.BootstrapEvent)

// GetYtdlpDownloadInfo returns the download URL and filename for the current platform.
func GetYtdlpDownloadInfo(goos, goarch string) (downloadURL string, filename string, err error) {
	baseURL := "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"
	// Asset names are the ones the project publishes (and lists in SHA2-256SUMS). Other CPUs have no
	// single-file build, so they are refused instead of being handed a binary that cannot run.
	switch goos {
	case "windows":
		switch goarch {
		case "amd64":
			return baseURL + "yt-dlp.exe", "yt-dlp.exe", nil
		case "386":
			return baseURL + "yt-dlp_x86.exe", "yt-dlp.exe", nil
		case "arm64":
			return baseURL + "yt-dlp_arm64.exe", "yt-dlp.exe", nil
		}
	case "darwin":
		return baseURL + "yt-dlp_macos", "yt-dlp", nil // one universal build
	case "linux":
		switch goarch {
		case "amd64":
			return baseURL + "yt-dlp_linux", "yt-dlp", nil
		case "arm64":
			return baseURL + "yt-dlp_linux_aarch64", "yt-dlp", nil
		}
	default:
		return "", "", fmt.Errorf("unsupported operating system for yt-dlp: %s", goos)
	}
	return "", "", fmt.Errorf("no yt-dlp download for %s/%s: install yt-dlp with your package manager", goos, goarch)
}

// EnsureEngines verifies that yt-dlp and ffmpeg are available. If missing, it downloads
// them to the managed bin directory while streaming progress events.
func EnsureEngines(ctx context.Context, onProgress ProgressCallback) (ytdlpPath string, ffmpegPath string, err error) {
	bootstrapMu.Lock()
	defer bootstrapMu.Unlock()

	binDir, err := GetManagedBinDir()
	if err != nil {
		return "", "", fmt.Errorf("failed to get managed bin directory: %w", err)
	}

	// 1. Check or download yt-dlp
	ytdlpPath, found := FindBinary("yt-dlp")
	if !found {
		if onProgress != nil {
			onProgress(protocol.BootstrapEvent{
				ProtocolVersion: protocol.CurrentProtocolVersion,
				Event:           "bootstrap_progress",
				Component:       "yt-dlp",
				Status:          "downloading",
				Percent:         0.0,
				Message:         "Starting yt-dlp download...",
			})
		}

		downloadURL, filename, err := GetYtdlpDownloadInfo(runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return "", "", err
		}

		targetPath := filepath.Join(binDir, filename)
		if err := installYtdlp(ctx, downloadURL, ytdlpChecksumsURL, targetPath, onProgress); err != nil {
			return "", "", err
		}

		ytdlpPath = targetPath

		if onProgress != nil {
			onProgress(protocol.BootstrapEvent{
				ProtocolVersion: protocol.CurrentProtocolVersion,
				Event:           "bootstrap_progress",
				Component:       "yt-dlp",
				Status:          "ready",
				Percent:         100.0,
				Message:         "yt-dlp ready",
			})
		}
	}

	// 2. Check for ffmpeg, installing a verified copy if it is missing. A failure here does not stop the
	// download (some formats need no merging); a job that does need ffmpeg then fails with a clear message.
	var found2 bool
	ffmpegPath, found2 = FindBinary("ffmpeg")
	if !found2 && time.Since(ffmpegFailedAt) > ffmpegRetryAfter {
		p, ferr := ffmpegInstaller(ctx, binDir, onProgress)
		if ferr != nil {
			ffmpegFailedAt = time.Now()
			if onProgress != nil {
				onProgress(protocol.BootstrapEvent{ProtocolVersion: protocol.CurrentProtocolVersion, Event: "bootstrap_progress",
					Component: "ffmpeg", Status: "failed", Message: ferr.Error()})
			}
		} else {
			ffmpegPath = p
		}
	}

	// 3. Periodic update check (throttled to once per 24 hours)
	go checkYtdlpSelfUpdate(ytdlpPath)

	// 4. Learn the installed versions now, off the critical path, so the next browser start answers its
	// handshake from the cache instead of launching yt-dlp (about 450 ms) to ask.
	if warmVersionCache {
		go DetectEngineStatus(context.Background())
	}

	return ytdlpPath, ffmpegPath, nil
}

// Stage each install separately: another companion can look for yt-dlp while the checksum is pending.
func installYtdlp(ctx context.Context, downloadURL, checksumURL, targetPath string, onProgress ProgressCallback) error {
	work, err := os.MkdirTemp(filepath.Dir(targetPath), ".yt-dlp-setup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	staged := filepath.Join(work, "download")
	if err := downloadFileWithProgress(ctx, downloadURL, staged, "yt-dlp", onProgress); err != nil {
		return fmt.Errorf("failed to download yt-dlp: %w", err)
	}
	if err := verifyDownload(ctx, staged, path.Base(downloadURL), checksumURL, "yt-dlp"); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(staged, 0o755); err != nil {
			return err
		}
	}
	return os.Rename(staged, targetPath)
}

func downloadFileWithProgress(ctx context.Context, url, destPath, component string, onProgress ProgressCallback) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download server returned HTTP %d", resp.StatusCode)
	}

	// Download to a temporary file first for atomic replacement
	out, err := os.CreateTemp(filepath.Dir(destPath), ".downloading-*")
	if err != nil {
		return err
	}
	tempDest := out.Name()
	defer func() {
		_ = out.Close()
		_ = os.Remove(tempDest)
	}()

	totalBytes := resp.ContentLength
	var downloadedBytes int64
	buf := make([]byte, 32*1024)
	lastReport := time.Now()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			downloadedBytes += int64(n)

			if onProgress != nil && (time.Since(lastReport) > 200*time.Millisecond || rErr == io.EOF) {
				percent := 0.0
				if totalBytes > 0 {
					percent = float64(downloadedBytes) / float64(totalBytes) * 100.0
				}
				onProgress(protocol.BootstrapEvent{
					ProtocolVersion: protocol.CurrentProtocolVersion,
					Event:           "bootstrap_progress",
					Component:       component,
					Status:          "downloading",
					Percent:         percent,
					Message:         fmt.Sprintf("Downloading %s (%.1f%%)...", component, percent),
				})
				lastReport = time.Now()
			}
		}

		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}

	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tempDest, destPath)
}

// checkYtdlpSelfUpdate runs yt-dlp -U once per 24 hours in the background
func checkYtdlpSelfUpdate(ytdlpPath string) {
	if ytdlpPath == "" {
		return
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	stampFile := filepath.Join(appdir.Dir(configDir), ".last_update_check")

	// Check the stamp and record the attempt as one step. Recording only after the (slow) update finished,
	// or checking and writing separately, let every start in that window launch another `yt-dlp -U`.
	_ = os.MkdirAll(filepath.Dir(stampFile), 0o755) // without the folder the stamp could never be written
	selfUpdateMu.Lock()
	fi, err := os.Stat(stampFile)
	if err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
		selfUpdateMu.Unlock()
		return // Checked within last 24h
	}
	_ = os.WriteFile(stampFile, []byte(time.Now().Format(time.RFC3339)), 0644)
	selfUpdateMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = exec.CommandContext(ctx, ytdlpPath, "-U").Run()
	if warmVersionCache {
		DetectEngineStatus(context.Background()) // an update changes the binary, so its cached version is stale
	}
}
