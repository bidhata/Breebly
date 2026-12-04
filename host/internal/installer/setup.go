package installer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// StableInstallDir returns the per-user folder where the companion lives after setup.
// Registering a binary that sits in Downloads would break as soon as the user moves or
// deletes it, so setup copies it here first.
func StableInstallDir(goos string) (string, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "windows":
		return GetWindowsAppDir()
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "Breebly"), nil
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "breebly"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "breebly"), nil
	}
}

// CopyToStableDir copies the binary at src into dir (keeping its file name) and returns the
// new path. If src already lives in dir it is returned unchanged.
func CopyToStableDir(src, dir string) (string, error) {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, filepath.Base(absSrc))
	if sameFile(absSrc, dest) {
		return dest, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("could not create %q: %w", dir, err)
	}
	in, err := os.Open(absSrc)
	if err != nil {
		return "", err
	}
	defer in.Close()

	// Write to a temp file and rename so a failed copy never leaves a half-written binary.
	tmp, err := os.CreateTemp(dir, ".breebly-setup-*")
	if err != nil {
		return "", fmt.Errorf("could not write to %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("could not replace %q (is Breebly running?): %w", dest, err)
	}
	return dest, nil
}

func sameFile(a, b string) bool {
	// Windows and macOS file systems ignore case by default; on Linux "/x/App" and "/x/app" are different folders.
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
			return true
		}
	} else if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// SetupResult describes what Setup did, for showing to the user.
type SetupResult struct {
	InstalledPath string
	ChromeID      string
	FirefoxID     string
}

// Setup is the one-step install used when the companion is opened directly (double-click).
// It copies the binary to a stable per-user folder and registers it for Chrome, Edge and Firefox.
func Setup(opts InstallOptions) (SetupResult, error) {
	osType := opts.TargetOS
	src, err := GetExecutablePath(opts.HostBinary)
	if err != nil {
		return SetupResult{}, fmt.Errorf("could not locate the companion: %w", err)
	}
	dir, err := StableInstallDir(osType)
	if err != nil {
		return SetupResult{}, err
	}
	dest, err := CopyToStableDir(src, dir)
	if err != nil {
		return SetupResult{}, err
	}
	opts.HostBinary = dest
	if opts.ChromeID == "" {
		opts.ChromeID = DefaultChromeID
	}
	if opts.FirefoxID == "" {
		opts.FirefoxID = DefaultFirefoxID
	}
	if err := Install(opts); err != nil {
		return SetupResult{}, err
	}
	return SetupResult{InstalledPath: dest, ChromeID: opts.ChromeID, FirefoxID: opts.FirefoxID}, nil
}
