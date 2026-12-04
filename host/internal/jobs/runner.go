package jobs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"breebly/host/internal/auth"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
)

// findJSRuntime searches for an available JavaScript runtime on the host system.
func findJSRuntime() string {
	for _, name := range []string{"deno", "node", "bun", "quickjs"} {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	if runtime.GOOS == "windows" {
		candidates := []string{
			`C:\Program Files\nodejs\node.exe`,
			`C:\Program Files (x86)\nodejs\node.exe`,
		}
		for _, c := range candidates {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c
			}
		}
	}
	return ""
}

// CloudflareStreamIE rebuilds manifest URLs from the video ID, losing the player host and query.
// Only select the generic manifest reader for direct HLS/DASH URLs, never for player pages.
func cloudflareManifestName(rawURL, sourceType string) string {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	path := strings.ToLower(u.Path)
	if sourceType != "HLS" && sourceType != "DASH" && !strings.HasSuffix(path, ".m3u8") && !strings.HasSuffix(path, ".mpd") {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, domain := range []string{"cloudflarestream.com", "videodelivery.net", "bytehighway.net"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			// Generic often titles every manifest "video". Keep unrelated downloads distinct
			// without putting a signed URL or its query parameters in the filename.
			digest := sha256.Sum256([]byte(host + u.EscapedPath()))
			return fmt.Sprintf("%%(title)s [%x]", digest[:8])
		}
	}
	return ""
}

// BuildArgs constructs the full argument slice for yt-dlp.
func BuildArgs(spec *protocol.CanonicalJobSpec, ffmpegBinDir, cookieFilePath string) ([]string, error) {
	var args []string

	// Basic options
	args = append(args, "--newline", "--progress", "--no-warnings")

	// Enable JavaScript runtime for extractors (e.g. YouTube n-challenge solving)
	if jsRt := findJSRuntime(); jsRt != "" {
		args = append(args, "--js-runtimes", jsRt)
	}
	args = append(args, "--remote-components", "ejs:github")

	// FFmpeg location
	if ffmpegBinDir != "" {
		args = append(args, "--ffmpeg-location", ffmpegBinDir)
	}

	// Cookies
	if cookieFilePath != "" {
		args = append(args, "--cookies", cookieFilePath)
	}

	// Network Headers
	if spec.UserAgent != "" {
		args = append(args, "--user-agent", spec.UserAgent)
	}
	if spec.Referer != "" {
		args = append(args, "--referer", spec.Referer)
	}
	if spec.Origin != "" {
		args = append(args, "--add-header", "Origin:"+spec.Origin)
	}

	// Output Directory and Output Template
	outputDir := spec.OutputDir
	if outputDir == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			outputDir = filepath.Join(home, "Downloads")
		} else {
			outputDir = "."
		}
	} else if strings.HasPrefix(outputDir, "~") {
		home, err := os.UserHomeDir()
		if err == nil {
			outputDir = filepath.Join(home, strings.TrimPrefix(outputDir, "~"))
		}
	}
	absOutputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, fmt.Errorf("invalid output directory: %w", err)
	}

	fileStem := "%(title)s"
	if name := cloudflareManifestName(spec.URL, spec.SourceType); name != "" {
		args = append(args, "--use-extractors", "generic")
		fileStem = name
	}

	// Playlist handling
	if spec.Playlist {
		args = append(args, "--yes-playlist")
		if spec.PlaylistItems != "" {
			args = append(args, "--playlist-items", spec.PlaylistItems)
		}
		if spec.Subfolder {
			template := filepath.Join(absOutputDir, "%(playlist_title)s", "%(playlist_index)02d - "+fileStem+".%(ext)s")
			args = append(args, "-o", template)
		} else {
			template := filepath.Join(absOutputDir, fileStem+".%(ext)s")
			args = append(args, "-o", template)
		}
	} else {
		args = append(args, "--no-playlist")
		template := filepath.Join(absOutputDir, fileStem+".%(ext)s")
		args = append(args, "-o", template)
	}

	// Format presets
	if spec.Format == "mp3" {
		args = append(args, "-x", "--audio-format", "mp3")
		switch spec.Quality {
		case "320":
			args = append(args, "--audio-quality", "320k")
		case "192":
			args = append(args, "--audio-quality", "192k")
		case "128":
			args = append(args, "--audio-quality", "128k")
		default:
			args = append(args, "--audio-quality", "192k")
		}
	} else {
		// Video MP4 preset - use flexible stream selection and mux to mp4 with ffmpeg
		switch spec.Quality {
		case "1080p":
			args = append(args, "-f", "bv*[height<=1080]+ba/b[height<=1080] / bv*+ba/b", "--merge-output-format", "mp4")
		case "720p":
			args = append(args, "-f", "bv*[height<=720]+ba/b[height<=720] / bv*+ba/b", "--merge-output-format", "mp4")
		default: // "best"
			args = append(args, "-f", "bv*+ba/b", "--merge-output-format", "mp4")
		}
	}

	// Custom CLI Flags (validated against denylist)
	if spec.CustomFlags != "" {
		customTokens, err := ValidateCustomFlags(spec.CustomFlags)
		if err != nil {
			return nil, err
		}
		args = append(args, customTokens...)
	}

	// Positional URL separator
	args = append(args, "--", spec.URL)

	return args, nil
}

