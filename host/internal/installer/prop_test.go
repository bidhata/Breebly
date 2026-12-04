package installer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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
	t.Logf("seed=%d (set PROP_SEED=%d to reproduce)", seed, seed)
	return rand.New(rand.NewSource(seed))
}

func propID(r *rand.Rand) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = 'a' + byte(r.Intn(16))
	}
	return string(b)
}

var propOriginRe = regexp.MustCompile(`^chrome-extension://[a-p]{32}/$`)

func propChromeOrigins(t *testing.T, data []byte) []string {
	t.Helper()
	var m ChromeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest not JSON: %v\n%s", err, data)
	}
	return m.AllowedOrigins
}

// I1 PROVEN-EXHAUSTIVE over 5 spellings x 5 spellings of the same ID (25 ordered pairs) x 3 IDs:
// all spellings normalise to the same single origin "chrome-extension://<id>/" (dedup + normalisation, installer.go:90-105).
func TestPropOriginSpellingsExhaustive(t *testing.T) {
	spell := []func(string) string{
		func(id string) string { return id },
		func(id string) string { return id + "/" },
		func(id string) string { return "  " + id + " " },
		func(id string) string { return "chrome-extension://" + id },
		func(id string) string { return "chrome-extension://" + id + "/" },
	}
	n := 0
	for _, id := range []string{strings.Repeat("a", 32), "abcdefghijklmnopabcdefghijklmnop", "fcikncpehfdjglfmemalmcggpdehlfej"} {
		for _, a := range spell {
			for _, b := range spell {
				data, err := GenerateChromeManifestWithOrigins("/bin/x", []string{a(id), b(id)})
				if err != nil {
					t.Fatal(err)
				}
				got := propChromeOrigins(t, data)
				if len(got) != 1 || got[0] != "chrome-extension://"+id+"/" {
					t.Errorf("%q + %q -> %v", a(id), b(id), got)
				}
				n++
			}
		}
	}
	if n != 75 {
		t.Fatalf("enumerated %d, want 75", n)
	}
}

// I2 TESTED-ONLY (2000 random lists of well-formed IDs in random spellings): output is valid JSON, set-equal to the normalised input set,
// duplicate-free, every entry matches ^chrome-extension://[a-p]{32}/$, first-occurrence order preserved.
func TestPropOriginsRandomWellFormed(t *testing.T) {
	r := propRand(t)
	pool := []string{propID(r), propID(r), propID(r), propID(r), propID(r)}
	for i := 0; i < 2000; i++ {
		var in, want []string
		seen := map[string]bool{}
		for k := r.Intn(8) + 1; k > 0; k-- {
			id := pool[r.Intn(len(pool))]
			sp := []string{id, id + "/", " " + id, "chrome-extension://" + id + "/", "chrome-extension://" + id}[r.Intn(5)]
			in = append(in, sp)
			if o := "chrome-extension://" + id + "/"; !seen[o] {
				seen[o] = true
				want = append(want, o)
			}
		}
		data, err := GenerateChromeManifestWithOrigins("/bin/x", in)
		if err != nil {
			t.Fatal(err)
		}
		got := propChromeOrigins(t, data)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("in=%q\n got %v\nwant %v", in, got, want)
		}
		for _, o := range got {
			if !propOriginRe.MatchString(o) {
				t.Fatalf("bad origin %q", o)
			}
		}
	}
}

// INSTALLER-1 COUNTEREXAMPLES: the "every entry is chrome-extension://<id>/" invariant is not enforced; any string is accepted (installer.go:90-105).
// Origins come unvalidated from CLI --chrome-id, from a previously written manifest (installer.go:178-185) and from browser Preferences scans.
func TestPropOriginsNotValidated(t *testing.T) {
	bad := []string{"*", "https://evil.example", "chrome-extension://", "../x", "a b", "chrome-extension://abc//", "ABC"}
	for _, in := range bad {
		data, err := GenerateChromeManifestWithOrigins("/bin/x", []string{in, "abcdefghijklmnopabcdefghijklmnop"})
		if err != nil {
			continue
		}
		for _, o := range propChromeOrigins(t, data) {
			if !propOriginRe.MatchString(o) {
				t.Errorf("input %q produced non-conforming origin %q", in, o)
			}
		}
	}
}

