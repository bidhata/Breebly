package engine

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"breebly/host/internal/protocol"
)

// Merging separate video and audio streams into one MP4, and converting to MP3, needs ffmpeg. Breebly
// installs it once into its own folder, the way it installs yt-dlp, but only after checking the
// download against the SHA-256 published next to it.

// VerifyError reports a download whose checksum does not match, or could not be checked. Nothing that
// fails verification is ever installed.
type VerifyError struct {
	Component string
	Detail    string
}

func (e *VerifyError) Error() string {
	return fmt.Sprintf("could not verify the %s download: %s", e.Component, e.Detail)
}

// NoAutoInstallError means there is no verified download for this platform; Hint says what to do instead.
type NoAutoInstallError struct {
	Component string
	Hint      string
}

func (e *NoAutoInstallError) Error() string {
	return fmt.Sprintf("%s cannot be installed automatically on this computer. %s", e.Component, e.Hint)
}

// ErrorCode maps a bootstrap failure to the protocol error code the browser is told.
func ErrorCode(err error) string {
	var ve *VerifyError
	var na *NoAutoInstallError
	switch {
	case errors.As(err, &ve):
		return protocol.ErrCodeEngineVerifyFail
	case errors.As(err, &na):
		return protocol.ErrCodeEngineMissing
	default:
		return protocol.ErrCodeBootstrapError
	}
}

type ffmpegSource struct {
	URL         string
	ChecksumURL string
	Kind        string // "zip" or "tar.xz"
}

const (
	btbnBase = "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
	gyanBase = "https://www.gyan.dev/ffmpeg/builds/"
)

// GetFFmpegSource returns the verified download for this platform. The Windows x64 build is the smaller
// "essentials" build (about 114 MB; the full build is 196 MB). macOS has no download whose checksum
// Breebly can check, so it is not installed automatically.
func GetFFmpegSource(goos, goarch string) (ffmpegSource, error) {
	switch {
	case goos == "windows" && goarch == "amd64":
		return ffmpegSource{gyanBase + "ffmpeg-release-essentials.zip", gyanBase + "ffmpeg-release-essentials.zip.sha256", "zip"}, nil
	case goos == "windows" && goarch == "arm64":
		return ffmpegSource{btbnBase + "ffmpeg-master-latest-winarm64-gpl.zip", btbnBase + "checksums.sha256", "zip"}, nil
	case goos == "linux" && goarch == "amd64":
		return ffmpegSource{btbnBase + "ffmpeg-master-latest-linux64-gpl.tar.xz", btbnBase + "checksums.sha256", "tar.xz"}, nil
	case goos == "linux" && goarch == "arm64":
		return ffmpegSource{btbnBase + "ffmpeg-master-latest-linuxarm64-gpl.tar.xz", btbnBase + "checksums.sha256", "tar.xz"}, nil
	case goos == "darwin":
		return ffmpegSource{}, &NoAutoInstallError{"ffmpeg", "Install it with: brew install ffmpeg"}
	default:
		return ffmpegSource{}, &NoAutoInstallError{"ffmpeg", "Install ffmpeg with your package manager."}
	}
}

// maxBinarySize bounds how much is written for any one extracted file (a real ffmpeg build is ~110-220 MB).
// It is a variable only so a test can lower it.
var maxBinarySize int64 = 600 << 20

func ffmpegBinaryNames(goos string) []string {
	if goos == "windows" {
		return []string{"ffmpeg.exe", "ffprobe.exe"}
	}
	return []string{"ffmpeg", "ffprobe"}
}

