package auth

import (
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// propKnownBug skips a test that documents a REAL production bug unless PROP_KNOWN_BUGS=1.
func propKnownBug(t *testing.T, id, what string) {
	t.Helper()
	if os.Getenv("PROP_KNOWN_BUGS") != "1" {
		t.Skipf("KNOWN BUG %s: %s (run with PROP_KNOWN_BUGS=1 to see it fail)", id, what)
	}
}

// propRand returns a logged-seed RNG. Set PROP_SEED to replay a failure.
func propRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := time.Now().UnixNano()
	if s := os.Getenv("PROP_SEED"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			seed = v
		}
	}
	t.Logf("seed=%d (set PROP_SEED=%d to reproduce)", seed, seed)
	return rand.New(rand.NewSource(seed))
}

func propTok(r *rand.Rand, lo, hi byte, minN, maxN int) string {
	n := minN + r.Intn(maxN-minN+1)
	b := make([]byte, n)
	for i := range b {
		b[i] = lo + byte(r.Intn(int(hi-lo)+1))
	}
	return string(b)
}

// A2: temp cookie file is 0600, exact content, inside baseDir, and gone (idempotently) after cleanup. TESTED-ONLY (random, 300 cases).
func TestPropTempCookieLifecycle(t *testing.T) {
	r := propRand(t)
	base := t.TempDir()
	m := &TempCookieManager{baseDir: base}
	for i := 0; i < 300; i++ {
		content := propTok(r, 0x21, 0x7e, 1, 200) + "\n"
		path, cleanup, err := m.WriteTempCookieFile("job"+strconv.Itoa(i), content)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(path) != base {
			t.Fatalf("file outside baseDir: %s", path)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v != 0600", fi.Mode().Perm())
		}
		if b, _ := os.ReadFile(path); string(b) != content {
			t.Fatal("content differs")
		}
		cleanup()
		cleanup() // idempotent
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("file survives cleanup: %v", err)
		}
	}
	if es, _ := os.ReadDir(base); len(es) != 0 {
		t.Fatalf("leftovers: %v", es)
	}
}

// A2b: blank content => no file, harmless cleanup. Unwritable dir => error, non-nil cleanup, no file.
func TestPropTempCookieBlankAndErrorPaths(t *testing.T) {
	base := t.TempDir()
	m := &TempCookieManager{baseDir: base}
	for _, blank := range []string{"", " ", "\n\t \r\n"} {
		p, c, err := m.WriteTempCookieFile("j", blank)
		if p != "" || err != nil || c == nil {
			t.Fatalf("blank %q: %q %v", blank, p, err)
		}
		c()
	}
	m2 := &TempCookieManager{baseDir: filepath.Join(base, "does-not-exist")}
	p, c, err := m2.WriteTempCookieFile("j", "x")
	if err == nil || p != "" || c == nil {
		t.Fatalf("want error + non-nil cleanup, got %q %v", p, err)
	}
	c()
	if es, _ := os.ReadDir(base); len(es) != 0 {
		t.Fatalf("leftovers: %v", es)
	}
}

// FuzzPropTempCookieJobID: for ANY job id the manager either fails leaving nothing, or creates one 0600 file strictly inside baseDir that cleanup removes.
func FuzzPropTempCookieJobID(f *testing.F) {
	for _, s := range []string{"", "j1", "../x", "a/b", "*", "a\x00b", strings.Repeat("x", 300), "..\\..\\x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, jobID string) {
		root := t.TempDir()
		base := filepath.Join(root, "base")
		if err := os.Mkdir(base, 0o700); err != nil {
			t.Fatal(err)
		}
		m := &TempCookieManager{baseDir: base}
		path, cleanup, err := m.WriteTempCookieFile(jobID, "secret\n")
		if err != nil {
			if es, _ := os.ReadDir(base); len(es) != 0 {
				t.Fatalf("error but leftovers %v", es)
			}
		} else {
			if filepath.Dir(path) != base {
				t.Fatalf("escaped baseDir: %q", path)
			}
			if fi, e := os.Stat(path); e != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
				t.Fatalf("stat %v mode %v", e, fi)
			}
			cleanup()
		}
		if es, _ := os.ReadDir(base); len(es) != 0 {
			t.Fatalf("leftovers after cleanup: %v", es)
		}
		if es, _ := os.ReadDir(root); len(es) != 1 {
			t.Fatalf("root polluted: %v", es)
		}
	})
}

