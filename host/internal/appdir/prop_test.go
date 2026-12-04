package appdir

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func propKnownBug(t *testing.T, id, what string) {
	t.Helper()
	if os.Getenv("PROP_KNOWN_BUGS") != "1" {
		t.Skipf("KNOWN BUG %s: %s (run with PROP_KNOWN_BUGS=1 to see it fail)", id, what)
	}
}

// propSnapshot returns "relpath=content" (or "relpath/" for dirs) for every entry under root, sorted.
func propSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out = append(out, rel+"/")
		} else {
			b, _ := os.ReadFile(p)
			out = append(out, rel+"="+string(b))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func propContents(t *testing.T, root string) map[string]int {
	t.Helper()
	m := map[string]int{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			m[string(b)]++
		}
		return nil
	})
	return m
}

// D1-D4 PROVEN-EXHAUSTIVE over the filesystem-state space new in {absent, dir-with-file, regular file} x legacy in {absent, dir-with-file, regular file}
// (9 states, one run of Dir each, then a second run):
//
//	D1 result == <cfg>/Breebly always;  D2 second call is a no-op on the tree (idempotent);
//	D3 no file content present before the call is missing after it (never destroys data);
//	D4 Dir never creates <cfg>/Breebly out of nothing.
func TestPropDirExhaustiveStates(t *testing.T) {
	kinds := []string{"absent", "dir", "file"}
	n := 0
	for _, newK := range kinds {
		for _, legK := range kinds {
			cfg := t.TempDir()
			mk := func(name, kind, tag string) {
				p := filepath.Join(cfg, name)
				switch kind {
				case "dir":
					_ = os.MkdirAll(p, 0o700)
					_ = os.WriteFile(filepath.Join(p, "data.txt"), []byte(tag), 0o600)
				case "file":
					_ = os.WriteFile(p, []byte(tag), 0o600)
				}
			}
			mk(Name, newK, "NEW")
			mk(legacyName, legK, "LEGACY")
			before := propContents(t, cfg)

			got := Dir(cfg)
			if got != filepath.Join(cfg, Name) {
				t.Errorf("new=%s legacy=%s: Dir=%q", newK, legK, got)
			}
			after1 := propSnapshot(t, cfg)
			for c, k := range before {
				if propContents(t, cfg)[c] < k {
					t.Errorf("new=%s legacy=%s: content %q destroyed", newK, legK, c)
				}
			}
			if got2 := Dir(cfg); got2 != got || strings.Join(propSnapshot(t, cfg), "|") != strings.Join(after1, "|") {
				t.Errorf("new=%s legacy=%s: second call not a no-op", newK, legK)
			}
			if newK == "absent" && legK != "dir" {
				if _, err := os.Stat(filepath.Join(cfg, Name)); err == nil {
					t.Errorf("new=%s legacy=%s: Dir created the directory", newK, legK)
				}
			}
			// Expected migration outcome: only (new absent, legacy dir) moves.
			if newK == "absent" && legK == "dir" {
				if b, err := os.ReadFile(filepath.Join(cfg, Name, "data.txt")); err != nil || string(b) != "LEGACY" {
					t.Errorf("legacy dir not migrated: %v %q", err, b)
				}
				if _, err := os.Stat(filepath.Join(cfg, legacyName)); err == nil {
					t.Errorf("legacy dir still present after move")
				}
			}
			n++
		}
	}
	if n != 9 {
		t.Fatalf("enumerated %d states, want 9", n)
	}
}

// APPDIR-1 COUNTEREXAMPLE: if the new folder already exists (even empty, e.g. created by another component first), the legacy folder is never
// migrated (appdir.go:22-23 returns before the legacy check at :25-27) and its engines/state are silently stranded.
func TestPropLegacyStrandedWhenNewDirExists(t *testing.T) {
	cfg := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cfg, legacyName, "state"), 0o700)
	_ = os.WriteFile(filepath.Join(cfg, legacyName, "state", "jobs.json"), []byte("OLD"), 0o600)
	_ = os.MkdirAll(filepath.Join(cfg, Name), 0o700) // empty new dir
	d := Dir(cfg)
	if _, err := os.Stat(filepath.Join(d, "state", "jobs.json")); err != nil {
		t.Fatalf("legacy state not reachable under %s: %v", d, err)
	}
}

// Each direct child may exist in the old tree, the new tree, both, or neither.
func TestPropMergeKeepsEveryNonconflictingEntry(t *testing.T) {
	for oldMask := range 8 {
		for newMask := range 8 {
			cfg := t.TempDir()
			oldDir, newDir := filepath.Join(cfg, legacyName), filepath.Join(cfg, Name)
			for dir, mask := range map[string]int{oldDir: oldMask, newDir: newMask} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for i, name := range []string{"state", "logs", "engines"} {
					if mask&(1<<i) != 0 {
						if err := os.WriteFile(filepath.Join(dir, name), []byte(dir), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			for range 2 {
				Dir(cfg)
				for i, name := range []string{"state", "logs", "engines"} {
					old, new := oldMask&(1<<i) != 0, newMask&(1<<i) != 0
					check := func(dir, want string) {
						t.Helper()
						data, err := os.ReadFile(filepath.Join(dir, name))
						if want == "" && os.IsNotExist(err) {
							return
						}
						if err != nil || want == "" || string(data) != want {
							t.Fatalf("old=%d new=%d %s/%s: got %q, %v; want %q", oldMask, newMask, dir, name, data, err, want)
						}
					}
					oldWant, newWant := "", ""
					if old && new {
						oldWant = oldDir
					}
					if new {
						newWant = newDir
					} else if old {
						newWant = oldDir
					}
					check(oldDir, oldWant)
					check(newDir, newWant)
				}
			}
		}
	}
}
