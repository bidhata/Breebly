package jobs

import (
	"errors"
	"strings"
	"testing"

	"breebly/host/internal/protocol"
)

func TestTokenizeFlags(t *testing.T) {
	tests := []struct {
		input    string
		expected []string
		wantErr  bool
	}{
		{
			input:    `--embed-thumbnail --write-subs`,
			expected: []string{"--embed-thumbnail", "--write-subs"},
		},
		{
			input:    `--sub-langs "en,es" --audio-quality '320k'`,
			expected: []string{"--sub-langs", "en,es", "--audio-quality", "320k"},
		},
		{
			input:    `--header "User-Agent: Custom Agent" --add-header "Origin: https://example.com"`,
			expected: []string{"--header", "User-Agent: Custom Agent", "--add-header", "Origin: https://example.com"},
		},
		{
			input:   `--unmatched "quotes here`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		tokens, err := TokenizeFlags(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("expected error for %q, got nil", tc.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.input, err)
		}
		if len(tokens) != len(tc.expected) {
			t.Fatalf("token count mismatch for %q: got %v, want %v", tc.input, tokens, tc.expected)
		}
		for i := range tokens {
			if tokens[i] != tc.expected[i] {
				t.Errorf("token %d mismatch: got %q, want %q", i, tokens[i], tc.expected[i])
			}
		}
	}
}

func TestValidateCustomFlagsDenylist(t *testing.T) {
	deniedCases := []string{
		`--exec "rm -rf /"`,
		`--exec-before-download "whoami"`,
		`--config-locations /etc/ytdlp.conf`,
		`--config-location=/path`,
		`--postprocessor-args "-f raw"`,
		`--plugin-dirs /tmp`,
	}

	for _, c := range deniedCases {
		_, err := ValidateCustomFlags(c)
		if err == nil || !errors.Is(err, ErrBlockedFlag) {
			t.Errorf("expected ErrBlockedFlag for %q, got: %v", c, err)
		}
	}

	allowedCases := []string{
		`--embed-thumbnail`,
		`--write-subs --sub-langs en`,
		`--no-check-certificates`,
	}

	for _, c := range allowedCases {
		tokens, err := ValidateCustomFlags(c)
		if err != nil {
			t.Errorf("expected valid flags for %q, got: %v", c, err)
		}
		if len(tokens) == 0 {
			t.Errorf("expected parsed tokens for %q", c)
		}
	}
}

func TestParseProgressLine(t *testing.T) {
	tests := []struct {
		line        string
		wantPercent float64
		wantSpeed   string
		wantETA     string
		wantStatus  string
		wantItemIdx int
		wantItemTot int
	}{
		{
			line:        "[download]  42.5% of ~  25.00MiB at    4.20MiB/s ETA 00:18",
			wantPercent: 42.5,
			wantSpeed:   "4.20MiB/s",
			wantETA:     "00:18",
			wantStatus:  "downloading",
		},
		{
			line:        "[download] 100.0% of 15.50MiB at 12.00MiB/s ETA 00:00",
			wantPercent: 100.0,
			wantSpeed:   "12.00MiB/s",
			wantETA:     "00:00",
			wantStatus:  "downloading",
		},
		{
			line:        "[Merger] Merging formats into \"Video Output.mp4\"",
			wantPercent: 99.0,
			wantStatus:  "merging",
		},
		{
			line:        "[download] Downloading item 3 of 12",
			wantItemIdx: 3,
			wantItemTot: 12,
		},
	}

	for _, tc := range tests {
		p := ParseProgressLine(tc.line)
		if tc.wantPercent > 0 && p.Percent != tc.wantPercent {
			t.Errorf("percent mismatch for %q: got %f, want %f", tc.line, p.Percent, tc.wantPercent)
		}
		if tc.wantSpeed != "" && p.Speed != tc.wantSpeed {
			t.Errorf("speed mismatch for %q: got %q, want %q", tc.line, p.Speed, tc.wantSpeed)
		}
		if tc.wantETA != "" && p.ETA != tc.wantETA {
			t.Errorf("ETA mismatch for %q: got %q, want %q", tc.line, p.ETA, tc.wantETA)
		}
		if tc.wantStatus != "" && p.Status != tc.wantStatus {
			t.Errorf("status mismatch for %q: got %q, want %q", tc.line, p.Status, tc.wantStatus)
		}
		if tc.wantItemIdx > 0 && (!p.HasPlaylistItem || p.ItemIndex != tc.wantItemIdx || p.ItemTotal != tc.wantItemTot) {
			t.Errorf("playlist item mismatch for %q: got (%d/%d), want (%d/%d)", tc.line, p.ItemIndex, p.ItemTotal, tc.wantItemIdx, tc.wantItemTot)
		}
	}
}

func TestBuildArgs(t *testing.T) {
	spec := &protocol.CanonicalJobSpec{
		JobID:       "test-job-1",
		URL:         "https://example.com/watch?v=123",
		Format:      "mp4",
		Quality:     "1080p",
		OutputDir:   "/tmp/test-output",
		Playlist:    true,
		PlaylistItems: "1-5",
		Subfolder:   true,
		UserAgent:   "TestAgent/1.0",
		Referer:     "https://example.com",
		Origin:      "https://example.com",
		CustomFlags: "--embed-thumbnail",
	}

	args, err := BuildArgs(spec, "/usr/bin", "/tmp/cookies.txt")
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}

	argsStr := strings.Join(args, " ")

	if !strings.Contains(argsStr, "--ffmpeg-location /usr/bin") {
		t.Errorf("missing ffmpeg location: %s", argsStr)
	}
	if !strings.Contains(argsStr, "--cookies /tmp/cookies.txt") {
		t.Errorf("missing cookies: %s", argsStr)
	}
	if !strings.Contains(argsStr, "--user-agent TestAgent/1.0") {
		t.Errorf("missing user-agent: %s", argsStr)
	}
	if !strings.Contains(argsStr, "--yes-playlist") {
		t.Errorf("missing yes-playlist: %s", argsStr)
	}
	if !strings.Contains(argsStr, "--playlist-items 1-5") {
		t.Errorf("missing playlist-items: %s", argsStr)
	}
	if !strings.Contains(argsStr, "--embed-thumbnail") {
		t.Errorf("missing custom flag embed-thumbnail: %s", argsStr)
	}
	if !strings.HasSuffix(argsStr, "-- https://example.com/watch?v=123") {
		t.Errorf("expected ending with '-- URL', got: %s", argsStr)
	}
}