// A3 PROVEN-EXHAUSTIVE decision table of CleanStaleTempFiles: 3 ages x 2 sizes x 4 name shapes = 24 cases.
// A file is removed iff (name has prefix AND suffix) AND (older than StaleThreshold OR empty).
func TestPropCleanStaleDecisionTable(t *testing.T) {
	// A still-empty file younger than emptyFileGrace is a live job's file (another host process may have just
	// created it); an empty file older than the grace, or any file older than StaleThreshold, is stale.
	ages := map[string]time.Duration{"fresh": 0, "justUnder": -(StaleThreshold - time.Minute), "old": -(StaleThreshold + time.Minute)}
	if emptyFileGrace >= StaleThreshold-time.Minute {
		t.Fatal("test assumes the empty-file grace is much shorter than the stale threshold")
	}
	sizes := map[string]string{"empty": "", "full": "x"}
	names := map[string]string{
		"match":      CookieFilePrefix + "j-1" + CookieFileSuffix,
		"prefixOnly": CookieFilePrefix + "j-1.bak",
		"suffixOnly": "other-j-1" + CookieFileSuffix,
		"neither":    "unrelated.dat",
	}
	n := 0
	for an, ad := range ages {
		for sn, sc := range sizes {
			for nn, name := range names {
				dir := t.TempDir()
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, []byte(sc), 0o600); err != nil {
					t.Fatal(err)
				}
				mt := time.Now().Add(ad)
				_ = os.Chtimes(p, mt, mt)
				got := (&TempCookieManager{baseDir: dir}).CleanStaleTempFiles()
				_, statErr := os.Stat(p)
				removed := os.IsNotExist(statErr)
				want := nn == "match" && (an == "old" || (sn == "empty" && an != "fresh"))
				if removed != want || (got == 1) != want {
					t.Errorf("age=%s size=%s name=%s: removed=%v count=%d want=%v", an, sn, nn, removed, got, want)
				}
				n++
			}
		}
	}
	if n != 24 {
		t.Fatalf("enumerated %d, want 24", n)
	}
	// Directories with a matching name are never removed (storage.go:83).
	dir := t.TempDir()
	d := filepath.Join(dir, CookieFilePrefix+"d"+CookieFileSuffix)
	_ = os.Mkdir(d, 0o700)
	if (&TempCookieManager{baseDir: dir}).CleanStaleTempFiles() != 0 {
		t.Fatal("removed a directory")
	}
}

// AUTH-4 (low, race): a just-created, still-empty temp cookie file is deleted by CleanStaleTempFiles (storage.go:95 "|| fi.Size()==0").
// Another host process starting (main.go:179) in the window between CreateTemp (storage.go:41) and WriteString (storage.go:51) removes a live job's file.
func TestPropCleanStaleKillsLiveEmptyFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, CookieFilePrefix+"live-1"+CookieFileSuffix)
	_ = os.WriteFile(p, nil, 0o600) // state between CreateTemp and WriteString
	(&TempCookieManager{baseDir: dir}).CleanStaleTempFiles()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("live file deleted: %v", err)
	}
}

// A job id is only a label, so no id may stop a job's sign-in from being written: path separators, dots,
// NUL, control characters, very long and non-ASCII ids all produce a 0600 file inside the base directory.
func TestPropTempCookieFileAcceptsAnyJobID(t *testing.T) {
	ids := []string{"a/b", `a\b`, "../x", "..", ".", "", "x\x00y", "tab\tnl\n", strings.Repeat("a", 300), "日本語", "con", "a b c", "0123456789-abcdef_ghijkl"}
	for _, id := range ids {
		base := t.TempDir()
		m := &TempCookieManager{baseDir: base}
		path, cleanup, err := m.WriteTempCookieFile(id, "# Netscape HTTP Cookie File\n.h\tTRUE\t/\tFALSE\t0\tn\tv\n")
		if err != nil {
			t.Errorf("job id %q: %v", id, err)
			continue
		}
		if filepath.Dir(path) != base {
			t.Errorf("job id %q: file escaped the base directory: %s", id, path)
		}
		if fi, _ := os.Stat(path); fi == nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
			t.Errorf("job id %q: bad file or permissions: %v", id, fi)
		}
		cleanup()
		if _, err := os.Stat(path); err == nil {
			t.Errorf("job id %q: file not removed by cleanup", id)
		}
	}
}
