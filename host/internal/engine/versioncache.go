package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"breebly/host/internal/appdir"
)

// A handshake can avoid launching both binaries by reading their version records once.
// Path, size and mtime detect normal updates; an identical-size replacement preserving mtime is indistinguishable.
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

type versionCache map[string]cachedVersionEntry

func loadVersionCache(path string) versionCache {
	var entries versionCache
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &entries) == nil && entries != nil {
		return entries
	}
	return make(versionCache)
}

// Keep the slow probes outside the write lock. A miss merges only the new entry
// into the latest on-disk snapshot, including results from other goroutines.
var versionWriteMu sync.Mutex

func (entries versionCache) version(cachePath, binPath string, probe func() string) string {
	fi, err := os.Stat(binPath)
	if err != nil {
		return probe()
	}
	if e := entries[binPath]; e.Version != "" && e.Size == fi.Size() && e.ModNano == fi.ModTime().UnixNano() {
		return e.Version
	}
	version := probe()
	if version != "" {
		saveVersion(cachePath, binPath, cachedVersionEntry{Size: fi.Size(), ModNano: fi.ModTime().UnixNano(), Version: version})
	}
	return version
}

func saveVersion(path, binPath string, entry cachedVersionEntry) {
	versionWriteMu.Lock()
	defer versionWriteMu.Unlock()
	entries := loadVersionCache(path)
	entries[binPath] = entry
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	// Other companion processes can write concurrently. Each publishes a complete
	// file; a superseded entry is harmless and will be probed on the next miss.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".engine-versions-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(entries)
	if closeErr := tmp.Close(); err == nil && closeErr == nil {
		_ = os.Rename(tmp.Name(), path)
	}
}
