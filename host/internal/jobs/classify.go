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
}

func (e *JobError) Error() string { return e.Message }

// ErrorCode returns the protocol error code carried by err, or YTDLP_ERROR for anything else.
func ErrorCode(err error) string {
	var je *JobError
	if errors.As(err, &je) {
		return je.Code
	}
	return protocol.ErrCodeYtdlpError
}

var drmMarkers = []string{"drm protected", "drm-protected", "has drm", "drm is not supported", "widevine"}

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
	for _, m := range drmMarkers {
		if strings.Contains(low, m) {
			return protocol.ErrCodeDRMProtected,
				"This video is protected by DRM, so Breebly cannot save it. Use the site's own offline feature instead."
		}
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
