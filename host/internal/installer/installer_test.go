package installer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateChromeManifest(t *testing.T) {
	data, err := GenerateChromeManifest(`C:\Program Files\uvd\breebly-companion.exe`, "knldjmfmopnmpgnmhlpmgknhgnjadmhk")
	if err != nil {
		t.Fatalf("failed to generate Chrome manifest: %v", err)
	}

	var m ChromeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("invalid json: %v", err)
	}

	if m.Name != HostName {
		t.Errorf("expected name %s, got %s", HostName, m.Name)
	}
	if m.Type != "stdio" {
		t.Errorf("expected type stdio, got %s", m.Type)
	}
	if len(m.AllowedOrigins) != 1 || m.AllowedOrigins[0] != "chrome-extension://knldjmfmopnmpgnmhlpmgknhgnjadmhk/" {
		t.Errorf("allowed_origins mismatch: %v", m.AllowedOrigins)
	}
}

func TestGenerateFirefoxManifest(t *testing.T) {
	data, err := GenerateFirefoxManifest(`C:\Program Files\uvd\breebly-companion.exe`, "breebly@local.extension")
	if err != nil {
		t.Fatalf("failed to generate Firefox manifest: %v", err)
	}

	var m FirefoxManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("invalid json: %v", err)
	}

	if m.Name != HostName {
		t.Errorf("expected name %s, got %s", HostName, m.Name)
	}
	if m.Type != "stdio" {
		t.Errorf("expected type stdio, got %s", m.Type)
	}
	if len(m.AllowedExtensions) != 1 || m.AllowedExtensions[0] != "breebly@local.extension" {
		t.Errorf("allowed_extensions mismatch: %v", m.AllowedExtensions)
	}
}

