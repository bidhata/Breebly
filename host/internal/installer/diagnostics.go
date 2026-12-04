package installer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CheckItem represents a single check outcome in a diagnostic run.
type CheckItem struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Details string `json:"details"`
	Error   string `json:"error,omitempty"`
}

// DiagnosticReport is the full structured health report.
type DiagnosticReport struct {
	OS          string      `json:"os"`
	Arch        string      `json:"arch"`
	OverallOK   bool        `json:"overall_ok"`
	HostBinary  string      `json:"host_binary"`
	Checks      []CheckItem `json:"checks"`
}

// DiagnosticOptions allows testing diagnostics across mock environments.
type DiagnosticOptions struct {
	TargetOS    string
	HostBinary  string
	ChromeID    string
	FirefoxID   string
	Executor    CommandExecutor
}

// RunDiagnostics inspects manifests, registration, and binary health.
func RunDiagnostics(opts DiagnosticOptions) DiagnosticReport {
	osType := opts.TargetOS
	if osType == "" {
		osType = runtime.GOOS
	}
	runner := opts.Executor
	if runner == nil {
		runner = DefaultExecutor
	}

	report := DiagnosticReport{
		OS:        osType,
		Arch:      runtime.GOARCH,
		OverallOK: true,
		Checks:    make([]CheckItem, 0),
	}

	// 1. Check Host Executable
	exePath, err := GetExecutablePath(opts.HostBinary)
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Host Executable Path",
			Passed:  false,
			Details: "Failed to determine host binary path",
			Error:   err.Error(),
		})
		report.OverallOK = false
	} else {
		report.HostBinary = exePath
		fi, err := os.Stat(exePath)
		if err != nil {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Host Executable Exists",
				Passed:  false,
				Details: fmt.Sprintf("File not found at %s", exePath),
				Error:   err.Error(),
			})
			report.OverallOK = false
		} else {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Host Executable Exists",
				Passed:  true,
				Details: fmt.Sprintf("Found executable (%d bytes) at %s", fi.Size(), exePath),
			})
		}
	}

	// 2. Check Manifests and Registration according to OS
	switch osType {
	case "windows":
		checkWindowsDiagnostics(&report, exePath, opts.ChromeID, opts.FirefoxID, runner)
	case "linux":
		checkLinuxDiagnostics(&report, exePath, opts.ChromeID, opts.FirefoxID)
	case "darwin":
		checkDarwinDiagnostics(&report, exePath, opts.ChromeID, opts.FirefoxID)
	}

	return report
}

