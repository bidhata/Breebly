package installer

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The pinned key in extension/manifest_chrome.json must produce DefaultChromeID, otherwise
// setup would register a different extension than the one users load.
func TestDefaultChromeIDMatchesManifestKey(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "extension", "manifest_chrome.json"))
	if err != nil {
		t.Fatalf("cannot read Chrome manifest: %v", err)
	}
	var m struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Key == "" {
		t.Fatalf("manifest_chrome.json has no usable \"key\" field (err=%v)", err)
	}
	der, err := base64.StdEncoding.DecodeString(m.Key)
	if err != nil {
		t.Fatalf("key is not valid base64: %v", err)
	}
	sum := sha256.Sum256(der)
	id := make([]byte, 32)
	for i := 0; i < 16; i++ {
		id[2*i] = 'a' + sum[i]>>4
		id[2*i+1] = 'a' + sum[i]&0x0f
	}
	if string(id) != DefaultChromeID {
		t.Errorf("manifest key yields ID %s, but DefaultChromeID is %s", id, DefaultChromeID)
	}
}

func TestCopyToStableDir(t *testing.T) {
	src := filepath.Join(t.TempDir(), "breebly-companion")
	if err := os.WriteFile(src, []byte("binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "Breebly")

	dest, err := CopyToStableDir(src, dir)
	if err != nil {
		t.Fatalf("copy failed: %v", err)
	}
	if want := filepath.Join(dir, "breebly-companion"); dest != want {
		t.Errorf("dest = %q, want %q", dest, want)
	}
	if got, _ := os.ReadFile(dest); string(got) != "binary-v1" {
		t.Errorf("copied content = %q", got)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(dest); info.Mode().Perm()&0o100 == 0 {
			t.Errorf("copy is not executable: %v", info.Mode())
		}
	}

	// Running setup again from the installed copy must be a no-op, not a self-overwrite.
	again, err := CopyToStableDir(dest, dir)
	if err != nil || again != dest {
		t.Errorf("second copy = %q, %v; want %q, nil", again, err, dest)
	}

	// An update replaces the old binary and leaves no temp files behind.
	if err := os.WriteFile(src, []byte("binary-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CopyToStableDir(src, dir); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "binary-v2" {
		t.Errorf("update did not replace binary: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("expected exactly 1 file in %s, got %d", dir, len(entries))
	}
}

func TestSetupLinuxRegistersStableCopyAndPinnedID(t *testing.T) {
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", data)

	src := filepath.Join(t.TempDir(), "breebly-companion")
	if err := os.WriteFile(src, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := Setup(InstallOptions{HostBinary: src, TargetOS: "linux"})
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	if !strings.HasPrefix(res.InstalledPath, data) {
		t.Errorf("binary installed to %q, want under %q", res.InstalledPath, data)
	}
	if res.ChromeID != DefaultChromeID || res.FirefoxID != DefaultFirefoxID {
		t.Errorf("unexpected default IDs: %+v", res)
	}

	manifestPath := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("Chrome manifest not written: %v", err)
	}
	var m ChromeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Path != res.InstalledPath {
		t.Errorf("manifest path = %q, want the stable copy %q", m.Path, res.InstalledPath)
	}
	found := false
	for _, o := range m.AllowedOrigins {
		if o == "chrome-extension://"+DefaultChromeID+"/" {
			found = true
		}
	}
	if !found {
		t.Errorf("pinned ID missing from allowed_origins: %v", m.AllowedOrigins)
	}
}

func TestSetupFailsCleanlyWhenSourceMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if _, err := Setup(InstallOptions{HostBinary: filepath.Join(t.TempDir(), "nope"), TargetOS: "linux"}); err == nil {
		t.Fatal("expected an error for a missing binary")
	}
}

func TestInstallAcceptsSeveralChromeIDs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	bin := filepath.Join(t.TempDir(), "breebly-companion")
	if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	storeID := strings.Repeat("a", 32)
	otherID := strings.Repeat("b", 32)
	err := Install(InstallOptions{ChromeID: storeID + " , " + otherID, HostBinary: bin, TargetOS: "linux"})
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m ChromeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(m.AllowedOrigins, " ")
	for _, id := range []string{storeID, otherID, DefaultChromeID} {
		if !strings.Contains(got, "chrome-extension://"+id+"/") {
			t.Errorf("origin for %s missing: %v", id, m.AllowedOrigins)
		}
	}
}

// Windows and macOS cannot be executed here, but the whole setup flow is plain file work plus
// `reg` calls, so it can be exercised on any OS with a mocked command runner.
func TestSetupWindowsRegistersStableCopy(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("HOME", t.TempDir())

	src := filepath.Join(t.TempDir(), "breebly-companion.exe")
	if err := os.WriteFile(src, []byte("exe"), 0o755); err != nil {
		t.Fatal(err)
	}

	registry := map[string]string{}
	runner := func(name string, args ...string) ([]byte, error) {
		// reg add <key> /ve /t REG_SZ /d <manifest path> /f
		if name == "reg" && len(args) >= 7 && args[0] == "add" && args[5] == "/d" {
			registry[args[1]] = args[6]
		}
		return []byte("ok"), nil
	}

	res, err := Setup(InstallOptions{HostBinary: src, TargetOS: "windows", Executor: runner})
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	wantDir := filepath.Join(local, "Breebly")
	if filepath.Dir(res.InstalledPath) != wantDir {
		t.Errorf("installed to %q, want inside %q", res.InstalledPath, wantDir)
	}
	for _, key := range []string{
		`HKCU\Software\Google\Chrome\NativeMessagingHosts\` + HostName,
		`HKCU\Software\Mozilla\NativeMessagingHosts\` + HostName,
		`HKCU\Software\Microsoft\Edge\NativeMessagingHosts\` + HostName,
	} {
		path, ok := registry[key]
		if !ok {
			t.Errorf("registry key not written: %s", key)
			continue
		}
		if filepath.Dir(path) != wantDir {
			t.Errorf("%s points at %q, want a manifest in %q", key, path, wantDir)
		}
	}
	raw, err := os.ReadFile(filepath.Join(wantDir, HostName+".json"))
	if err != nil {
		t.Fatalf("Chrome manifest missing: %v", err)
	}
	var m ChromeManifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Path != res.InstalledPath {
		t.Errorf("manifest path = %q (err %v), want %q", m.Path, err, res.InstalledPath)
	}
}

func TestSetupDarwinUsesApplicationSupport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	src := filepath.Join(t.TempDir(), "breebly-companion")
	if err := os.WriteFile(src, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Setup(InstallOptions{HostBinary: src, TargetOS: "darwin"})
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	if want := filepath.Join(home, "Library", "Application Support", "Breebly"); filepath.Dir(res.InstalledPath) != want {
		t.Errorf("installed to %q, want inside %q", res.InstalledPath, want)
	}
	for _, rel := range []string{
		"Library/Application Support/Google/Chrome/NativeMessagingHosts/" + HostName + ".json",
		"Library/Application Support/Mozilla/NativeMessagingHosts/" + HostName + ".json",
	} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected manifest %s: %v", rel, err)
		}
	}
}

// Lexically identical paths are only a successful no-op for an existing binary.
func TestPropCopyToSameDirectoryRequiresSource(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"companion", "Companion.exe", "with space"} {
		src := filepath.Join(dir, name)
		if dest, err := CopyToStableDir(src, dir); err == nil || dest != "" {
			t.Fatalf("missing %q returned %q, %v", name, dest, err)
		}
	}
	if dest, err := CopyToStableDir(dir, filepath.Dir(dir)); err == nil || dest != "" {
		t.Fatalf("directory returned %q, %v", dest, err)
	}
}
