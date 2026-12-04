package appdir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirFreshInstall(t *testing.T) {
	cfg := t.TempDir()
	if got, want := Dir(cfg), filepath.Join(cfg, "Breebly"); got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
}

func TestDirMigratesLegacyFolderOnce(t *testing.T) {
	cfg := t.TempDir()
	legacy := filepath.Join(cfg, "universal-video-downloader", "state")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "jobs.json"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := Dir(cfg)
	if got, err := os.ReadFile(filepath.Join(dir, "state", "jobs.json")); err != nil || string(got) != "keep me" {
		t.Fatalf("state not migrated: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "universal-video-downloader")); !os.IsNotExist(err) {
		t.Errorf("legacy folder should be gone after migration (err=%v)", err)
	}
}

func TestDirNeverOverwritesExistingNewFolder(t *testing.T) {
	cfg := t.TempDir()
	newState := filepath.Join(cfg, "Breebly", "state")
	oldState := filepath.Join(cfg, "universal-video-downloader", "state")
	for _, d := range []string{newState, oldState} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(newState, "f"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	Dir(cfg)
	if got, _ := os.ReadFile(filepath.Join(newState, "f")); string(got) != "new" {
		t.Errorf("existing Breebly folder was modified: %q", got)
	}
	if _, err := os.Stat(oldState); err != nil {
		t.Errorf("legacy folder should be left alone when Breebly already exists: %v", err)
	}
}
