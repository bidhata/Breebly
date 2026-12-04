package tests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"breebly/host/internal/installer"
)

// TestWindowsManifestsValidation verifies the exact schema and path formatting
// required by Google Chrome and Mozilla Firefox on Windows.
func TestWindowsManifestsValidation(t *testing.T) {
	windowsExePath := `C:\Users\Tester\AppData\Local\Breebly\breebly-companion.exe`
	chromeExtID := "knldjmfmopnmpgnmhlpmgknhgnjadmhk"
	firefoxExtID := "breebly@local.extension"

	// 1. Chrome Manifest on Windows
	chromeBytes, err := installer.GenerateChromeManifest(windowsExePath, chromeExtID)
	if err != nil {
		t.Fatalf("failed to generate Chrome manifest: %v", err)
	}

	var chromeManifest map[string]any
	if err := json.Unmarshal(chromeBytes, &chromeManifest); err != nil {
		t.Fatalf("Chrome manifest is not valid JSON: %v", err)
	}

	if chromeManifest["name"] != "com.breebly.host" {
		t.Errorf("expected Chrome manifest name 'com.breebly.host', got %v", chromeManifest["name"])
	}
	if chromeManifest["type"] != "stdio" {
		t.Errorf("expected Chrome manifest type 'stdio', got %v", chromeManifest["type"])
	}
	if chromeManifest["path"] != windowsExePath {
		t.Errorf("expected Chrome manifest path %q, got %q", windowsExePath, chromeManifest["path"])
	}

	origins, ok := chromeManifest["allowed_origins"].([]any)
	if !ok || len(origins) != 1 {
		t.Fatalf("expected allowed_origins to be array of 1, got %v", chromeManifest["allowed_origins"])
	}
	expectedOrigin := fmt.Sprintf("chrome-extension://%s/", chromeExtID)
	if origins[0] != expectedOrigin {
		t.Errorf("expected allowed_origin %q, got %q", expectedOrigin, origins[0])
	}

	// 2. Firefox Manifest on Windows
	firefoxBytes, err := installer.GenerateFirefoxManifest(windowsExePath, firefoxExtID)
	if err != nil {
		t.Fatalf("failed to generate Firefox manifest: %v", err)
	}

	var firefoxManifest map[string]any
	if err := json.Unmarshal(firefoxBytes, &firefoxManifest); err != nil {
		t.Fatalf("Firefox manifest is not valid JSON: %v", err)
	}

	if firefoxManifest["name"] != "com.breebly.host" {
		t.Errorf("expected Firefox manifest name 'com.breebly.host', got %v", firefoxManifest["name"])
	}
	if firefoxManifest["type"] != "stdio" {
		t.Errorf("expected Firefox manifest type 'stdio', got %v", firefoxManifest["type"])
	}
	if firefoxManifest["path"] != windowsExePath {
		t.Errorf("expected Firefox manifest path %q, got %q", windowsExePath, firefoxManifest["path"])
	}

	extensions, ok := firefoxManifest["allowed_extensions"].([]any)
	if !ok || len(extensions) != 1 {
		t.Fatalf("expected allowed_extensions to be array of 1, got %v", firefoxManifest["allowed_extensions"])
	}
	if extensions[0] != firefoxExtID {
		t.Errorf("expected allowed_extension %q, got %q", firefoxExtID, extensions[0])
	}
}

// TestWindowsRegistryKeysAndCommands verifies the exact Windows registry commands
// and registry keys for Chrome, Firefox, and Edge.
func TestWindowsRegistryKeysAndCommands(t *testing.T) {
	tempWinDir, err := os.MkdirTemp("", "uvd-win-reg-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempWinDir)

	t.Setenv("LOCALAPPDATA", tempWinDir)

	fakeExe := filepath.Join(tempWinDir, "breebly-companion.exe")
	_ = os.WriteFile(fakeExe, []byte("fake-binary"), 0755)

	var recordedCmds [][]string
	mockExecutor := func(name string, args ...string) ([]byte, error) {
		fullCmd := append([]string{name}, args...)
		recordedCmds = append(recordedCmds, fullCmd)
		return []byte("The operation completed successfully.\r\n"), nil
	}

	chromeID := "knldjmfmopnmpgnmhlpmgknhgnjadmhk"
	firefoxID := "breebly@local.extension"

	opts := installer.InstallOptions{
		ChromeID:   chromeID,
		FirefoxID:  firefoxID,
		HostBinary: fakeExe,
		Executor:   mockExecutor,
		TargetOS:   "windows",
	}

	if err := installer.Install(opts); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	expectedAppDir := filepath.Join(tempWinDir, "Breebly")
	expectedChromeManifest := filepath.Join(expectedAppDir, "com.breebly.host.json")
	expectedFirefoxManifest := filepath.Join(expectedAppDir, "com.breebly.host.firefox.json")

	// Verify Chrome registry key registration command
	foundChromeReg := false
	foundEdgeReg := false
	foundFirefoxReg := false

	for _, cmd := range recordedCmds {
		cmdStr := strings.Join(cmd, " ")
		if strings.Contains(cmdStr, `HKCU\Software\Google\Chrome\NativeMessagingHosts\com.breebly.host`) &&
			strings.Contains(cmdStr, expectedChromeManifest) {
			foundChromeReg = true
		}
		if strings.Contains(cmdStr, `HKCU\Software\Microsoft\Edge\NativeMessagingHosts\com.breebly.host`) &&
			strings.Contains(cmdStr, expectedChromeManifest) {
			foundEdgeReg = true
		}
		if strings.Contains(cmdStr, `HKCU\Software\Mozilla\NativeMessagingHosts\com.breebly.host`) &&
			strings.Contains(cmdStr, expectedFirefoxManifest) {
			foundFirefoxReg = true
		}
	}

	if !foundChromeReg {
		t.Errorf("Chrome registry registration command missing or incorrect. Commands run: %v", recordedCmds)
	}
	if !foundEdgeReg {
		t.Errorf("Edge registry registration command missing or incorrect. Commands run: %v", recordedCmds)
	}
	if !foundFirefoxReg {
		t.Errorf("Firefox registry registration command missing or incorrect. Commands run: %v", recordedCmds)
	}
}