func checkWindowsDiagnostics(report *DiagnosticReport, exePath, expectedChromeID, expectedFirefoxID string, runner CommandExecutor) {
	appDir, err := GetWindowsAppDir()
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Windows AppDir",
			Passed:  false,
			Details: "Failed to resolve Windows AppData directory",
			Error:   err.Error(),
		})
		report.OverallOK = false
		return
	}

	chromeManifestPath := filepath.Join(appDir, HostName+".json")
	firefoxManifestPath := filepath.Join(appDir, HostName+".firefox.json")

	// Validate Chrome Manifest File
	validateChromeManifestFile(report, chromeManifestPath, exePath, expectedChromeID)

	// Validate Firefox Manifest File
	validateFirefoxManifestFile(report, firefoxManifestPath, exePath, expectedFirefoxID)

	// Check Chrome Registry Key: HKCU\Software\Google\Chrome\NativeMessagingHosts\com.breebly.host
	chromeRegKey := fmt.Sprintf(`HKCU\Software\Google\Chrome\NativeMessagingHosts\%s`, HostName)
	out, err := runner("reg", "query", chromeRegKey, "/ve")
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Windows Chrome Registry Key",
			Passed:  false,
			Details: fmt.Sprintf("Registry key %s missing or inaccessible", chromeRegKey),
			Error:   fmt.Sprintf("%s: %v", string(out), err),
		})
		report.OverallOK = false
	} else {
		regOutput := string(out)
		if strings.Contains(strings.ToLower(regOutput), strings.ToLower(chromeManifestPath)) {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Windows Chrome Registry Key",
				Passed:  true,
				Details: fmt.Sprintf("%s correctly points to %s", chromeRegKey, chromeManifestPath),
			})
		} else {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Windows Chrome Registry Key Value",
				Passed:  false,
				Details: fmt.Sprintf("Key points to unexpected target: %s", regOutput),
			})
			report.OverallOK = false
		}
	}

	// Check Firefox Registry Key: HKCU\Software\Mozilla\NativeMessagingHosts\com.breebly.host
	firefoxRegKey := fmt.Sprintf(`HKCU\Software\Mozilla\NativeMessagingHosts\%s`, HostName)
	out, err = runner("reg", "query", firefoxRegKey, "/ve")
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Windows Firefox Registry Key",
			Passed:  false,
			Details: fmt.Sprintf("Registry key %s missing or inaccessible", firefoxRegKey),
			Error:   fmt.Sprintf("%s: %v", string(out), err),
		})
		report.OverallOK = false
	} else {
		regOutput := string(out)
		if strings.Contains(strings.ToLower(regOutput), strings.ToLower(firefoxManifestPath)) {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Windows Firefox Registry Key",
				Passed:  true,
				Details: fmt.Sprintf("%s correctly points to %s", firefoxRegKey, firefoxManifestPath),
			})
		} else {
			report.Checks = append(report.Checks, CheckItem{
				Name:    "Windows Firefox Registry Key Value",
				Passed:  false,
				Details: fmt.Sprintf("Key points to unexpected target: %s", regOutput),
			})
			report.OverallOK = false
		}
	}
}

func checkLinuxDiagnostics(report *DiagnosticReport, exePath, expectedChromeID, expectedFirefoxID string) {
	home, err := os.UserHomeDir()
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name: "Linux Home Directory", Passed: false, Details: err.Error(),
		})
		report.OverallOK = false
		return
	}

	chromePath := filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json")
	validateChromeManifestFile(report, chromePath, exePath, expectedChromeID)

	firefoxPath := filepath.Join(home, ".mozilla", "native-messaging-hosts", HostName+".json")
	validateFirefoxManifestFile(report, firefoxPath, exePath, expectedFirefoxID)
}

func checkDarwinDiagnostics(report *DiagnosticReport, exePath, expectedChromeID, expectedFirefoxID string) {
	home, err := os.UserHomeDir()
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name: "macOS Home Directory", Passed: false, Details: err.Error(),
		})
		report.OverallOK = false
		return
	}

	chromePath := filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts", HostName+".json")
	validateChromeManifestFile(report, chromePath, exePath, expectedChromeID)

	firefoxPath := filepath.Join(home, "Library", "Application Support", "Mozilla", "NativeMessagingHosts", HostName+".json")
	validateFirefoxManifestFile(report, firefoxPath, exePath, expectedFirefoxID)
}

