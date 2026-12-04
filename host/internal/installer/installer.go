package installer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	HostName        = "com.breebly.host"
	HostDescription = "Breebly desktop companion"
	DefaultFirefoxID = "breebly@local.extension"

	// DefaultChromeID is the extension ID produced by the "key" field in
	// extension/manifest_chrome.json. Pinning the key makes the ID identical on every
	// machine, so setup never has to ask the user for it.
	DefaultChromeID = "fcikncpehfdjglfmemalmcggpdehlfej"
)

// CommandExecutor executes external commands, mockable in tests.
type CommandExecutor func(name string, args ...string) ([]byte, error)

var DefaultExecutor CommandExecutor = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

var chromeIDPattern = regexp.MustCompile(`^[a-p]{32}$`)

// ChromeManifest represents the Native Messaging manifest for Chromium browsers.
type ChromeManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"` // "stdio"
	AllowedOrigins []string `json:"allowed_origins"`
}

// FirefoxManifest represents the Native Messaging manifest for Mozilla Firefox.
type FirefoxManifest struct {
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Path              string   `json:"path"`
	Type              string   `json:"type"` // "stdio"
	AllowedExtensions []string `json:"allowed_extensions"`
}

// InstallOptions configures host installation.
type InstallOptions struct {
	ChromeID   string
	FirefoxID  string
	HostBinary string          // Path to host binary; if empty, current executable is used
	Executor   CommandExecutor // If nil, DefaultExecutor is used
	TargetOS   string          // If empty, runtime.GOOS is used
}

// UninstallOptions configures host removal.
type UninstallOptions struct {
	Executor CommandExecutor
	TargetOS string
}

// GetExecutablePath returns the absolute path to the current or specified host binary.
func GetExecutablePath(customPath string) (string, error) {
	if customPath != "" {
		return filepath.Abs(customPath)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Abs(exe)
}

// GenerateChromeManifest creates the JSON bytes for Chrome.
func GenerateChromeManifest(hostPath, chromeID string) ([]byte, error) {
	return GenerateChromeManifestWithOrigins(hostPath, []string{chromeID})
}

func chromeExtensionID(origin string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(origin), "chrome-extension://"), "/")
}

// GenerateChromeManifestWithOrigins creates the JSON bytes for Chrome with multiple allowed origins.
func GenerateChromeManifestWithOrigins(hostPath string, origins []string) ([]byte, error) {
	unique := make(map[string]bool)
	var valid []string
	for _, o := range origins {
		id := chromeExtensionID(o)
		// Only genuine Chrome extension IDs (32 letters a-p) may reach allowed_origins: a stray "*",
		// a URL or a typo would otherwise be written into the manifest and survive every later install.
		if !chromeIDPattern.MatchString(id) {
			continue
		}
		o = "chrome-extension://" + id + "/"
		if !unique[o] {
			unique[o] = true
			valid = append(valid, o)
		}
	}

	if len(valid) == 0 {
		return nil, errors.New("at least one chrome extension ID or origin must be provided")
	}

	manifest := ChromeManifest{
		Name:           HostName,
		Description:    HostDescription,
		Path:           hostPath,
		Type:           "stdio",
		AllowedOrigins: valid,
	}
	return json.MarshalIndent(manifest, "", "  ")
}

// GenerateFirefoxManifest creates the JSON bytes for Firefox.
func GenerateFirefoxManifest(hostPath, firefoxID string) ([]byte, error) {
	if firefoxID == "" {
		firefoxID = DefaultFirefoxID
	}
	manifest := FirefoxManifest{
		Name:              HostName,
		Description:       HostDescription,
		Path:              hostPath,
		Type:              "stdio",
		AllowedExtensions: []string{firefoxID},
	}
	return json.MarshalIndent(manifest, "", "  ")
}

