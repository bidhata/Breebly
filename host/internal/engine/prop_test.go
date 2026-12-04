package engine

// Property / fuzz tests for the audit (core_go). Every identifier is prefixed with "prop".
// Reproduce a random failure with: PROP_SEED=<seed from the log> go test -run <Name> ./host/internal/engine/
// Tests that expose real bugs are skipped unless PROP_KNOWN_BUGS=1.

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"breebly/host/internal/protocol"
)

func propKnownBug(t *testing.T, id, what string) {
	t.Helper()
	if os.Getenv("PROP_KNOWN_BUGS") != "1" {
		t.Skipf("KNOWN BUG %s: %s (run with PROP_KNOWN_BUGS=1 to see it fail)", id, what)
	}
}

func propRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := time.Now().UnixNano()
	if s := os.Getenv("PROP_SEED"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			seed = v
		}
	}
	t.Logf("PROP_SEED=%d", seed)
	return rand.New(rand.NewSource(seed))
}

// propIsolate points HOME/XDG_CONFIG_HOME at fresh dirs and PATH at pathDirs.
func propIsolate(t *testing.T, pathDirs ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses shell-script fakes")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", strings.Join(pathDirs, string(os.PathListSeparator)))
}

// ---------------------------------------------------------------- version cache

// E-V1: model-based. Whatever sequence of binary replacements (new content => new size and/or new mtime) happens,
// cachedVersion returns the CURRENT version, and never probes twice for an unchanged binary. Random sequences (TESTED-ONLY).
func TestPropVersionCacheNeverStale(t *testing.T) {
	propIsolate(t)
	rng := propRand(t)
	bin := filepath.Join(t.TempDir(), "tool")
	base := time.Now().Add(-48 * time.Hour)
	probes := 0
	probe := func() string { probes++; b, _ := os.ReadFile(bin); return strings.TrimSpace(string(b)) }
	write := func(ver string, tick int) {
		if err := os.WriteFile(bin, []byte(ver+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(tick) * time.Second) // strictly new mtime every time
		if err := os.Chtimes(bin, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	tick := 1
	write("v0", tick)
	cur := "v0"
	for i := 0; i < 1500; i++ {
		switch rng.Intn(3) {
		case 0: // replace with a new version, same or different length
			tick++
			cur = fmt.Sprintf("v%d%s", i, strings.Repeat("x", rng.Intn(3)))
			write(cur, tick)
		case 1: // touch only mtime
			tick++
			write(cur, tick)
		case 2: // no change
		}
		before := probes
		got := cachedVersion(bin, probe)
		if got != cur {
			t.Fatalf("step %d: stale/incorrect version %q, want %q", i, got, cur)
		}
		again := cachedVersion(bin, probe)
		if again != cur || probes > before+1 {
			t.Fatalf("step %d: second call probed again (probes %d -> %d) or differs %q", i, before, probes, again)
		}
	}
}

// KNOWN LIMITATION E-1 (low): the cache key is (path, size, mtime). A replacement with identical size AND identical mtime
// (cp -p, reproducible-build tooling, coarse mtime granularity) is served stale.
func TestPropVersionCacheSameSizeSameMtime(t *testing.T) {
	propKnownBug(t, "E-1", "same size + same mtime replacement returns the old version")
	propIsolate(t)
	bin := filepath.Join(t.TempDir(), "tool")
	mt := time.Now().Add(-time.Hour)
	set := func(v string) {
		_ = os.WriteFile(bin, []byte(v), 0o755)
		_ = os.Chtimes(bin, mt, mt)
	}
	probe := func() string { b, _ := os.ReadFile(bin); return string(b) }
	set("1.0.0")
	if cachedVersion(bin, probe) != "1.0.0" {
		t.Fatal("setup")
	}
	set("2.0.0")
	if got := cachedVersion(bin, probe); got != "2.0.0" {
		t.Fatalf("stale version %q after replacement", got)
	}
}

// E-V2: empty probe results are never cached; a missing binary just probes; corrupt cache files never break or poison the result.
func TestPropVersionCacheFailuresAndCorruption(t *testing.T) {
	propIsolate(t)
	rng := propRand(t)
	bin := filepath.Join(t.TempDir(), "tool")
	_ = os.WriteFile(bin, []byte("x"), 0o755)
	calls := 0
	for i := 0; i < 5; i++ {
		if v := cachedVersion(bin, func() string { calls++; return "" }); v != "" {
			t.Fatalf("empty probe returned %q", v)
		}
	}
	if calls != 5 {
		t.Fatalf("empty results were cached (probe calls %d)", calls)
	}
	missing := filepath.Join(t.TempDir(), "nope")
	if v := cachedVersion(missing, func() string { return "from-probe" }); v != "from-probe" {
		t.Fatalf("missing binary: %q", v)
	}
	for i := 0; i < 300; i++ {
		junk := make([]byte, rng.Intn(200))
		rng.Read(junk)
		if err := os.MkdirAll(filepath.Dir(versionCachePath()), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(versionCachePath(), junk, 0o644)
		if v := cachedVersion(bin, func() string { return "ok" + strconv.Itoa(i) }); v != "ok"+strconv.Itoa(i) {
			t.Fatalf("corrupt cache %q poisoned result: %q", junk, v)
		}
	}
}

func FuzzPropVersionCacheFile(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"/x":{"size":1,"mod_ns":2,"version":"evil"}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if runtime.GOOS == "windows" {
			t.Skip()
		}
		cfg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfg)
		t.Setenv("HOME", cfg)
		bin := filepath.Join(t.TempDir(), "tool")
		_ = os.WriteFile(bin, []byte("x"), 0o755)
		_ = os.MkdirAll(filepath.Dir(versionCachePath()), 0o755)
		_ = os.WriteFile(versionCachePath(), data, 0o644)
		// any cache content other than a matching (path,size,mtime) entry must leave the probe result authoritative
		got := cachedVersion(bin, func() string { return "probe" })
		fi, _ := os.Stat(bin)
		matching := strings.Contains(string(data), strconv.FormatInt(fi.ModTime().UnixNano(), 10)) && strings.Contains(string(data), strconv.Quote(bin))
		if got != "probe" && !matching {
			t.Fatalf("cache %q yielded %q", data, got)
		}
	})
}

// ---------------------------------------------------------------- GetYtdlpDownloadInfo / FindBinary

// E-D1: total & consistent over goos x goarch. Exhaustive: 5 GOOS x 14 GOARCH.
func TestPropDownloadInfoExhaustive(t *testing.T) {
	oses := []string{"windows", "darwin", "linux", "freebsd", "plan9"}
	arches := []string{"386", "amd64", "arm", "arm64", "loong64", "mips", "mips64", "mips64le", "mipsle", "ppc64", "ppc64le", "riscv64", "s390x", "wasm"}
	for _, o := range oses {
		for _, a := range arches {
			u, name, err := GetYtdlpDownloadInfo(o, a)
			// published single-file builds: Windows x86/x64/arm64, Linux x64/arm64, one universal macOS build
			supported := o == "darwin" ||
				(o == "windows" && (a == "386" || a == "amd64" || a == "arm64")) ||
				(o == "linux" && (a == "amd64" || a == "arm64"))
			if supported != (err == nil) {
				t.Fatalf("%s/%s err=%v", o, a, err)
			}
			if err != nil {
				if u != "" || name != "" {
					t.Fatalf("%s/%s: values returned with error", o, a)
				}
				continue
			}
			if !strings.HasPrefix(u, "https://github.com/yt-dlp/yt-dlp/releases/latest/download/") || name == "" || strings.ContainsAny(name, `/\`) {
				t.Fatalf("%s/%s: %q %q", o, a, u, name)
			}
			if (o == "windows") != strings.HasSuffix(name, ".exe") {
				t.Fatalf("%s/%s: exe suffix wrong: %q", o, a, name)
			}
		}
	}
}

// KNOWN BUG E-2 (low): linux asset is chosen only by "arm64 vs everything else", so linux/386, arm, riscv64, ... get the
// x86_64 binary (bootstrap.go GetYtdlpDownloadInfo).
func TestPropDownloadInfoArchMismatch(t *testing.T) {
	for _, a := range []string{"386", "arm", "riscv64", "ppc64le", "s390x", "loong64"} {
		u, _, _ := GetYtdlpDownloadInfo("linux", a)
		if strings.HasSuffix(u, "/yt-dlp_linux") {
			t.Errorf("linux/%s is served the x86_64 asset %s", a, u)
		}
	}
}

func propWriteExec(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// E-D2: FindBinary precedence. Exhaustive over {managed present, absent} x {PATH present, absent}: managed wins, else PATH, else not found.
func TestPropFindBinaryPrecedenceExhaustive(t *testing.T) {
	for _, managed := range []bool{false, true} {
		for _, onPath := range []bool{false, true} {
			pathDir := t.TempDir()
			propIsolate(t, pathDir)
			bd, err := GetManagedBinDir()
			if err != nil {
				t.Fatal(err)
			}
			var wantManaged, wantPath string
			if managed {
				wantManaged = propWriteExec(t, bd, "yt-dlp", 0o755)
			}
			if onPath {
				wantPath = propWriteExec(t, pathDir, "yt-dlp", 0o755)
			}
			got, ok := FindBinary("yt-dlp")
			switch {
			case managed:
				if !ok || got != wantManaged {
					t.Fatalf("managed=%v path=%v got %q ok=%v", managed, onPath, got, ok)
				}
			case onPath:
				if !ok || got != wantPath {
					t.Fatalf("managed=%v path=%v got %q ok=%v", managed, onPath, got, ok)
				}
			default:
				if ok || got != "" {
					t.Fatalf("found %q though nothing exists", got)
				}
			}
		}
	}
}

// KNOWN BUG E-3 (low): FindBinary only checks "not a directory" for the managed copy, so a non-executable file there
// shadows a working binary on PATH (detector.go FindBinary).
func TestPropFindBinaryManagedNotExecutable(t *testing.T) {
	pathDir := t.TempDir()
	propIsolate(t, pathDir)
	bd, _ := GetManagedBinDir()
	propWriteExec(t, bd, "yt-dlp", 0o644)
	want := propWriteExec(t, pathDir, "yt-dlp", 0o755)
	if got, _ := FindBinary("yt-dlp"); got != want {
		t.Fatalf("got %q, want the executable %q", got, want)
	}
}

// ---------------------------------------------------------------- downloadFileWithProgress

// E-B1: on every failure mode the previous destination is untouched and no staging file is left.
func TestPropDownloadFailureLeavesDestIntact(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"http404": func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
		"http500": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) },
		"truncated": func(w http.ResponseWriter, r *http.Request) {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\nabcde"))
			_ = conn.Close()
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(h)
			defer ts.Close()
			dir := t.TempDir()
			dest := filepath.Join(dir, "yt-dlp")
			_ = os.WriteFile(dest, []byte("OLD"), 0o755)
			err := downloadFileWithProgress(context.Background(), ts.URL, dest, "yt-dlp", nil)
			if err == nil {
				t.Fatal("failure reported as success")
			}
			if b, _ := os.ReadFile(dest); string(b) != "OLD" {
				t.Fatalf("destination damaged: %q", b)
			}
			if names := dirEntries(t, dir); len(names) != 1 || names[0] != filepath.Base(dest) {
				t.Fatalf("unexpected files after failed download: %v", names)
			}
		})
	}
}

func TestPropDownloadCancelLeavesDestIntact(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000000")
		w.WriteHeader(200)
		buf := make([]byte, 32*1024)
		for {
			if _, err := w.Write(buf); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(time.Millisecond)
		}
	}))
	defer ts.Close()
	dest := filepath.Join(t.TempDir(), "yt-dlp")
	_ = os.WriteFile(dest, []byte("OLD"), 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := downloadFileWithProgress(ctx, ts.URL, dest, "yt-dlp", nil); err == nil {
		t.Fatal("cancel not reported")
	}
	if b, _ := os.ReadFile(dest); string(b) != "OLD" {
		t.Fatalf("destination damaged: %q", b)
	}
	if names := dirEntries(t, filepath.Dir(dest)); len(names) != 1 || names[0] != filepath.Base(dest) {
		t.Fatalf("unexpected files after cancellation: %v", names)
	}
}

// E-B2: success => bytes identical, non-executable on Unix, progress percents in [0,100] and non-decreasing. Random sizes (TESTED-ONLY).
func TestPropDownloadSuccessAndProgress(t *testing.T) {
	rng := propRand(t)
	for i := 0; i < 25; i++ {
		payload := make([]byte, 1+rng.Intn(600*1024))
		rng.Read(payload)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		dest := filepath.Join(t.TempDir(), "yt-dlp")
		_ = os.WriteFile(dest, []byte("OLD"), 0o755)
		last := -1.0
		err := downloadFileWithProgress(context.Background(), ts.URL, dest, "yt-dlp", func(ev protocol.BootstrapEvent) {
			if ev.Percent < last || ev.Percent < 0 || ev.Percent > 100.0000001 {
				t.Errorf("percent %v after %v", ev.Percent, last)
			}
			last = ev.Percent
		})
		ts.Close()
		if err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(dest)
		fi, _ := os.Stat(dest)
		if string(got) != string(payload) || (runtime.GOOS != "windows" && fi.Mode()&0o111 != 0) {
			t.Fatalf("iteration %d: content equal=%v mode=%v", i, string(got) == string(payload), fi.Mode())
		}
	}
}

// Connection refused is an error, not a panic or a zero-byte file.
func TestPropDownloadConnectionRefused(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	dest := filepath.Join(t.TempDir(), "x")
	if err := downloadFileWithProgress(context.Background(), "http://"+addr, dest, "yt-dlp", nil); err == nil {
		t.Fatal("expected error")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("file created on failure")
	}
}

// ---------------------------------------------------------------- EnsureEngines

func propFakeYtdlp(t *testing.T, dir, counter string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %q\n[ \"$1\" = \"-U\" ] && /bin/sleep 1\necho 2026.01.01\n", counter)
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// KNOWN BUG E-5 (low): the 24h throttle stamp is written only AFTER `yt-dlp -U` finishes (up to 2 min), so every EnsureEngines
// call inside that window spawns another `yt-dlp -U` (bootstrap.go checkYtdlpSelfUpdate).
func TestPropSelfUpdateThrottle(t *testing.T) {
	bin := t.TempDir()
	propIsolate(t, bin)
	counter := filepath.Join(t.TempDir(), "calls")
	propFakeYtdlp(t, bin, counter)
	// Many starts at the same moment (several browser windows, several jobs): the 24h stamp must be claimed
	// atomically, so exactly one of them runs `yt-dlp -U`.
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			checkYtdlpSelfUpdate(filepath.Join(bin, "yt-dlp"))
		}()
	}
	wg.Wait()
	b, _ := os.ReadFile(counter)
	if n := strings.Count(string(b), "-U"); n != 1 {
		t.Fatalf("`yt-dlp -U` was started %d times by 30 simultaneous calls, want exactly 1", n)
	}
}
