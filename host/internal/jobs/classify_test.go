package jobs

import (
	"errors"
	"fmt"
	"testing"

	"breebly/host/internal/protocol"
)

func TestClassifyFailure(t *testing.T) {
	cases := []struct {
		name, stderr, want string
	}{
		{"unsupported page", "ERROR: Unsupported URL: https://example.com/lesson/1", protocol.ErrCodeMediaSourceNeeded},
		{"cloudflare empty formats", "ERROR: [CloudflareStream] demo: No video formats found!; please report this issue", protocol.ErrCodeMediaSourceNeeded},
		{"unrelated extractor", "ERROR: [other] demo: No video formats found!", protocol.ErrCodeYtdlpError},
		{"cloudflare login required", "HTTP Error 401: Unauthorized\nERROR: [CloudflareStream] demo: No video formats found!", protocol.ErrCodeAuthRequired},
		{"plain 401", "ERROR: [generic] clip: Unable to download webpage: HTTP Error 401: Unauthorized", protocol.ErrCodeAuthRequired},
		{"youtube bot check", "ERROR: [youtube] abc: Sign in to confirm you're not a bot. Use --cookies-from-browser or --cookies", protocol.ErrCodeAuthRequired},
		{"private video", "ERROR: [vimeo] 1: This video is private", protocol.ErrCodeAuthRequired},
		{"members only", "ERROR: [youtube] x: Join this channel to get access to members-only content", protocol.ErrCodeAuthRequired},
		{"login required", "ERROR: [site] x: Login required", protocol.ErrCodeAuthRequired},
		{"conditional diagnosis", "Could not tell whether this video is DRM protected", protocol.ErrCodeYtdlpError},
		{"widevine mentioned", "ERROR: Failed to read Widevine metadata", protocol.ErrCodeYtdlpError},
		{"negated DRM", "ERROR: This video is not DRM-protected; format unavailable", protocol.ErrCodeYtdlpError},
		{"warning only", "WARNING: This format is DRM protected\nERROR: HTTP Error 403", protocol.ErrCodeYtdlpError},
		{"drm", "ERROR: [site] x: This video is DRM protected", protocol.ErrCodeDRMProtected},
		{"ffmpeg missing for merge", "ERROR: You have requested merging of multiple formats but ffmpeg is not installed. Aborting", protocol.ErrCodeEngineMissing},
		{"ffmpeg missing for audio", "ERROR: Postprocessing: ffprobe and ffmpeg not found. Please install or provide the path using --ffmpeg-location", protocol.ErrCodeEngineMissing},
		{"drm wins over sign in", "ERROR: This video is DRM protected. Sign in to confirm", protocol.ErrCodeDRMProtected},
		{"403 is not assumed to be a login", "ERROR: unable to download video data: HTTP Error 403: Forbidden", protocol.ErrCodeYtdlpError},
		{"404", "ERROR: HTTP Error 404: Not Found", protocol.ErrCodeYtdlpError},
		{"empty", "", protocol.ErrCodeYtdlpError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, msg := ClassifyFailure(c.stderr)
			if code != c.want {
				t.Errorf("code = %s, want %s", code, c.want)
			}
			if code == protocol.ErrCodeYtdlpError && msg != c.stderr {
				t.Errorf("unrecognised failures must keep yt-dlp's text, got %q", msg)
			}
			if code != protocol.ErrCodeYtdlpError && msg == c.stderr {
				t.Errorf("recognised failures must get a plain-language message")
			}
		})
	}
}

func TestErrorCode(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &JobError{Code: protocol.ErrCodeAuthRequired, Message: "x"})
	if got := ErrorCode(err); got != protocol.ErrCodeAuthRequired {
		t.Errorf("ErrorCode = %s", got)
	}
	if got := ErrorCode(errors.New("boom")); got != protocol.ErrCodeYtdlpError {
		t.Errorf("plain errors should map to YTDLP_ERROR, got %s", got)
	}
}