// INSTALLER-2 COUNTEREXAMPLE: GenerateChromeManifest trims only "/" before re-wrapping, so a full origin gets a double prefix (installer.go:81).
func TestPropGenerateChromeManifestFullOrigin(t *testing.T) {
	id := "abcdefghijklmnopabcdefghijklmnop"
	data, _ := GenerateChromeManifest("/bin/x", "chrome-extension://"+id+"/")
	if got := propChromeOrigins(t, data); len(got) != 1 || got[0] != "chrome-extension://"+id+"/" {
		t.Fatalf("got %v", got)
	}
}

// FuzzPropManifest: for any host path and any IDs, manifests are valid JSON; Path round-trips for valid UTF-8; origins are unique and
// carry the scheme prefix and trailing slash; Firefox lists exactly the requested ID (default when empty).
func FuzzPropManifest(f *testing.F) {
	f.Add("/usr/bin/x", "abc", "ff@x")
	f.Add(`C:\Users\a "b"\x.exe`, "chrome-extension://q/", "")
	f.Add("/p\x00\n\t\u2028", "\"}],\"x\":[\"", "<>&")
	f.Fuzz(func(t *testing.T, host, id1, id2 string) {
		data, err := GenerateChromeManifestWithOrigins(host, []string{id1, id2})
		if err == nil {
			var m ChromeManifest
			if e := json.Unmarshal(data, &m); e != nil {
				t.Fatalf("invalid JSON: %v\n%s", e, data)
			}
			if utf8.ValidString(host) && m.Path != host {
				t.Fatalf("path %q -> %q", host, m.Path)
			}
			seen := map[string]bool{}
			for _, o := range m.AllowedOrigins {
				if (seen[o] && (utf8.ValidString(id1) && utf8.ValidString(id2))) || !strings.HasPrefix(o, "chrome-extension://") || !strings.HasSuffix(o, "/") {
					t.Fatalf("bad origin list %q", m.AllowedOrigins)
				}
				seen[o] = true
			}
			if len(m.AllowedOrigins) == 0 || m.Type != "stdio" || m.Name != HostName {
				t.Fatalf("bad manifest %+v", m)
			}
		}
		fd, err := GenerateFirefoxManifest(host, id2)
		if err != nil {
			t.Fatal(err)
		}
		var fm FirefoxManifest
		if e := json.Unmarshal(fd, &fm); e != nil || len(fm.AllowedExtensions) != 1 {
			t.Fatalf("firefox manifest: %v %s", e, fd)
		}
		if id2 == "" && fm.AllowedExtensions[0] != DefaultFirefoxID {
			t.Fatal("default firefox id not applied")
		}
		if id2 != "" && utf8.ValidString(id2) && fm.AllowedExtensions[0] != id2 {
			t.Fatalf("firefox id %q -> %q", id2, fm.AllowedExtensions[0])
		}
	})
}

// INSTALLER-3b (fixed): IDs that are not genuine Chrome extension IDs (such as invalid UTF-8) used to be encoded as U+FFFD, so two
// different junk IDs appeared as duplicate origins (a counterexample found by FuzzPropManifest, kept in
// testdata/fuzz/FuzzPropManifest/843082ff543d0800). Junk IDs are now dropped, and a manifest with no valid ID is an error.
func TestPropInvalidUTF8OriginsDuplicate(t *testing.T) {
	if data, err := GenerateChromeManifestWithOrigins("/x", []string{"\xfd\xfd", "\x8b\x8b"}); err == nil {
		t.Fatalf("junk IDs produced a manifest: %s", data)
	}
	data, err := GenerateChromeManifestWithOrigins("/x", []string{"\xfd\xfd", strings.Repeat("c", 32), "\x8b\x8b"})
	if err != nil {
		t.Fatal(err)
	}
	if got := propChromeOrigins(t, data); len(got) != 1 || got[0] != "chrome-extension://"+strings.Repeat("c", 32)+"/" {
		t.Fatalf("junk IDs leaked into allowed_origins: %v", got)
	}
}