const (
	// maxOutputLine bounds one line of yt-dlp output; longer lines used to stop the reader and stall the job.
	maxOutputLine = 4 * 1024 * 1024
	// cancelPipeGrace is how long output may keep draining after a cancel before the pipes are closed.
	cancelPipeGrace = 500 * time.Millisecond
	// processKillGrace is how long yt-dlp may take to stop after a polite request before it is killed.
	processKillGrace = 2 * time.Second
)

// outputScanner discards a line that fills the scanner buffer. Keep consuming
// its fragments up to the newline so a verbose child can never block on that pipe.
func outputScanner(pipe io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 64*1024), maxOutputLine)
	skipping := false
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if skipping {
			if end := bytes.IndexByte(data, '\n'); end >= 0 {
				skipping = false
				return end + 1, nil, nil
			}
			return len(data), nil, nil
		}
		advance, token, err := bufio.ScanLines(data, atEOF)
		if advance == 0 && len(data) >= maxOutputLine {
			skipping = true
			return len(data), nil, nil
		}
		return advance, token, err
	})
	return scanner
}

// ExecuteJob runs a single download job with process supervision.
func ExecuteJob(
	ctx context.Context,
	ytdlpPath string,
	ffmpegPath string,
	spec *protocol.CanonicalJobSpec,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	complete, failure := runJob(ctx, ytdlpPath, ffmpegPath, spec, writer, logger)
	// Direct callers historically receive a display fallback if the tool prints no filename.
	if complete != nil && complete.Filename == "" {
		filename := "downloaded_video.mp4"
		if spec.Format == "mp3" {
			filename = "downloaded_audio.mp3"
		}
		event := protocol.NewJobComplete(spec.JobID, complete.OutputDir, filename, nil)
		complete = &event
	}
	publishOutcome(writer, spec.JobID, complete, failure)
	if failure != nil {
		if failure.Code == protocol.ErrCodeCancelled {
			return context.Canceled
		}
		return failure
	}
	return nil
}

