package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// GetStandardDirectories returns resolved absolute paths for common user directories.
func GetStandardDirectories() map[string]string {
	dirs := make(map[string]string)
	home, err := os.UserHomeDir()
	if err != nil {
		return dirs
	}

	dirs["home"] = home
	dirs["downloads"] = filepath.Join(home, "Downloads")
	dirs["desktop"] = filepath.Join(home, "Desktop")

	switch runtime.GOOS {
	case "darwin":
		dirs["videos"] = filepath.Join(home, "Movies")
	default:
		dirs["videos"] = filepath.Join(home, "Videos")
	}

	return dirs
}

// PickFolder displays a native OS folder selection dialog and returns the selected path.
// Returns (selectedPath, cancelled, error).
func PickFolder(ctx context.Context, title, initialPath string) (string, bool, error) {
	if title == "" {
		title = "Select Download Folder"
	}

	dialogCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	switch runtime.GOOS {
	case "windows":
		return pickFolderWindows(dialogCtx, title, initialPath)
	case "darwin":
		return pickFolderDarwin(dialogCtx, title, initialPath)
	default:
		return pickFolderLinux(dialogCtx, title, initialPath)
	}
}

func pickFolderWindows(ctx context.Context, title, initialPath string) (string, bool, error) {
	// Shell.Application.BrowseForFolder COM API:
	// Options: 0x0041 = BIF_RETURNONLYFSDIRS (0x0001) | BIF_NEWDIALOGSTYLE (0x0040)
	//
	// The title is handed over in an environment variable, never spliced into the script text:
	// PowerShell evaluates $(...) and backtick escapes inside double-quoted strings, which Go's %q
	// does not neutralise, so a hostile title could otherwise run commands.
	const script = `
$app = New-Object -ComObject Shell.Application
$folder = $app.BrowseForFolder(0, $env:BREEBLY_PICK_TITLE, 0x0041, 0)
if ($folder) {
    [Console]::Out.Write($folder.Self.Path)
}
`

	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "BREEBLY_PICK_TITLE="+title)
	var out bytes.Buffer
	cmd.Stdout = &out

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", true, nil // Timed out or cancelled
		}
		return "", false, fmt.Errorf("windows folder dialog failed: %w", err)
	}

	res := strings.TrimSpace(out.String())
	if res == "" {
		return "", true, nil // User clicked Cancel
	}
	return res, false, nil
}

func pickFolderDarwin(ctx context.Context, title, initialPath string) (string, bool, error) {
	osaScript := fmt.Sprintf(`POSIX path of (choose folder with prompt %q)`, title)
	cmd := exec.CommandContext(ctx, "osascript", "-e", osaScript)
	var out bytes.Buffer
	cmd.Stdout = &out

	if err := cmd.Run(); err != nil {
		return "", true, nil // osascript exits with error on Cancel
	}

	res := strings.TrimSpace(out.String())
	if res == "" {
		return "", true, nil
	}
	return res, false, nil
}

func pickFolderLinux(ctx context.Context, title, initialPath string) (string, bool, error) {
	// Try zenity first
	if _, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--directory", "--title=" + title}
		if initialPath != "" {
			args = append(args, "--filename="+initialPath)
		}
		cmd := exec.CommandContext(ctx, "zenity", args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", true, nil // Cancelled
		}
		return strings.TrimSpace(out.String()), false, nil
	}

	// Try kdialog
	if _, err := exec.LookPath("kdialog"); err == nil {
		args := []string{"--getexistingdirectory", initialPath, "--title", title}
		cmd := exec.CommandContext(ctx, "kdialog", args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", true, nil
		}
		return strings.TrimSpace(out.String()), false, nil
	}

	return "", false, fmt.Errorf("no native dialog utility available (zenity or kdialog required on Linux)")
}