func TestWindowsInstallationAndDiagnostics(t *testing.T) {
	tempHome, err := os.MkdirTemp("", "uvd-win-test-*")
	if err != nil {
		t.Fatalf("failed to create temp home: %v", err)
	}
	defer os.RemoveAll(tempHome)

	t.Setenv("LOCALAPPDATA", tempHome)

	// Create a dummy fake host binary
	fakeExePath := filepath.Join(tempHome, "breebly-companion.exe")
	if err := os.WriteFile(fakeExePath, []byte("MZ-fake-binary"), 0755); err != nil {
		t.Fatalf("failed to create fake binary: %v", err)
	}

	// Mock registry storage
	registryMock := make(map[string]string)
	var executedCommands [][]string

	mockRunner := func(name string, args ...string) ([]byte, error) {
		cmdStr := append([]string{name}, args...)
		executedCommands = append(executedCommands, cmdStr)

		if name == "reg" {
			if len(args) >= 2 && args[0] == "add" {
				key := args[1]
				// Look for /d value
				for i := 2; i < len(args)-1; i++ {
					if args[i] == "/d" {
						registryMock[key] = args[i+1]
						break
					}
				}
				return []byte("The operation completed successfully.\r\n"), nil
			}
			if len(args) >= 2 && args[0] == "query" {
				key := args[1]
				val, exists := registryMock[key]
				if !exists {
					return []byte("ERROR: The system was unable to find the specified registry key or value.\r\n"), fmt.Errorf("exit status 1")
				}
				return []byte(fmt.Sprintf("\r\n%s\r\n    (Default)    REG_SZ    %s\r\n", key, val)), nil
			}
			if len(args) >= 2 && args[0] == "delete" {
				key := args[1]
				delete(registryMock, key)
				return []byte("The operation completed successfully.\r\n"), nil
			}
		}
		return nil, fmt.Errorf("unhandled command: %s %v", name, args)
	}

	// 1. Run Install
	installOpts := InstallOptions{
		ChromeID:   "knldjmfmopnmpgnmhlpmgknhgnjadmhk",
		FirefoxID:  "breebly@local.extension",
		HostBinary: fakeExePath,
		Executor:   mockRunner,
		TargetOS:   "windows",
	}

	if err := Install(installOpts); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	// Verify manifests were written to Windows app dir
	appDir := filepath.Join(tempHome, "Breebly")
	chromeManifestFile := filepath.Join(appDir, HostName+".json")
	firefoxManifestFile := filepath.Join(appDir, HostName+".firefox.json")

	if _, err := os.Stat(chromeManifestFile); err != nil {
		t.Errorf("Chrome manifest not created: %v", err)
	}
	if _, err := os.Stat(firefoxManifestFile); err != nil {
		t.Errorf("Firefox manifest not created: %v", err)
	}

	// Verify registry entries
	chromeKey := `HKCU\Software\Google\Chrome\NativeMessagingHosts\` + HostName
	firefoxKey := `HKCU\Software\Mozilla\NativeMessagingHosts\` + HostName

	if registryMock[chromeKey] != chromeManifestFile {
		t.Errorf("Chrome registry key mismatch: got %q, want %q", registryMock[chromeKey], chromeManifestFile)
	}
	if registryMock[firefoxKey] != firefoxManifestFile {
		t.Errorf("Firefox registry key mismatch: got %q, want %q", registryMock[firefoxKey], firefoxManifestFile)
	}

	// 2. Run Diagnostics on the installed configuration
	diagOpts := DiagnosticOptions{
		TargetOS:   "windows",
		HostBinary: fakeExePath,
		ChromeID:   "knldjmfmopnmpgnmhlpmgknhgnjadmhk",
		FirefoxID:  "breebly@local.extension",
		Executor:   mockRunner,
	}

	report := RunDiagnostics(diagOpts)
	if !report.OverallOK {
		t.Errorf("expected diagnostics OverallOK=true, got false. Checks:")
		for _, c := range report.Checks {
			t.Logf("Check %s: passed=%v details=%s error=%s", c.Name, c.Passed, c.Details, c.Error)
		}
	}

	// 3. Run Uninstall
	uninstallOpts := UninstallOptions{
		Executor: mockRunner,
		TargetOS: "windows",
	}
	if err := Uninstall(uninstallOpts); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}

	if _, exists := registryMock[chromeKey]; exists {
		t.Errorf("Chrome registry key not removed during uninstall")
	}
	if _, exists := registryMock[firefoxKey]; exists {
		t.Errorf("Firefox registry key not removed during uninstall")
	}
}

func TestLinuxInstallation(t *testing.T) {
	tempHome, err := os.MkdirTemp("", "uvd-linux-test-*")
	if err != nil {
		t.Fatalf("failed to create temp home: %v", err)
	}
	defer os.RemoveAll(tempHome)

	t.Setenv("HOME", tempHome)

	fakeExePath := filepath.Join(tempHome, "breebly-companion")
	if err := os.WriteFile(fakeExePath, []byte("ELF-fake-binary"), 0755); err != nil {
		t.Fatalf("failed to create fake binary: %v", err)
	}

	installOpts := InstallOptions{
		ChromeID:   "knldjmfmopnmpgnmhlpmgknhgnjadmhk",
		FirefoxID:  "breebly@local.extension",
		HostBinary: fakeExePath,
		TargetOS:   "linux",
	}

	if err := Install(installOpts); err != nil {
		t.Fatalf("Linux install failed: %v", err)
	}

	chromePath := filepath.Join(tempHome, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json")
	firefoxPath := filepath.Join(tempHome, ".mozilla", "native-messaging-hosts", HostName+".json")

	if _, err := os.Stat(chromePath); err != nil {
		t.Errorf("Linux Chrome manifest missing: %v", err)
	}
	if _, err := os.Stat(firefoxPath); err != nil {
		t.Errorf("Linux Firefox manifest missing: %v", err)
	}

	// Uninstall
	if err := Uninstall(UninstallOptions{TargetOS: "linux"}); err != nil {
		t.Fatalf("Linux uninstall failed: %v", err)
	}

	if _, err := os.Stat(chromePath); !os.IsNotExist(err) {
		t.Errorf("Chrome manifest not deleted on uninstall")
	}
}