// runJob streams progress. Its caller owns the single terminal event.
func runJob(ctx context.Context, ytdlpPath, ffmpegPath string, spec *protocol.CanonicalJobSpec, writer *protocol.Writer, logger *logging.Logger) (*protocol.JobCompleteEvent, *JobError) {
	logger.Info("runner", "Starting job %s for URL: %s", spec.JobID, spec.URL)
	// Ensure output directory exists
	targetDir := spec.OutputDir
	if targetDir == "" {
		home, _ := os.UserHomeDir()
		targetDir = filepath.Join(home, "Downloads")
	} else if strings.HasPrefix(targetDir, "~") {
		home, _ := os.UserHomeDir()
		targetDir = filepath.Join(home, strings.TrimPrefix(targetDir, "~"))
	}
	absTargetDir, err := filepath.Abs(targetDir)
	if err != nil {
		return nil, &JobError{Code: protocol.ErrCodeOutputDirError, Message: fmt.Sprintf("Invalid output dir: %v", err), Cause: err}
	}
	if err := os.MkdirAll(absTargetDir, 0755); err != nil {
		return nil, &JobError{Code: protocol.ErrCodeOutputDirError, Message: fmt.Sprintf("Cannot create output dir: %v", err), Cause: err}
	}

	// Cookie handling with guaranteed cleanup
	var cookieFile string
	if spec.Cookies != "" {
		cookieMgr := auth.NewTempCookieManager(logger)
		fPath, cleanup, err := cookieMgr.WriteTempCookieFile(spec.JobID, spec.Cookies)
		if err != nil {
			// The user asked for their sign-in to be used. Running anonymously instead would quietly
			// produce a different result (a login page, or a wrong-quality file), so stop and say why.
			logger.Error("runner", "Failed to create temp cookie file: %v", err)
			return nil, &JobError{Code: protocol.ErrCodeInternalError, Message: "Could not prepare your sign-in for this download, so it was not started.", Cause: err}
		} else {
			cookieFile = fPath
			defer cleanup()
		}
	}

	var ffmpegDir string
	if ffmpegPath != "" {
		ffmpegDir = filepath.Dir(ffmpegPath)
	}

	args, err := BuildArgs(spec, ffmpegDir, cookieFile)
	if err != nil {
		return nil, &JobError{Code: protocol.ErrCodeInvalidFlags, Message: err.Error(), Cause: err}
	}

	// Execute yt-dlp strictly via exec.CommandContext — NEVER a shell!
	cmd := exec.CommandContext(ctx, ytdlpPath, args...)
	superviseProcess(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, &JobError{Code: protocol.ErrCodeInternalError, Message: "Failed to create stdout pipe", Cause: err}
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, &JobError{Code: protocol.ErrCodeInternalError, Message: "Failed to create stderr pipe", Cause: err}
	}

	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			// Cancelled before yt-dlp even started: report it as a cancellation, as the manager records it.
			return nil, &JobError{Code: protocol.ErrCodeCancelled, Message: "Download cancelled", Cause: context.Canceled}
		}
		return nil, &JobError{Code: protocol.ErrCodeYtdlpError, Message: fmt.Sprintf("Failed to start yt-dlp: %v", err), Cause: err}
	}

	// After a cancel, yt-dlp is killed but a child it started (ffmpeg) can keep the pipes open and leave the
	// readers below blocked. Give them a moment to drain, then close the pipes so ExecuteJob returns.
	stopPipeReaper := context.AfterFunc(ctx, func() {
		time.AfterFunc(cancelPipeGrace, func() {
			stdoutPipe.Close()
			stderrPipe.Close()
		})
	})
	defer stopPipeReaper()

	var detectedFilename string
	detectedDir := absTargetDir
	var lastSpeed string
	var lastETA string
	var lastItemIndex *int
	var lastItemTotal *int

	// Read stderr in background to avoid pipe deadlocks and log diagnostics
	var stderrLines []string
	var stderrDone sync.WaitGroup
	stderrDone.Go(func() {
		scanner := outputScanner(stderrPipe)
		for scanner.Scan() {
			line := scanner.Text()
			stderrLines = append(stderrLines, line)
			logger.Warn("yt-dlp-stderr", "[%s] %s", spec.JobID, line)
		}
	})

	// Read stdout line by line for progress
	scanner := outputScanner(stdoutPipe)
	lastProgressEmit := time.Now()

	for scanner.Scan() {
		line := scanner.Text()
		prog := ParseProgressLine(line)

		if prog.HasFilename && prog.Filename != "" {
			output := prog.Filename
			if !filepath.IsAbs(output) {
				output = filepath.Join(absTargetDir, output)
			}
			detectedFilename, detectedDir = filepath.Base(output), filepath.Dir(output)
		}

		if prog.HasPlaylistItem {
			idx := prog.ItemIndex
			tot := prog.ItemTotal
			lastItemIndex = &idx
			lastItemTotal = &tot
		}

		if prog.HasProgress {
			if prog.Speed != "" {
				lastSpeed = prog.Speed
			}
			if prog.ETA != "" {
				lastETA = prog.ETA
			}

			// Throttle progress events to extension at max ~5 per second
			if time.Since(lastProgressEmit) > 150*time.Millisecond || prog.Percent >= 100.0 {
				emitJobProgress(writer, spec.JobID, prog.Status, prog.Percent, lastSpeed, lastETA, lastItemIndex, lastItemTotal)
				lastProgressEmit = time.Now()
			}
		}
	}

	// Every read from the pipes must finish before Wait closes them: otherwise the tail of stderr (the
	// text ClassifyFailure depends on) can be lost, and stderrLines is read while still being appended to.
	stderrDone.Wait()
	waitErr := cmd.Wait()

	// Check if cancelled
	if ctx.Err() != nil || errors.Is(waitErr, context.Canceled) {
		logger.Info("runner", "Job %s cancelled by user", spec.JobID)
		return nil, &JobError{Code: protocol.ErrCodeCancelled, Message: "Download cancelled", Cause: context.Canceled}
	}

	if waitErr != nil {
		errMsg := "Download failed"
		if len(stderrLines) > 0 {
			errMsg = strings.Join(stderrLines, "\n")
		}
		code, friendly := ClassifyFailure(errMsg)
		logger.Error("runner", "Job %s exited with error: %v (code: %s, details: %s)", spec.JobID, waitErr, code, errMsg)
		return nil, &JobError{Code: code, Message: friendly, Cause: waitErr}
	}

	// Download succeeded!
	complete := protocol.NewJobComplete(spec.JobID, detectedDir, detectedFilename, nil)
	logger.Info("runner", "Job %s successfully completed: %s", spec.JobID, detectedFilename)
	return &complete, nil
}

