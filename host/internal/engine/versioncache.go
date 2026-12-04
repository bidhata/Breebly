package engine

import (
	"encoding/json"
	"os"
	"path/filepath"

	"breebly/host/internal/appdir"
)

// A cold companion start used to run `yt-dlp --version` on every handshake. The yt-dlp zipapp needs
// roughly 450 ms of Python start-up just to print that line, and the companion handles messages one at
// a time, so the whole handshake (default folders, job history) waited behind it. Versions are now
// remembered on disk, keyed by the binary's path, size and modification time. Replacing or updating a
// binary changes its size or time, so a stale version can never be reported.

const versionCacheFile = "engine-versions.json"

type cachedVersionEntry struct {
	Size    int64  `json:"size"`
	ModNano int64  `json:"mod_ns"`
	Version string `json:"version"`
}

func versionCachePath() string {
	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = os.TempDir()
	}
	return filepath.Join(appdir.Dir(configDir), versionCacheFile)
}

func loadVersionCache(path string) map[string]cachedVersionEntry {
	entries := map[string]cachedVersionEntry{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &entries) // a corrupt cache is simply rebuilt
	}
	return entries
}

// cachedVersion returns the version of the binary at binPath, running probe only when the binary is
// new or changed since the version was recorded. Cache failures are never fatal: it just probes.
func cachedVersion(binPath string, probe func() string) string {
	fi, err := os.Stat(binPath)
	if err != nil {
		return probe()
	}
	cache := versionCachePath()
	entries := loadVersionCache(cache)
	if e, ok := entries[binPath]; ok && e.Version != "" && e.Size == fi.Size() && e.ModNano == fi.ModTime().UnixNano() {
		return e.Version
	}
	version := probe()
	if version == "" {
		return ""
	}
	entries[binPath] = cachedVersionEntry{Size: fi.Size(), ModNano: fi.ModTime().UnixNano(), Version: version}
	if data, err := json.Marshal(entries); err == nil {
		if err := os.MkdirAll(filepath.Dir(cache), 0o755); err == nil {
			tmp := cache + ".tmp"
			if os.WriteFile(tmp, data, 0o644) == nil {
				_ = os.Rename(tmp, cache)
			}
		}
	}
	return version
}
