package jobs

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	// Matches: [download]  42.5% of ~  25.00MiB at    4.20MiB/s ETA 00:18
	// or: [download]  10.0% of 100.00MiB at 5.00MiB/s ETA 00:20
	progressRegex = regexp.MustCompile(`(?i)\[download\]\s+([0-9\.]+)%\s+of\s+~?\s*([0-9\.]+[a-z]+|\S+)(?:\s+at\s+([0-9\.]+[a-z]+/s|\S+))?(?:\s+ETA\s+(\S+))?`)

	// Matches: [download] Downloading item 3 of 12
	playlistItemRegex = regexp.MustCompile(`(?i)\[download\]\s+Downloading item\s+(\d+)\s+of\s+(\d+)`)

	// Matches: [download] Destination: /path/to/file.mp4
	destinationRegex = regexp.MustCompile(`(?i)\[(?:download|ExtractAudio)\]\s+Destination:\s+(.+)`)

	// Matches: [Merger] Merging formats into "/path/to/file.mp4"
	mergerRegex = regexp.MustCompile(`(?i)\[Merger\]\s+Merging formats into "([^"]+)"`)

	// Matches: [download] /path/to/file.mp4 has already been downloaded
	alreadyDownloadedRegex = regexp.MustCompile(`(?i)\[download\]\s+(.+)\s+has already been downloaded`)
)

// ParsedProgress captures extracted progress information from a stdout line.
type ParsedProgress struct {
	HasProgress bool
	Percent     float64
	Speed       string
	ETA         string
	Status      string // "downloading", "merging"

	HasPlaylistItem bool
	ItemIndex       int
	ItemTotal       int

	HasFilename bool
	Filename    string
}

// ParseProgressLine parses a single output line from yt-dlp.
func ParseProgressLine(line string) ParsedProgress {
	line = strings.TrimSpace(line)
	var res ParsedProgress

	// 1. Playlist item check
	if m := playlistItemRegex.FindStringSubmatch(line); len(m) >= 3 {
		res.HasPlaylistItem = true
		res.ItemIndex, _ = strconv.Atoi(m[1])
		res.ItemTotal, _ = strconv.Atoi(m[2])
	}

	// 2. Download progress check
	if m := progressRegex.FindStringSubmatch(line); len(m) >= 2 {
		res.HasProgress = true
		res.Status = "downloading"
		if p, err := strconv.ParseFloat(m[1], 64); err == nil {
			res.Percent = math.Max(0, math.Min(100, p))
		}
		if len(m) >= 4 && m[3] != "" {
			res.Speed = m[3]
		}
		if len(m) >= 5 && m[4] != "" {
			res.ETA = m[4]
		}
		return res
	}

	// 3. Merger status
	if m := mergerRegex.FindStringSubmatch(line); len(m) >= 2 {
		res.Status = "merging"
		res.HasProgress = true
		res.Percent = 99.0
		res.HasFilename = true
		res.Filename = m[1]
		return res
	}

	// 4. Destination file
	if m := destinationRegex.FindStringSubmatch(line); len(m) >= 2 {
		res.HasFilename = true
		res.Filename = strings.TrimSpace(m[1])
		return res
	}

	// 5. Already downloaded
	if m := alreadyDownloadedRegex.FindStringSubmatch(line); len(m) >= 2 {
		res.HasFilename = true
		res.Filename = strings.TrimSpace(m[1])
		res.HasProgress = true
		res.Percent = 100.0
		return res
	}

	return res
}