// Install registers the native messaging host for Chrome and Firefox on the target OS.
func Install(opts InstallOptions) error {
	osType := opts.TargetOS
	if osType == "" {
		osType = runtime.GOOS
	}
	execRunner := opts.Executor
	if execRunner == nil {
		execRunner = DefaultExecutor
	}

	exePath, err := GetExecutablePath(opts.HostBinary)
	if err != nil {
		return fmt.Errorf("failed to determine executable path: %w", err)
	}

	// Gather origins from options, existing manifest, and local browser installations
	origins := []string{}
	// ChromeID may hold several comma-separated IDs (for example a Web Store ID plus the pinned dev ID).
	for id := range strings.SplitSeq(opts.ChromeID, ",") {
		if id = strings.TrimSpace(id); id != "" {
			origins = append(origins, id)
		}
	}

	// Try reading existing Chrome manifest to preserve previously registered origins
	var existingPath string
	switch osType {
	case "windows":
		if appDir, err := GetWindowsAppDir(); err == nil {
			existingPath = filepath.Join(appDir, HostName+".json")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			existingPath = filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts", HostName+".json")
		}
	default:
		if home, err := os.UserHomeDir(); err == nil {
			existingPath = filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json")
		}
	}

	if existingPath != "" {
		if data, err := os.ReadFile(existingPath); err == nil {
			var existing ChromeManifest
			if err := json.Unmarshal(data, &existing); err == nil {
				origins = append(origins, existing.AllowedOrigins...)
			}
		}
	}

	// Always allow the pinned Breebly extension ID (duplicates are removed when the manifest is generated)
	origins = append(origins, DefaultChromeID)

	chromeJSON, err := GenerateChromeManifestWithOrigins(exePath, origins)
	if err != nil {
		return err
	}
	firefoxJSON, err := GenerateFirefoxManifest(exePath, opts.FirefoxID)
	if err != nil {
		return err
	}

	switch osType {
	case "windows":
		return installWindows(exePath, chromeJSON, firefoxJSON, execRunner)
	case "darwin":
		return installDarwin(chromeJSON, firefoxJSON)
	case "linux":
		return installLinux(chromeJSON, firefoxJSON)
	default:
		return fmt.Errorf("unsupported operating system: %s", osType)
	}
}

// Uninstall unregisters the native messaging host on the target OS.
func Uninstall(opts UninstallOptions) error {
	osType := opts.TargetOS
	if osType == "" {
		osType = runtime.GOOS
	}
	execRunner := opts.Executor
	if execRunner == nil {
		execRunner = DefaultExecutor
	}

	switch osType {
	case "windows":
		return uninstallWindows(execRunner)
	case "darwin":
		return uninstallDarwin()
	case "linux":
		return uninstallLinux()
	default:
		return fmt.Errorf("unsupported operating system: %s", osType)
	}
}

// Windows-specific installation:
// On Windows:
// 1. Manifest files are saved in %LOCALAPPDATA%\Breebly\
// 2. Registry keys are registered under HKCU\Software\Google\Chrome\NativeMessagingHosts\<HostName>
//    and HKCU\Software\Mozilla\NativeMessagingHosts\<HostName>
//    and HKCU\Software\Microsoft\Edge\NativeMessagingHosts\<HostName>

func GetWindowsAppDir() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		appData := os.Getenv("APPDATA")
		if appData == "" {
			userProfile := os.Getenv("USERPROFILE")
			if userProfile == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return "", err
				}
				userProfile = home
			}
			localAppData = filepath.Join(userProfile, "AppData", "Local")
		} else {
			localAppData = appData
		}
	}
	dir := filepath.Join(localAppData, "Breebly")
	return dir, nil
}