// INSTALLER-3 (low): non-UTF-8 bytes in the binary path are silently replaced by U+FFFD by encoding/json, so the manifest points to a different file.
func TestPropManifestInvalidUTF8Path(t *testing.T) {
	propKnownBug(t, "INSTALLER-3", "manifest path with invalid UTF-8 is altered by json.Marshal (installer.go:118)")
	host := "/opt/\xff/breebly"
	data, _ := GenerateChromeManifestWithOrigins(host, []string{"abcdefghijklmnopabcdefghijklmnop"})
	var m ChromeManifest
	_ = json.Unmarshal(data, &m)
	if m.Path != host {
		t.Fatalf("path %q -> %q", host, m.Path)
	}
}

type propCall struct {
	name string
	args []string
}

func propRecorder(calls *[]propCall) CommandExecutor {
	return func(name string, args ...string) ([]byte, error) {
		*calls = append(*calls, propCall{name, append([]string(nil), args...)})
		return nil, nil
	}
}

func propFakeBinary(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "breebly-companion")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// I3 TESTED-ONLY: Install (linux target, temp HOME): the pinned ID is always allowed, every requested ID is allowed, previously registered
// origins are preserved, chrome and chromium manifests are byte-identical, and Install is idempotent (second run -> same bytes).
func TestPropInstallLinuxInvariants(t *testing.T) {
	r := propRand(t)
	bin := propFakeBinary(t)
	for round := 0; round < 60; round++ {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
		var req []string
		for k := r.Intn(4); k > 0; k-- {
			req = append(req, propID(r))
		}
		chromeDir := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts")
		var prior string
		if r.Intn(2) == 0 {
			prior = propID(r)
			_ = os.MkdirAll(chromeDir, 0o755)
			old, _ := GenerateChromeManifestWithOrigins("/old/path", []string{prior})
			_ = os.WriteFile(filepath.Join(chromeDir, HostName+".json"), old, 0o644)
		}
		opts := InstallOptions{ChromeID: strings.Join(req, ", "), HostBinary: bin, TargetOS: "linux", Executor: func(string, ...string) ([]byte, error) {
			t.Fatal("linux install must not run commands")
			return nil, nil
		}}
		if err := Install(opts); err != nil {
			t.Fatal(err)
		}
		b1, _ := os.ReadFile(filepath.Join(chromeDir, HostName+".json"))
		b2, _ := os.ReadFile(filepath.Join(home, ".config", "chromium", "NativeMessagingHosts", HostName+".json"))
		if !bytes.Equal(b1, b2) {
			t.Fatal("chrome/chromium manifests differ")
		}
		got := propChromeOrigins(t, b1)
		set := map[string]bool{}
		for _, o := range got {
			if set[o] {
				t.Fatalf("duplicate %s", o)
			}
			set[o] = true
		}
		must := append([]string{DefaultChromeID}, req...)
		if prior != "" {
			must = append(must, prior)
		}
		for _, id := range must {
			if !set["chrome-extension://"+id+"/"] {
				t.Fatalf("origin for %s missing in %v", id, got)
			}
		}
		if err := Install(opts); err != nil {
			t.Fatal(err)
		}
		if b3, _ := os.ReadFile(filepath.Join(chromeDir, HostName+".json")); !bytes.Equal(b1, b3) {
			t.Fatalf("not idempotent:\n%s\n%s", b1, b3)
		}
		var fm FirefoxManifest
		fb, _ := os.ReadFile(filepath.Join(home, ".mozilla", "native-messaging-hosts", HostName+".json"))
		if json.Unmarshal(fb, &fm) != nil || fm.Path != bin {
			t.Fatalf("firefox manifest path: %s", fb)
		}
		// Uninstall removes exactly what Install wrote, twice without error.
		for i := 0; i < 2; i++ {
			if err := Uninstall(UninstallOptions{TargetOS: "linux"}); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []string{filepath.Join(chromeDir, HostName+".json"), filepath.Join(home, ".config", "chromium", "NativeMessagingHosts", HostName+".json"), filepath.Join(home, ".mozilla", "native-messaging-hosts", HostName+".json")} {
			if _, err := os.Stat(p); err == nil {
				t.Fatalf("%s survives Uninstall", p)
			}
		}
	}
}

// I4 Windows registry command construction. PROVEN-BY-ARGUMENT that no ID can reach an argv: the only runner calls are installer.go:288,294,298
// and their arguments are the constants HostName/key templates plus manifest paths derived from LOCALAPPDATA (never from IDs); the runner is
// exec.Command(name, args...) (installer.go:29), no shell. This test is supporting evidence: hostile IDs leave the recorded commands unchanged.
func TestPropInstallWindowsCommandsIndependentOfIDs(t *testing.T) {
	bin := propFakeBinary(t)
	var base []propCall
	for i, ids := range [][2]string{{"", ""}, {"abc", "x@y"}, {`"/f" /v evil`, `"; calc`}, {"chrome-extension://x/,*,\n", "--help"}, {strings.Repeat("A", 5000), "\x00"}} {
		la := t.TempDir()
		t.Setenv("LOCALAPPDATA", la)
		t.Setenv("HOME", t.TempDir())
		var calls []propCall
		err := Install(InstallOptions{ChromeID: ids[0], FirefoxID: ids[1], HostBinary: bin, TargetOS: "windows", Executor: propRecorder(&calls)})
		if err != nil {
			t.Fatal(err)
		}
		norm := make([]propCall, len(calls))
		for k, c := range calls {
			norm[k] = propCall{c.name, strings.Split(strings.ReplaceAll(strings.Join(c.args, "\x01"), la, "<LA>"), "\x01")}
		}
		if i == 0 {
			base = norm
			if len(base) != 3 {
				t.Fatalf("expected 3 reg add calls, got %d", len(base))
			}
			for _, c := range base {
				if c.name != "reg" || len(c.args) != 8 || c.args[0] != "add" || !strings.HasPrefix(c.args[1], `HKCU\Software\`) || c.args[2] != "/ve" || c.args[7] != "/f" {
					t.Fatalf("unexpected command %+v", c)
				}
			}
			continue
		}
		if fmt.Sprint(norm) != fmt.Sprint(base) {
			t.Errorf("ids %q changed registry commands:\n%v\n%v", ids, norm, base)
		}
	}
}

// I5 PROVEN-EXHAUSTIVE over the 8 combinations of {LOCALAPPDATA, APPDATA, USERPROFILE} being set/unset (HOME is always set):
// GetWindowsAppDir == <first set of LOCALAPPDATA | APPDATA | USERPROFILE/AppData/Local | HOME/AppData/Local>/Breebly.
func TestPropWindowsAppDirEnvExhaustive(t *testing.T) {
	home := t.TempDir()
	for mask := 0; mask < 8; mask++ {
		t.Setenv("HOME", home)
		vals := map[string]string{"LOCALAPPDATA": "/L", "APPDATA": "/A", "USERPROFILE": "/U"}
		i := 0
		for _, k := range []string{"LOCALAPPDATA", "APPDATA", "USERPROFILE"} {
			if mask&(1<<i) != 0 {
				t.Setenv(k, vals[k])
			} else {
				t.Setenv(k, "")
			}
			i++
		}
		var want string
		switch {
		case mask&1 != 0:
			want = "/L/Breebly"
		case mask&2 != 0:
			want = "/A/Breebly"
		case mask&4 != 0:
			want = "/U/AppData/Local/Breebly"
		default:
			want = filepath.Join(home, "AppData", "Local", "Breebly")
		}
		got, err := GetWindowsAppDir()
		if err != nil || got != want {
			t.Errorf("mask %03b: got %q (%v), want %q", mask, got, err, want)
		}
	}
}

// INSTALLER-4 (low): when only APPDATA is set the "Local" app dir silently becomes the *Roaming* dir (installer.go:259-261).
func TestPropWindowsAppDirRoamingFallback(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", "/Users/x/AppData/Roaming")
	got, _ := GetWindowsAppDir()
	if !strings.Contains(got, "Roaming") {
		t.Fatalf("got %q", got)
	}
}

// I6 PROVEN-EXHAUSTIVE over goos {windows, darwin, linux, ""} x XDG_DATA_HOME {set, unset} (8 cases): StableInstallDir is as documented.
func TestPropStableInstallDirExhaustive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", "/L")
	for _, goos := range []string{"windows", "darwin", "linux", ""} {
		for _, xdg := range []string{"", "/xdg"} {
			t.Setenv("XDG_DATA_HOME", xdg)
			got, err := StableInstallDir(goos)
			eff := goos
			if eff == "" {
				eff = runtime.GOOS
			}
			var want string
			switch eff {
			case "windows":
				want = "/L/Breebly"
			case "darwin":
				want = filepath.Join(home, "Library", "Application Support", "Breebly")
			default:
				if xdg != "" {
					want = "/xdg/breebly"
				} else {
					want = filepath.Join(home, ".local", "share", "breebly")
				}
			}
			if err != nil || got != want {
				t.Errorf("goos=%q xdg=%q: got %q (%v) want %q", goos, xdg, got, err, want)
			}
		}
	}
}

// I7 TESTED-ONLY (200 random binaries): CopyToStableDir yields byte-identical 0755 file at dir/<base>, leaves no .breebly-setup-* temp,
// replaces an existing destination, and is a no-op returning dest when src already lives in dir.
func TestPropCopyToStableDir(t *testing.T) {
	r := propRand(t)
	for i := 0; i < 200; i++ {
		src := filepath.Join(t.TempDir(), "comp"+strconv.Itoa(i))
		data := make([]byte, r.Intn(5000))
		r.Read(data)
		_ = os.WriteFile(src, data, 0o600)
		dir := filepath.Join(t.TempDir(), "stable")
		if r.Intn(2) == 0 {
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, filepath.Base(src)), []byte("OLD"), 0o644)
		}
		dest, err := CopyToStableDir(src, dir)
		if err != nil || dest != filepath.Join(dir, filepath.Base(src)) {
			t.Fatalf("%v %q", err, dest)
		}
		got, _ := os.ReadFile(dest)
		if !bytes.Equal(got, data) {
			t.Fatal("content differs")
		}
		if fi, _ := os.Stat(dest); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v", fi.Mode().Perm())
		}
		es, _ := os.ReadDir(dir)
		if len(es) != 1 {
			t.Fatalf("leftovers: %v", es)
		}
		d2, err := CopyToStableDir(dest, dir)
		if err != nil || d2 != dest {
			t.Fatalf("self copy: %v %q", err, d2)
		}
		if again, _ := os.ReadFile(dest); !bytes.Equal(again, data) {
			t.Fatal("self copy corrupted file")
		}
	}
	// failure leaves nothing behind
	dir := t.TempDir()
	if _, err := CopyToStableDir(filepath.Join(dir, "missing"), filepath.Join(dir, "d")); err == nil {
		t.Fatal("expected error")
	}
	if es, _ := os.ReadDir(filepath.Join(dir, "d")); len(es) != 0 {
		t.Fatalf("leftovers %v", es)
	}
}

// INSTALLER-5 COUNTEREXAMPLE (case-sensitive filesystems): sameFile() uses strings.EqualFold on whole paths (setup.go:87), so
// src=/x/app/prog and dir=/x/APP are "the same file": nothing is copied, yet dest is returned and then registered.
func TestPropSameFileCaseFold(t *testing.T) {
	root := t.TempDir()
	if _, err := os.Stat(filepath.Join(root, "app")); err == nil {
		t.Skip("unexpected")
	}
	_ = os.Mkdir(filepath.Join(root, "app"), 0o755)
	if _, err := os.Stat(filepath.Join(root, "APP")); err == nil {
		t.Skip("case-insensitive filesystem")
	}
	src := filepath.Join(root, "app", "prog")
	_ = os.WriteFile(src, []byte("bin"), 0o755)
	dest, err := CopyToStableDir(src, filepath.Join(root, "APP"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("returned dest %q does not exist: %v", dest, err)
	}
}

// INSTALLER-6 (fixed by removal): the installer used to scan browser profiles and whitelist any extension ID found near the
// text "Breebly", which let a neighbouring, unrelated extension talk to the native host. Auto-detection is gone (the Chrome ID
// is pinned by the manifest key). Property: whatever sits in the browser's profile, Install allows exactly the pinned ID.
func TestPropInstallNeverAdoptsExtensionsFromBrowserProfiles(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("linux profile layout")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	other, lookalike := strings.Repeat("a", 32), strings.Repeat("b", 32)
	prefs := `{"extensions":{"settings":{"` + other + `":{"path":"/other"},"` + lookalike + `":{"manifest":{"name":"Breebly - Video Downloader"}}}}}`
	for _, browserDir := range []string{"google-chrome", "chromium"} {
		d := filepath.Join(home, ".config", browserDir, "Default")
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "Preferences"), []byte(prefs), 0o600)
		_ = os.WriteFile(filepath.Join(d, "Secure Preferences"), []byte(prefs), 0o600)
	}
	if err := Install(InstallOptions{HostBinary: propFakeBinary(t), TargetOS: "linux"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m ChromeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.AllowedOrigins) != 1 || m.AllowedOrigins[0] != "chrome-extension://"+DefaultChromeID+"/" {
		t.Fatalf("allowed_origins = %v, want only the pinned ID", m.AllowedOrigins)
	}
}

// INSTALLER-7 COUNTEREXAMPLE: --diagnostic never compares the manifest's path or allowed IDs with the expected values:
// validateChromeManifestFile/validateFirefoxManifestFile receive expectedExe/expectedID but never read them (diagnostics.go:214-316).
func TestPropDiagnosticsIgnoreExpectedValues(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("linux layout")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := propFakeBinary(t)
	wrong, _ := GenerateChromeManifestWithOrigins("/some/other/binary", []string{strings.Repeat("z", 32)})
	cd := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts")
	_ = os.MkdirAll(cd, 0o755)
	_ = os.WriteFile(filepath.Join(cd, HostName+".json"), wrong, 0o644)
	ffm, _ := GenerateFirefoxManifest("/some/other/binary", "someone@else")
	fd := filepath.Join(home, ".mozilla", "native-messaging-hosts")
	_ = os.MkdirAll(fd, 0o755)
	_ = os.WriteFile(filepath.Join(fd, HostName+".json"), ffm, 0o644)
	rep := RunDiagnostics(DiagnosticOptions{TargetOS: "linux", HostBinary: bin, ChromeID: strings.Repeat("a", 32), FirefoxID: DefaultFirefoxID})
	if rep.OverallOK {
		t.Fatal("diagnostic passed although path and IDs do not match what was asked for")
	}
}

// The extension-ID half of the diagnostic, isolated: the registered binary EXISTS, only the allowed extension differs.
// (TestPropDiagnosticsIgnoreExpectedValues points at a missing binary, so it would fail on the path alone.)
func TestPropDiagnosticsCheckAllowedExtensionIDs(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("linux layout")
	}
	bin := propFakeBinary(t)
	register := func(t *testing.T, chromeIDs []string, firefoxID string) string {
		home := t.TempDir()
		t.Setenv("HOME", home)
		cm, err := GenerateChromeManifestWithOrigins(bin, chromeIDs)
		if err != nil {
			t.Fatal(err)
		}
		fm, _ := GenerateFirefoxManifest(bin, firefoxID)
		cd := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts")
		fd := filepath.Join(home, ".mozilla", "native-messaging-hosts")
		_ = os.MkdirAll(cd, 0o755)
		_ = os.MkdirAll(fd, 0o755)
		_ = os.WriteFile(filepath.Join(cd, HostName+".json"), cm, 0o644)
		_ = os.WriteFile(filepath.Join(fd, HostName+".json"), fm, 0o644)
		return home
	}
	other := strings.Repeat("c", 32) // a valid but foreign extension ID
	cases := []struct {
		name      string
		chrome    []string
		firefox   string
		askChrome string // "" = the pinned Breebly ID
		askFox    string // "" = the default Firefox ID
		wantOK    bool
	}{
		{"pinned IDs registered, defaults asked", []string{DefaultChromeID}, DefaultFirefoxID, "", "", true},
		{"a custom ID registered and asked for", []string{other}, DefaultFirefoxID, other, "", true},
		{"only a foreign Chrome ID registered", []string{other}, DefaultFirefoxID, "", "", false},
		{"asked-for Chrome ID is not registered", []string{DefaultChromeID}, DefaultFirefoxID, other, "", false},
		{"asked-for ID given as a full origin", []string{DefaultChromeID}, DefaultFirefoxID, "chrome-extension://" + DefaultChromeID + "/", "", true},
		{"all requested Chrome IDs present", []string{other, DefaultChromeID}, DefaultFirefoxID, other + " , ,chrome-extension://" + DefaultChromeID + "/", "", true},
		{"one requested Chrome ID missing", []string{other}, DefaultFirefoxID, other + "," + DefaultChromeID, "", false},
		{"empty list checks pinned ID", []string{other}, DefaultFirefoxID, " , , ", "", false},
		{"foreign Firefox ID registered", []string{DefaultChromeID}, "someone@else", "", "", false},
		{"asked-for Firefox ID is not registered", []string{DefaultChromeID}, DefaultFirefoxID, "", "other@x", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			register(t, c.chrome, c.firefox)
			rep := RunDiagnostics(DiagnosticOptions{TargetOS: "linux", HostBinary: bin, ChromeID: c.askChrome, FirefoxID: c.askFox})
			if rep.OverallOK != c.wantOK {
				for _, ch := range rep.Checks {
					if !ch.Passed {
						t.Logf("failed check: %s: %s", ch.Name, ch.Details)
					}
				}
				t.Fatalf("OverallOK = %v, want %v", rep.OverallOK, c.wantOK)
			}
		})
	}
}

// The path half of the diagnostic, isolated: IDs are all correct, only the registered binary is gone (for example
// the downloaded file the companion was first run from was later moved or deleted).
func TestPropDiagnosticsFailWhenRegisteredBinaryIsMissing(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("linux layout")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	gone := filepath.Join(t.TempDir(), "deleted-companion")
	cm, _ := GenerateChromeManifestWithOrigins(gone, []string{DefaultChromeID})
	fm, _ := GenerateFirefoxManifest(gone, DefaultFirefoxID)
	cd := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts")
	fd := filepath.Join(home, ".mozilla", "native-messaging-hosts")
	_ = os.MkdirAll(cd, 0o755)
	_ = os.MkdirAll(fd, 0o755)
	_ = os.WriteFile(filepath.Join(cd, HostName+".json"), cm, 0o644)
	_ = os.WriteFile(filepath.Join(fd, HostName+".json"), fm, 0o644)

	rep := RunDiagnostics(DiagnosticOptions{TargetOS: "linux", HostBinary: propFakeBinary(t)})
	if rep.OverallOK {
		t.Fatal("diagnostic passed although the registered binary does not exist")
	}
	found := 0
	for _, c := range rep.Checks {
		if !c.Passed && strings.Contains(c.Name, "Points At The Companion") {
			found++
		}
	}
	if found != 2 {
		t.Errorf("expected the missing-binary check to fail for both browsers, failed for %d", found)
	}
}