func publishOutcome(writer *protocol.Writer, jobID string, complete *protocol.JobCompleteEvent, failure *JobError) {
	if failure != nil {
		emitJobError(writer, jobID, failure.Code, failure.Message)
		return
	}
	payload, _ := protocol.MarshalEvent(complete)
	_ = writer.WriteMessage(payload)
}

func emitJobProgress(writer *protocol.Writer, jobID, status string, percent float64, speed, eta string, itemIdx, itemTot *int) {
	if status == "" {
		status = "downloading"
	}
	event := protocol.JobUpdateEvent{
		ProtocolVersion: protocol.CurrentProtocolVersion,
		Event:           "job_update",
		JobID:           jobID,
		Status:          status,
		State:           status,
		Percent:         percent,
		Speed:           speed,
		ETA:             eta,
		ItemIndex:       itemIdx,
		ItemTotal:       itemTot,
		Progress: &protocol.ProgressDetail{
			Percent:   percent,
			Speed:     speed,
			ETA:       eta,
			ItemIndex: itemIdx,
			ItemTotal: itemTot,
		},
	}
	payload, err := protocol.MarshalEvent(event)
	if err == nil {
		_ = writer.WriteMessage(payload)
	}
}

func emitJobError(writer *protocol.Writer, jobID, code, msg string) {
	event := protocol.NewJobError(jobID, code, msg, "")
	payload, err := protocol.MarshalEvent(event)
	if err == nil {
		_ = writer.WriteMessage(payload)
	}
}
