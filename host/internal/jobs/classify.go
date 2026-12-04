package jobs

import (
	"errors"
	"strings"

	"breebly/host/internal/protocol"
)

// JobError is a failed download with a stable error code, so the manager and the browser
// can tell "needs sign-in" apart from a generic failure.
type JobError struct {
	Code    string
	Message string
	Cause   error
}

func (e *JobError) Unwrap() error { return e.Cause }

func (e *JobError) Error() string { return e.Message }

// ErrorCode returns the protocol error code carried by err, or YTDLP_ERROR for anything else.
func ErrorCode(err error) string {
	var je *JobError
	if errors.As(err, &je) {
		return je.Code
	}
	return protocol.ErrCodeYtdlpError
}

// Require an affirmative diagnosis, not a codec name, URL, or warning about other formats.
var drmMarkers = []string{"is drm protected", "is drm-protected", "is protected by drm", "this video has drm", "widevine license required"}

func reportsDRM(stderr string) bool {
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.Contains(line, "warning:") || strings.Contains(line, "[debug]") {
			continue
		}
		// Match diagnostics, not words in a media URL.
		for _, field := range strings.Fields(line) {
			if strings.Contains(field, "://") {
				line = strings.ReplaceAll(line, field, " ")
			}
		}
		if strings.Contains(line, "if ") || strings.Contains(line, "possibly ") || strings.Contains(line, "might ") || strings.Contains(line, "may ") || strings.Contains(line, "whether ") {
			continue
		}
		for _, marker := range drmMarkers {
			if strings.Contains(line, marker) {
				return true
			}
		}
	}
	return false
}

// yt-dlp's wording when it needs ffmpeg/ffprobe (to merge video and audio, or convert to MP3) and cannot find it.
var ffmpegMarkers = []string{"ffmpeg is not installed", "ffmpeg not found", "ffprobe and ffmpeg not found", "ffprobe not found"}

var authMarkers = []string{
	"http error 401",
	"login required", "login is required", "log in to", "sign in to", "please sign in", "please log in",
	"requires authentication", "authentication required", "use --cookies",
	"this video is private", "private video", "members-only", "members only", "join this channel",
}

// ClassifyFailure turns yt-dlp's stderr into a protocol error code and a message written for
// the person using Breebly. Unrecognised failures keep yt-dlp's own text.
func ClassifyFailure(stderr string) (code, message string) {
	low := strings.ToLower(stderr)
	if reportsDRM(low) {
		return protocol.ErrCodeDRMProtected, "This video is protected. If the streaming service offers offline viewing, use Download in its app."
	}
	for _, m := range ffmpegMarkers {
		if strings.Contains(low, m) {
			return protocol.ErrCodeEngineMissing,
				"Breebly needs ffmpeg to combine video and audio, but it is not installed and could not be set up automatically. Install ffmpeg (Windows: winget install ffmpeg, macOS: brew install ffmpeg, Linux: your package manager) and try again."
		}
	}
	for _, m := range authMarkers {
		if strings.Contains(low, m) {
			return protocol.ErrCodeAuthRequired,
				"This video needs you to be signed in. Sign in on the site in your browser, then turn on \"Use my browser sign-in for this site\" under More options and try again."
		}
	}
	if strings.Contains(low, "error: unsupported url:") {
		return protocol.ErrCodeMediaSourceNeeded, "The downloader could not read this page as a video. Retry from the original tab to look for its player."
	}
	if strings.Contains(low, "[cloudflarestream]") && strings.Contains(low, "no video formats found") {
		return protocol.ErrCodeMediaSourceNeeded, "Cloudflare returned no downloadable formats for this link. Retry from the original tab to check for a current video source."
	}
	return protocol.ErrCodeYtdlpError, stderr
}
