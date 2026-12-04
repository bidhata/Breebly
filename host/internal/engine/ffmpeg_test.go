package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
)

func sumHex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func makeZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names) // deterministic order, so a decoy that sorts first really comes first
	for _, name := range names {
		body := entries[name]
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// serve returns a source whose archive and checksum come from a local server.
func serve(t *testing.T, archive []byte, checksum string, checksumStatus int, kind string) ffmpegSource {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/pkg."+kind, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) })
	mux.HandleFunc("/sums", func(w http.ResponseWriter, r *http.Request) {
		if checksumStatus != 0 && checksumStatus != 200 {
			http.Error(w, "nope", checksumStatus)
			return
		}
		_, _ = w.Write([]byte(checksum))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ffmpegSource{URL: srv.URL + "/pkg." + kind, ChecksumURL: srv.URL + "/sums", Kind: kind}
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// The platform table is total: every supported OS/arch has an https source, unsupported systems say what to do instead.
func TestGetFFmpegSourceTable(t *testing.T) {
	for _, c := range []struct{ goos, goarch, kind, host string }{
		{"windows", "amd64", "zip", "gyan.dev"}, {"windows", "arm64", "zip", "github.com/BtbN"},
		{"linux", "amd64", "tar.xz", "github.com/BtbN"}, {"linux", "arm64", "tar.xz", "github.com/BtbN"},
	} {
		src, err := GetFFmpegSource(c.goos, c.goarch)
		if err != nil || src.Kind != c.kind || !strings.HasPrefix(src.URL, "https://") || !strings.Contains(src.URL, c.host) || !strings.HasPrefix(src.ChecksumURL, "https://") {
			t.Errorf("%s/%s -> %+v, %v", c.goos, c.goarch, src, err)
		}
	}
	for _, c := range [][2]string{{"darwin", "386"}, {"freebsd", "amd64"}, {"linux", "386"}, {"windows", "386"}} {
		_, err := GetFFmpegSource(c[0], c[1])
		var na *NoAutoInstallError
		if !errors.As(err, &na) || na.Hint == "" || ErrorCode(err) != protocol.ErrCodeEngineMissing {
			t.Errorf("%v: want NoAutoInstallError with a hint and ENGINE_MISSING, got %v (%s)", c, err, ErrorCode(err))
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		src, err := GetFFmpegSource("darwin", arch)
		if err != nil || src.Kind != "macos-"+arch || !strings.HasPrefix(src.URL, "https://github.com/eugeneware/ffmpeg-static/releases/download/b") {
			t.Fatalf("macOS/%s: %+v, %v", arch, src, err)
		}
	}

}

func TestParseChecksum(t *testing.T) {
	h := strings.Repeat("ab", 32)
	cases := []struct {
		name, text, asset, want string
		ok                      bool
	}{
		{"bare hash", h + "\n", "x.zip", h, true},
		{"bare hash upper", strings.ToUpper(h), "x.zip", h, true},
		{"named line", "00" + h[2:] + "  other.zip\n" + h + "  x.zip\n", "x.zip", h, true},
		{"binary-mode star", h + " *x.zip\n", "x.zip", h, true},
		{"asset not listed", h + "  other.zip\n", "x.zip", "", false},
		{"empty", "", "x.zip", "", false},
		{"short hash", "abc  x.zip", "x.zip", "", false},
		{"two bare hashes are ambiguous", h + "\n" + h + "\n", "x.zip", "", false},
	}
	for _, c := range cases {
		got, err := parseChecksum(c.text, c.asset)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%s: got %q, %v; want %q ok=%v", c.name, got, err, c.want, c.ok)
		}
	}
}

func TestInstallFFmpegFromVerifiedZipIsSafe(t *testing.T) {
	archive := makeZip(t, map[string]string{
		"build/bin/ffmpeg.exe": "FFMPEG", "build/bin/ffprobe.exe": "FFPROBE", "build/bin/ffplay.exe": "PLAY",
		"../../evil.exe": "EVIL", "/abs/evil.exe": "EVIL", "aaa/ffmpeg.exe": "NOT-IN-BIN", "build/doc/readme.txt": "docs",
	})
	root := t.TempDir()
	bin := filepath.Join(root, "managed", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	before := dirEntries(t, root)
	var events []string
	got, err := installFFmpegFrom(context.Background(), bin, serve(t, archive, sumHex(archive)+"\n", 200, "zip"), "windows",
		func(e protocol.BootstrapEvent) { events = append(events, e.Component+":"+e.Status) })
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(bin, "ffmpeg.exe") {
		t.Errorf("returned path %q", got)
	}
	if names := dirEntries(t, bin); strings.Join(names, ",") != "ffmpeg.exe,ffprobe.exe" {
		t.Errorf("bin dir should hold exactly ffmpeg.exe and ffprobe.exe (nothing from hostile entries, no temp files), got %v", names)
	}
	if b, _ := os.ReadFile(got); string(b) != "FFMPEG" {
		t.Errorf("wrong content installed: %q", b)
	}
	if after := dirEntries(t, root); strings.Join(before, ",") != strings.Join(after, ",") {
		t.Errorf("files appeared outside the bin dir: before %v after %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, "evil.exe")); err == nil {
		t.Error("path traversal entry was written")
	}
	for _, want := range []string{"ffmpeg:downloading", "ffmpeg:verifying", "ffmpeg:installing", "ffmpeg:ready"} {
		if !strings.Contains(strings.Join(events, " "), want) {
			t.Errorf("missing progress event %s in %v", want, events)
		}
	}
}

// Nothing unverified is ever installed, and a failure leaves the folder exactly as it was.
func TestInstallFFmpegRefusesUnverifiedOrBrokenDownloads(t *testing.T) {
	good := makeZip(t, map[string]string{"b/bin/ffmpeg.exe": "F", "b/bin/ffprobe.exe": "P"})
	missingProbe := makeZip(t, map[string]string{"b/bin/ffmpeg.exe": "F"})
	other := strings.Repeat("0", 64)
	cases := []struct {
		name     string
		archive  []byte
		checksum string
		status   int
		verify   bool // expect a VerifyError (ENGINE_VERIFY_FAILED)
	}{
		{"checksum mismatch", good, other, 200, true},
		{"checksum server error", good, "", 500, true},
		{"checksum file lists other files only", good, sumHex(good) + "  something-else.zip\n", 200, true},
		{"checksum file is garbage", good, "<html>not a checksum</html>", 200, true},
		{"valid checksum but archive lacks ffprobe", missingProbe, sumHex(missingProbe), 200, false},
		{"valid checksum but not a zip", []byte("this is not a zip"), sumHex([]byte("this is not a zip")), 200, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin := t.TempDir()
			_, err := installFFmpegFrom(context.Background(), bin, serve(t, c.archive, c.checksum, c.status, "zip"), "windows", nil)
			if err == nil {
				t.Fatal("install succeeded")
			}
			var ve *VerifyError
			if errors.As(err, &ve) != c.verify {
				t.Errorf("VerifyError = %v, want %v (err: %v)", errors.As(err, &ve), c.verify, err)
			}
			if c.verify && ErrorCode(err) != protocol.ErrCodeEngineVerifyFail {
				t.Errorf("code = %s", ErrorCode(err))
			}
			if names := dirEntries(t, bin); len(names) != 0 {
				t.Errorf("a failed install left files behind: %v", names)
			}
		})
	}
}

func TestWriteBoundedRefusesOversizedFiles(t *testing.T) {
	old := maxBinarySize
	maxBinarySize = 1000
	defer func() { maxBinarySize = old }()
	dest := filepath.Join(t.TempDir(), "x")
	if err := writeBounded(dest, strings.NewReader(strings.Repeat("a", 1000))); err != nil {
		t.Fatalf("exactly at the limit must be accepted: %v", err)
	}
	if err := writeBounded(dest, strings.NewReader(strings.Repeat("a", 1001))); err == nil {
		t.Fatal("a file over the limit was accepted")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Error("the oversized file was left on disk")
	}
}

// The Linux path uses the system tar and xz. Built with real tools so the extraction command is exercised for real.
func TestInstallFFmpegFromTarXz(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses GNU tar")
	}
	for _, tool := range []string{"tar", "xz"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	src := t.TempDir()
	for name, body := range map[string]string{"pkg-gpl/bin/ffmpeg": "FFMPEG", "pkg-gpl/bin/ffprobe": "FFPROBE", "pkg-gpl/bin/ffplay": "PLAY", "pkg-gpl/LICENSE": "x"} {
		p := filepath.Join(src, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(body), 0o644)
	}
	tarball := filepath.Join(t.TempDir(), "pkg.tar.xz")
	if out, err := exec.Command("tar", "-cJf", tarball, "-C", src, "pkg-gpl").CombinedOutput(); err != nil {
		t.Skipf("cannot build the test archive: %v %s", err, out)
	}
	data, _ := os.ReadFile(tarball)
	bin := t.TempDir()
	got, err := installFFmpegFrom(context.Background(), bin, serve(t, data, sumHex(data)+"  pkg.tar.xz\n", 200, "tar.xz"), "linux", nil)
	if err != nil {
		t.Fatal(err)
	}
	if names := dirEntries(t, bin); strings.Join(names, ",") != "ffmpeg,ffprobe" {
		t.Errorf("bin dir = %v", names)
	}
	if fi, _ := os.Stat(got); fi == nil || fi.Mode()&0o100 == 0 {
		t.Errorf("installed ffmpeg is not executable: %v", fi)
	}
	if b, _ := os.ReadFile(got); string(b) != "FFMPEG" {
		t.Errorf("content %q", b)
	}
}

func TestMacSetupRejectsUnverifiedTool(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		src, err := GetFFmpegSource("darwin", arch)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("not a verified binary")) }))
		t.Cleanup(srv.Close)
		src.URL = srv.URL + "/"
		dir := t.TempDir()
		_, err = installFFmpegFrom(t.Context(), dir, src, "darwin", nil)
		if ErrorCode(err) != protocol.ErrCodeEngineVerifyFail || len(dirEntries(t, dir)) != 0 {
			t.Fatalf("unverified tools installed for %s: %v", arch, err)
		}
	}
}
