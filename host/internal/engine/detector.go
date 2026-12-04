package engine

import (
	"breebly/host/internal/appdir"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"breebly/host/internal/protocol"
)

// GetManagedBinDir returns the directory where managed yt-dlp and ffmpeg binaries are placed.
func GetManagedBinDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = os.TempDir()
	}
	binDir := filepath.Join(appdir.Dir(configDir), "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", err
	}
	return binDir, nil
}

// FindBinary looks for the binary in managed bin directory first, then in system PATH.
func FindBinary(name string) (string, bool) {
	binDir, _ := GetManagedBinDir()
	return findBinary(binDir, name)
}

func findBinary(binDir, name string) (string, bool) {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}

	// 1. Check managed bin dir
	if binDir != "" {
		managedPath := filepath.Join(binDir, name)
		// A file that cannot run (no execute bit) must not hide a working binary on PATH.
		if fi, err := os.Stat(managedPath); err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
			return managedPath, true
		}
	}

	// 2. Check system PATH
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}

	return "", false
}

// DetectEngineStatus queries yt-dlp and ffmpeg presence and versions.
func DetectEngineStatus(ctx context.Context) protocol.EngineStatus {
	ctxTimeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	status := protocol.EngineStatus{}
	binDir, _ := GetManagedBinDir()
	cachePath := versionCachePath()
	cache := loadVersionCache(cachePath)

	// yt-dlp
	if path, found := findBinary(binDir, "yt-dlp"); found {
		status.Ytdlp.Installed = true
		status.Ytdlp.Path = path
		status.Ytdlp.Version = cache.version(cachePath, path, func() string {
			if out, err := exec.CommandContext(ctxTimeout, path, "--version").Output(); err == nil {
				return strings.TrimSpace(string(out))
			}
			return ""
		})
	}

	// ffmpeg
	if path, found := findBinary(binDir, "ffmpeg"); found {
		status.FFmpeg.Installed = true
		status.FFmpeg.Path = path
		status.FFmpeg.Version = cache.version(cachePath, path, func() string {
			out, err := exec.CommandContext(ctxTimeout, path, "-version").Output()
			if err != nil {
				return ""
			}
			// First line of ffmpeg -version is usually "ffmpeg version X.Y.Z ..."
			first, _, _ := bytes.Cut(out, []byte("\n"))
			if fields := strings.Fields(string(first)); len(fields) >= 3 {
				return fields[2]
			}
			return strings.TrimSpace(string(first))
		})
	}

	return status
}