func installWindows(exePath string, chromeJSON, firefoxJSON []byte, runner CommandExecutor) error {
	appDir, err := GetWindowsAppDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(appDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %q: %w", appDir, err)
	}

	chromeManifestPath := filepath.Join(appDir, HostName+".json")
	firefoxManifestPath := filepath.Join(appDir, HostName+".firefox.json")

	if err := os.WriteFile(chromeManifestPath, chromeJSON, 0644); err != nil {
		return fmt.Errorf("failed to write Chrome manifest to %q: %w", chromeManifestPath, err)
	}
	if err := os.WriteFile(firefoxManifestPath, firefoxJSON, 0644); err != nil {
		return fmt.Errorf("failed to write Firefox manifest to %q: %w", firefoxManifestPath, err)
	}

	// Register with Google Chrome
	chromeRegKey := fmt.Sprintf(`HKCU\Software\Google\Chrome\NativeMessagingHosts\%s`, HostName)
	if out, err := runner("reg", "add", chromeRegKey, "/ve", "/t", "REG_SZ", "/d", chromeManifestPath, "/f"); err != nil {
		return fmt.Errorf("failed to register Chrome registry key: %s (error: %w)", string(out), err)
	}

	// Register with Microsoft Edge (shares Chromium format)
	edgeRegKey := fmt.Sprintf(`HKCU\Software\Microsoft\Edge\NativeMessagingHosts\%s`, HostName)
	_, _ = runner("reg", "add", edgeRegKey, "/ve", "/t", "REG_SZ", "/d", chromeManifestPath, "/f")

	// Register with Mozilla Firefox
	firefoxRegKey := fmt.Sprintf(`HKCU\Software\Mozilla\NativeMessagingHosts\%s`, HostName)
	if out, err := runner("reg", "add", firefoxRegKey, "/ve", "/t", "REG_SZ", "/d", firefoxManifestPath, "/f"); err != nil {
		return fmt.Errorf("failed to register Firefox registry key: %s (error: %w)", string(out), err)
	}

	return nil
}

func uninstallWindows(runner CommandExecutor) error {
	appDir, err := GetWindowsAppDir()
	if err == nil {
		chromeManifestPath := filepath.Join(appDir, HostName+".json")
		firefoxManifestPath := filepath.Join(appDir, HostName+".firefox.json")
		_ = os.Remove(chromeManifestPath)
		_ = os.Remove(firefoxManifestPath)
	}

	chromeRegKey := fmt.Sprintf(`HKCU\Software\Google\Chrome\NativeMessagingHosts\%s`, HostName)
	_, _ = runner("reg", "delete", chromeRegKey, "/f")

	edgeRegKey := fmt.Sprintf(`HKCU\Software\Microsoft\Edge\NativeMessagingHosts\%s`, HostName)
	_, _ = runner("reg", "delete", edgeRegKey, "/f")

	firefoxRegKey := fmt.Sprintf(`HKCU\Software\Mozilla\NativeMessagingHosts\%s`, HostName)
	_, _ = runner("reg", "delete", firefoxRegKey, "/f")

	return nil
}

// Linux installation paths
func installLinux(chromeJSON, firefoxJSON []byte) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	targets := []struct {
		dir  string
		data []byte
	}{
		{filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts"), chromeJSON},
		{filepath.Join(home, ".config", "chromium", "NativeMessagingHosts"), chromeJSON},
		{filepath.Join(home, ".mozilla", "native-messaging-hosts"), firefoxJSON},
	}

	for _, target := range targets {
		if err := os.MkdirAll(target.dir, 0755); err != nil {
			continue
		}
		manifestPath := filepath.Join(target.dir, HostName+".json")
		if err := os.WriteFile(manifestPath, target.data, 0644); err != nil {
			return fmt.Errorf("failed to write %q: %w", manifestPath, err)
		}
	}
	return nil
}

func uninstallLinux() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	paths := []string{
		filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", HostName+".json"),
		filepath.Join(home, ".config", "chromium", "NativeMessagingHosts", HostName+".json"),
		filepath.Join(home, ".mozilla", "native-messaging-hosts", HostName+".json"),
	}

	for _, p := range paths {
		_ = os.Remove(p)
	}
	return nil
}

// macOS installation paths
func installDarwin(chromeJSON, firefoxJSON []byte) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	targets := []struct {
		dir  string
		data []byte
	}{
		{filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts"), chromeJSON},
		{filepath.Join(home, "Library", "Application Support", "Mozilla", "NativeMessagingHosts"), firefoxJSON},
	}

	for _, target := range targets {
		if err := os.MkdirAll(target.dir, 0755); err != nil {
			return err
		}
		manifestPath := filepath.Join(target.dir, HostName+".json")
		if err := os.WriteFile(manifestPath, target.data, 0644); err != nil {
			return fmt.Errorf("failed to write %q: %w", manifestPath, err)
		}
	}
	return nil
}

func uninstallDarwin() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	paths := []string{
		filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts", HostName+".json"),
		filepath.Join(home, "Library", "Application Support", "Mozilla", "NativeMessagingHosts", HostName+".json"),
	}

	for _, p := range paths {
		_ = os.Remove(p)
	}
	return nil
}
