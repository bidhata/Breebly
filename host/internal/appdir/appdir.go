// Package appdir resolves Breebly's per-user data folder.
package appdir

import (
	"os"
	"path/filepath"
)

const (
	// Name is the folder Breebly keeps its state, logs and downloaded engines in.
	Name = "Breebly"

	// legacyName is the folder used before the product was renamed.
	legacyName = "universal-video-downloader"
)

// Dir returns <configDir>/Breebly. Data left in the pre-rename folder is moved into it, entry by entry:
// anything that already exists in the new folder wins and is never overwritten, and whatever could not be
// moved stays where it was. The move is best effort: if it fails, Breebly simply starts fresh.
func Dir(configDir string) string {
	dir := filepath.Join(configDir, Name)
	legacy := filepath.Join(configDir, legacyName)
	if info, err := os.Stat(legacy); err != nil || !info.IsDir() {
		return dir
	}
	if _, err := os.Stat(dir); err != nil {
		// Nothing there yet: move the whole folder in one step.
		if os.Rename(legacy, dir) == nil {
			return dir
		}
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return dir
	}
	if os.MkdirAll(dir, 0o755) != nil {
		return dir
	}
	for _, e := range entries {
		dst := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			continue // the new folder already has this; keep it
		}
		_ = os.Rename(filepath.Join(legacy, e.Name()), dst)
	}
	_ = os.Remove(legacy) // succeeds only when everything moved out
	return dir
}