func validateChromeManifestFile(report *DiagnosticReport, path, expectedExe, expectedChromeID string) {
	data, err := os.ReadFile(path)
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Chrome Native Messaging Manifest File",
			Passed:  false,
			Details: fmt.Sprintf("Manifest not found at %s", path),
			Error:   err.Error(),
		})
		report.OverallOK = false
		return
	}

	var m ChromeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Chrome Manifest JSON Parsing",
			Passed:  false,
			Details: fmt.Sprintf("Invalid JSON in %s", path),
			Error:   err.Error(),
		})
		report.OverallOK = false
		return
	}

	if m.Name != HostName || m.Type != "stdio" {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Chrome Manifest Schema",
			Passed:  false,
			Details: fmt.Sprintf("Unexpected manifest name (%s) or type (%s)", m.Name, m.Type),
		})
		report.OverallOK = false
		return
	}

	if len(m.AllowedOrigins) == 0 {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Chrome Manifest Allowed Origins",
			Passed:  false,
			Details: "allowed_origins array is empty",
		})
		report.OverallOK = false
		return
	}

	if !checkManifestPathExists(report, "Chrome", m.Path) {
		return
	}
	wantID := strings.Trim(strings.TrimPrefix(strings.TrimSpace(expectedChromeID), "chrome-extension://"), "/")
	if wantID == "" {
		wantID = DefaultChromeID
	}
	wantOrigin := "chrome-extension://" + wantID + "/"
	if !containsString(m.AllowedOrigins, wantOrigin) {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Chrome Manifest Allows The Extension",
			Passed:  false,
			Details: fmt.Sprintf("%s is not in allowed_origins %v, so the browser would refuse to start the companion", wantOrigin, m.AllowedOrigins),
		})
		report.OverallOK = false
		return
	}

	report.Checks = append(report.Checks, CheckItem{
		Name:    "Chrome Manifest Valid",
		Passed:  true,
		Details: fmt.Sprintf("Valid manifest at %s with %d origin(s)", path, len(m.AllowedOrigins)),
	})
}

func validateFirefoxManifestFile(report *DiagnosticReport, path, expectedExe, expectedFirefoxID string) {
	data, err := os.ReadFile(path)
	if err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Firefox Native Messaging Manifest File",
			Passed:  false,
			Details: fmt.Sprintf("Manifest not found at %s", path),
			Error:   err.Error(),
		})
		report.OverallOK = false
		return
	}

	var m FirefoxManifest
	if err := json.Unmarshal(data, &m); err != nil {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Firefox Manifest JSON Parsing",
			Passed:  false,
			Details: fmt.Sprintf("Invalid JSON in %s", path),
			Error:   err.Error(),
		})
		report.OverallOK = false
		return
	}

	if m.Name != HostName || m.Type != "stdio" {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Firefox Manifest Schema",
			Passed:  false,
			Details: fmt.Sprintf("Unexpected manifest name (%s) or type (%s)", m.Name, m.Type),
		})
		report.OverallOK = false
		return
	}

	if len(m.AllowedExtensions) == 0 {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Firefox Manifest Allowed Extensions",
			Passed:  false,
			Details: "allowed_extensions array is empty",
		})
		report.OverallOK = false
		return
	}

	if !checkManifestPathExists(report, "Firefox", m.Path) {
		return
	}
	wantFF := strings.TrimSpace(expectedFirefoxID)
	if wantFF == "" {
		wantFF = DefaultFirefoxID
	}
	if !containsString(m.AllowedExtensions, wantFF) {
		report.Checks = append(report.Checks, CheckItem{
			Name:    "Firefox Manifest Allows The Extension",
			Passed:  false,
			Details: fmt.Sprintf("%s is not in allowed_extensions %v, so the browser would refuse to start the companion", wantFF, m.AllowedExtensions),
		})
		report.OverallOK = false
		return
	}

	report.Checks = append(report.Checks, CheckItem{
		Name:    "Firefox Manifest Valid",
		Passed:  true,
		Details: fmt.Sprintf("Valid manifest at %s with %d extension(s)", path, len(m.AllowedExtensions)),
	})
}

// checkManifestPathExists fails the report when the binary a manifest points at is missing, which is what
// happens when the downloaded file the companion was first run from is later moved or deleted.
func checkManifestPathExists(report *DiagnosticReport, browser, path string) bool {
	fi, err := os.Stat(path)
	if err == nil && !fi.IsDir() {
		return true
	}
	report.Checks = append(report.Checks, CheckItem{
		Name:    browser + " Manifest Points At The Companion",
		Passed:  false,
		Details: fmt.Sprintf("The manifest points at %q, which does not exist. Run the companion once to register it again.", path),
	})
	report.OverallOK = false
	return false
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