// ensureFFmpeg downloads, verifies and installs ffmpeg and ffprobe into binDir and returns the ffmpeg path.
func ensureFFmpeg(ctx context.Context, binDir string, onProgress ProgressCallback) (string, error) {
	src, err := GetFFmpegSource(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	return installFFmpegFrom(ctx, binDir, src, runtime.GOOS, onProgress)
}

func installFFmpegFrom(ctx context.Context, binDir string, src ffmpegSource, goos string, onProgress ProgressCallback) (string, error) {
	emit := func(status string, pct float64, msg string) {
		if onProgress != nil {
			onProgress(protocol.BootstrapEvent{ProtocolVersion: protocol.CurrentProtocolVersion, Event: "bootstrap_progress",
				Component: "ffmpeg", Status: status, Percent: pct, Message: msg})
		}
	}
	work, err := os.MkdirTemp(binDir, ".ffmpeg-setup-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	emit("downloading", 0, "Downloading ffmpeg...")
	archive := filepath.Join(work, "ffmpeg-archive")
	if err := downloadFileWithProgress(ctx, src.URL, archive, "ffmpeg", onProgress); err != nil {
		return "", fmt.Errorf("failed to download ffmpeg: %w", err)
	}

	emit("verifying", 100, "Checking the download...")
	if err := verifyDownload(ctx, archive, path.Base(src.URL), src.ChecksumURL, "ffmpeg"); err != nil {
		return "", err
	}

	emit("installing", 100, "Installing ffmpeg...")
	names := ffmpegBinaryNames(goos)
	extracted := filepath.Join(work, "out")
	if err := os.MkdirAll(extracted, 0o755); err != nil {
		return "", err
	}
	switch src.Kind {
	case "zip":
		err = extractFromZip(archive, extracted, names)
	case "tar.xz":
		err = extractFromTarXz(ctx, archive, extracted, names)
	default:
		err = fmt.Errorf("unknown archive type %q", src.Kind)
	}
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if err := os.Rename(filepath.Join(extracted, n), filepath.Join(binDir, n)); err != nil {
			return "", fmt.Errorf("could not install %s: %w", n, err)
		}
	}
	emit("ready", 100, "ffmpeg ready")
	return filepath.Join(binDir, names[0]), nil
}

// verifyDownload checks the file against the checksum published at checksumURL. A missing or unreadable
// checksum is a failure too: an unchecked binary is never installed.
func verifyDownload(ctx context.Context, file, assetName, checksumURL, component string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return &VerifyError{component, err.Error()}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return &VerifyError{component, "the checksum could not be downloaded: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &VerifyError{component, fmt.Sprintf("the checksum server returned HTTP %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return &VerifyError{component, "the checksum could not be read: " + err.Error()}
	}
	want, err := parseChecksum(string(body), assetName)
	if err != nil {
		return &VerifyError{component, err.Error()}
	}
	got, err := sha256File(file)
	if err != nil {
		return &VerifyError{component, err.Error()}
	}
	if got != want {
		return &VerifyError{component, "the download does not match its published checksum"}
	}
	return nil
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// parseChecksum reads either "<sha256>  <file name>" lines (the name may be marked with '*') and picks the
// line for assetName, or a file holding just one bare sha256.
func parseChecksum(text, assetName string) (string, error) {
	isHex := func(s string) bool {
		if len(s) != 64 {
			return false
		}
		_, err := hex.DecodeString(s)
		return err == nil
	}
	fields := strings.Fields(text)
	if len(fields) == 1 && isHex(fields[0]) {
		return strings.ToLower(fields[0]), nil
	}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && isHex(f[0]) && strings.TrimPrefix(f[1], "*") == assetName {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("no checksum is published for %s", assetName)
}

// extractFromZip writes only the wanted binaries (found under a bin/ folder) into destDir. Names inside the
// archive are used only to recognise files, never to build a path, so a hostile archive cannot write elsewhere.
func extractFromZip(archive, destDir string, wanted []string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("the ffmpeg download is not a valid archive: %w", err)
	}
	defer zr.Close()
	found := map[string]bool{}
	for _, f := range zr.File {
		base := path.Base(f.Name)
		if f.FileInfo().IsDir() || !contains(wanted, base) || !strings.Contains("/"+path.Dir(f.Name)+"/", "/bin/") || found[base] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeBounded(filepath.Join(destDir, base), rc)
		rc.Close()
		if err != nil {
			return err
		}
		found[base] = true
	}
	for _, n := range wanted {
		if !found[n] {
			return fmt.Errorf("the ffmpeg download does not contain %s", n)
		}
	}
	return nil
}

func writeBounded(dest string, r io.Reader) error {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, maxBinarySize+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxBinarySize {
		err = fmt.Errorf("%s is larger than the %d MB limit", filepath.Base(dest), maxBinarySize>>20)
	}
	if err != nil {
		os.Remove(dest)
	}
	return err
}

// extractFromTarXz unpacks the wanted binaries with the system tar (Go's standard library has no xz decoder
// and Breebly takes no dependencies). tar runs without a shell, with fixed arguments, into a private folder.
func extractFromTarXz(ctx context.Context, archive, destDir string, wanted []string) error {
	tmp := filepath.Join(destDir, "tar")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	args := []string{"-xJf", archive, "-C", tmp, "--wildcards"}
	for _, n := range wanted {
		args = append(args, "*/bin/"+n)
	}
	if out, err := exec.CommandContext(ctx, "tar", args...).CombinedOutput(); err != nil {
		return &NoAutoInstallError{"ffmpeg", fmt.Sprintf("Unpacking needs the 'tar' and 'xz' tools (%v). Install ffmpeg with your package manager instead. %s", err, strings.TrimSpace(string(out)))}
	}
	for _, n := range wanted {
		matches, _ := filepath.Glob(filepath.Join(tmp, "*", "bin", n))
		if len(matches) != 1 {
			return fmt.Errorf("the ffmpeg download does not contain %s", n)
		}
		fi, err := os.Stat(matches[0])
		if err != nil || fi.Size() > maxBinarySize {
			return fmt.Errorf("%s is missing or larger than the %d MB limit", n, maxBinarySize>>20)
		}
		if err := os.Rename(matches[0], filepath.Join(destDir, n)); err != nil {
			return err
		}
		_ = os.Chmod(filepath.Join(destDir, n), 0o755)
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
