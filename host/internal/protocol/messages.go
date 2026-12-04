package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	CurrentProtocolVersion = 1
	HostVersion            = "1.0.2"
)

// Standard Error Codes (per Section 13 of Spec)
const (
	ErrCodeInvalidRequest     = "INVALID_REQUEST"
	ErrCodeInvalidFlags       = "INVALID_FLAGS"
	ErrCodeMediaSourceNeeded  = "MEDIA_SOURCE_NEEDED"
	ErrCodeAuthRequired       = "AUTH_REQUIRED"
	ErrCodeDRMProtected       = "DRM_OR_PROTECTED_MEDIA"
	ErrCodeEngineMissing      = "ENGINE_MISSING"
	ErrCodeEngineVerifyFail   = "ENGINE_VERIFY_FAILED"
	ErrCodeOutputDirError     = "OUTPUT_DIR_ERROR"
	ErrCodeCancelled          = "CANCELLED"
	ErrCodeInterrupted        = "INTERRUPTED"
	ErrCodeYtdlpError         = "YTDLP_ERROR"
	ErrCodeBootstrapError     = "BOOTSTRAP_ERROR"
	ErrCodeInternalError      = "INTERNAL_ERROR"
)

// RawRequest inspects the action without full unmarshaling.
type RawRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"`
}

// ExtensionInfo identifies the calling browser extension.
type ExtensionInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Browser string `json:"browser,omitempty"` // "chrome", "firefox", "edge"
}

// HelloRequest represents the handshake request.
type HelloRequest struct {
	ProtocolVersion int           `json:"protocol_version"`
	RequestID       string        `json:"request_id,omitempty"`
	Action          string        `json:"action"`
	Extension       ExtensionInfo `json:"extension,omitempty"`
}

// EngineComponentStatus represents the status of yt-dlp or ffmpeg.
type EngineComponentStatus struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Path      string `json:"path,omitempty"`
}

// EngineStatus describes both engines.
type EngineStatus struct {
	Ytdlp  EngineComponentStatus `json:"ytdlp"`
	FFmpeg EngineComponentStatus `json:"ffmpeg"`
}

// HelloResultEvent is the response to a hello request.
type HelloResultEvent struct {
	ProtocolVersion    int          `json:"protocol_version"`
	RequestID          string       `json:"request_id,omitempty"`
	Event              string       `json:"event"` // "hello_result"
	HostVersion        string       `json:"host_version"`
	Capabilities       []string     `json:"capabilities"`
	Engine             EngineStatus `json:"engine"`
	DefaultDownloadDir string       `json:"default_download_dir,omitempty"`
}

// JobSource represents the media source.
type JobSource struct {
	Type  string `json:"type"` // "page", "stream", "dom"
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// JobFormat describes requested format.
type JobFormat struct {
	Kind                string `json:"kind,omitempty"`                 // "video", "audio"
	ContainerPreference string `json:"container_preference,omitempty"` // "mp4", "mp3"
	Quality             string `json:"quality,omitempty"`              // "best", "1080p", "720p", "320", "192", "128"
}

// JobPlaylist describes playlist options.
type JobPlaylist struct {
	Enabled   bool    `json:"enabled"`
	Items     *string `json:"items,omitempty"`
	Subfolder bool    `json:"subfolder"`
}

// JobOutput describes destination folder.
type JobOutput struct {
	Directory string `json:"directory"`
}

// JobOptions describes download options.
type JobOptions struct {
	WriteSubtitles   bool    `json:"write_subtitles,omitempty"`
	SubtitleLanguage *string `json:"subtitle_language,omitempty"`
	EmbedThumbnail   bool    `json:"embed_thumbnail,omitempty"`
	EmbedMetadata    bool    `json:"embed_metadata,omitempty"`
	CustomFlags      *string `json:"custom_flags,omitempty"`
}

// JobAuth describes authentication parameters.
type JobAuth struct {
	Mode                string  `json:"mode,omitempty"` // "browser_cookies", "cookie_file", "none"
	CredentialReference *string `json:"credential_reference,omitempty"`
	CookiesNetscape     *string `json:"cookies_netscape,omitempty"`
}

// JobMediaContext contains network request headers.
type JobMediaContext struct {
	UserAgent *string `json:"user_agent,omitempty"`
	Referer   *string `json:"referer,omitempty"`
	Origin    *string `json:"origin,omitempty"`
}

// CanonicalJobSpec is the normalized internal specification for a download job.
type CanonicalJobSpec struct {
	JobID        string
	URL          string
	SourceType   string
	Title        string
	Format       string // "mp4" or "mp3"
	Quality      string // "best", "1080p", "720p", "320", "192", "128"
	OutputDir    string
	Playlist     bool
	PlaylistItems string
	Subfolder    bool
	Cookies      string
	UserAgent    string
	Referer      string
	Origin       string
	CustomFlags  string
}

// StartRequest encapsulates both Spec 2.0 nested structure and Spec 1.0 flat structure.
type StartRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"`

	// Flat fields (Spec 1.0 compatibility)
	JobID             string  `json:"job_id,omitempty"`
	URL               string  `json:"url,omitempty"`
	SourceType        string  `json:"source_type,omitempty"`
	Title             string  `json:"title,omitempty"`
	Format            string  `json:"format,omitempty"`
	Quality           string  `json:"quality,omitempty"`
	OutputDir         string  `json:"output_dir,omitempty"`
	Playlist          bool    `json:"playlist,omitempty"`
	PlaylistItems     *string `json:"playlist_items,omitempty"`
	PlaylistSubfolder bool    `json:"playlist_subfolder,omitempty"`
	Cookies           *string `json:"cookies,omitempty"`
	UserAgent         *string `json:"user_agent,omitempty"`
	Referer           *string `json:"referer,omitempty"`
	Origin            *string `json:"origin,omitempty"`
	CustomFlags       *string `json:"custom_flags,omitempty"`

	// Nested fields (Spec 2.0)
	Job *struct {
		JobID         string           `json:"job_id"`
		Source        JobSource        `json:"source"`
		Format        JobFormat        `json:"format"`
		Playlist      JobPlaylist      `json:"playlist"`
		Output        JobOutput        `json:"output"`
		Options       JobOptions       `json:"options"`
		Authentication JobAuth          `json:"authentication"`
		MediaContext  JobMediaContext  `json:"media_context"`
	} `json:"job,omitempty"`
}

// Normalize converts either flat or nested StartRequest into CanonicalJobSpec.
func (r *StartRequest) Normalize() (*CanonicalJobSpec, error) {
	spec := &CanonicalJobSpec{
		Format:    "mp4",
		Quality:   "best",
		Subfolder: true,
	}

	if r.Job != nil {
		j := r.Job
		spec.JobID = strings.TrimSpace(j.JobID)
		spec.URL = strings.TrimSpace(j.Source.URL)
		spec.SourceType = j.Source.Type
		spec.Title = strings.TrimSpace(j.Source.Title)
		if j.Format.ContainerPreference != "" {
			spec.Format = strings.ToLower(j.Format.ContainerPreference)
		} else if j.Format.Kind == "audio" {
			spec.Format = "mp3"
		}
		if j.Format.Quality != "" {
			spec.Quality = strings.ToLower(j.Format.Quality)
		}
		spec.OutputDir = strings.TrimSpace(j.Output.Directory)
		spec.Playlist = j.Playlist.Enabled
		if j.Playlist.Items != nil {
			spec.PlaylistItems = strings.TrimSpace(*j.Playlist.Items)
		}
		spec.Subfolder = j.Playlist.Subfolder
		if j.Authentication.CookiesNetscape != nil {
			spec.Cookies = *j.Authentication.CookiesNetscape
		}
		if j.MediaContext.UserAgent != nil {
			spec.UserAgent = strings.TrimSpace(*j.MediaContext.UserAgent)
		}
		if j.MediaContext.Referer != nil {
			spec.Referer = strings.TrimSpace(*j.MediaContext.Referer)
		}
		if j.MediaContext.Origin != nil {
			spec.Origin = strings.TrimSpace(*j.MediaContext.Origin)
		}
		if j.Options.CustomFlags != nil {
			spec.CustomFlags = strings.TrimSpace(*j.Options.CustomFlags)
		}
	} else {
		// Use flat fields
		spec.JobID = strings.TrimSpace(r.JobID)
		spec.URL = strings.TrimSpace(r.URL)
		spec.SourceType = r.SourceType
		spec.Title = strings.TrimSpace(r.Title)
		if r.Format != "" {
			spec.Format = strings.ToLower(r.Format)
		}
		if r.Quality != "" {
			spec.Quality = strings.ToLower(r.Quality)
		}
		spec.OutputDir = strings.TrimSpace(r.OutputDir)
		spec.Playlist = r.Playlist
		if r.PlaylistItems != nil {
			spec.PlaylistItems = strings.TrimSpace(*r.PlaylistItems)
		}
		spec.Subfolder = r.PlaylistSubfolder
		if r.Cookies != nil {
			spec.Cookies = *r.Cookies
		}
		if r.UserAgent != nil {
			spec.UserAgent = strings.TrimSpace(*r.UserAgent)
		}
		if r.Referer != nil {
			spec.Referer = strings.TrimSpace(*r.Referer)
		}
		if r.Origin != nil {
			spec.Origin = strings.TrimSpace(*r.Origin)
		}
		if r.CustomFlags != nil {
			spec.CustomFlags = strings.TrimSpace(*r.CustomFlags)
		}
	}

	if spec.JobID == "" {
		return nil, errors.New("job_id is required")
	}
	if spec.URL == "" {
		return nil, errors.New("url is required")
	}
	if err := ValidateURL(spec.URL); err != nil {
		return nil, err
	}

	return spec, nil
}

// ValidateURL checks that the URL begins strictly with http:// or https://.
func ValidateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("URL scheme must be http or https, got %q", scheme)
	}
	if u.Host == "" {
		return errors.New("URL missing host")
	}
	return nil
}

// CancelRequest represents a cancellation request.
type CancelRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "cancel"
	JobID           string `json:"job_id"`
}

// OpenFolderRequest represents a request to reveal/open a directory in the OS file manager.
type OpenFolderRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "open_folder"
	Path            string `json:"path"`
}

// PickFolderRequest asks the host to open a native OS folder selection dialog.
type PickFolderRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "pick_folder"
	Title           string `json:"title,omitempty"`
	InitialPath     string `json:"initial_path,omitempty"`
}

// GetDefaultDirsRequest requests standard user folders (downloads, desktop, videos).
type GetDefaultDirsRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "get_default_dirs"
}

// ListJobsRequest asks for active and historical jobs.
type ListJobsRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "list_jobs"
	IncludeHistory  bool   `json:"include_history,omitempty"`
	HistoryLimit    int    `json:"history_limit,omitempty"`
}

// SetConcurrencyRequest updates scheduler concurrency limit.
type SetConcurrencyRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Action          string `json:"action"` // "set_concurrency"
	Limit           int    `json:"limit"`
}

// Events emitted by the Host

// JobAcceptedEvent is sent immediately when a start request passes validation.
type JobAcceptedEvent struct {
	ProtocolVersion int    `json:"protocol_version"`
	Event           string `json:"event"` // "job_accepted"
	JobID           string `json:"job_id"`
	State           string `json:"state"` // "accepted"
}

// ProgressDetail provides structured progress indicators.
type ProgressDetail struct {
	Percent              float64  `json:"percent"`
	Speed                string   `json:"speed,omitempty"`
	SpeedBytesPerSecond  *int64   `json:"speed_bytes_per_second,omitempty"`
	ETA                  string   `json:"eta,omitempty"`
	ETASeconds           *int64   `json:"eta_seconds,omitempty"`
	ItemIndex            *int     `json:"item_index,omitempty"`
	ItemTotal            *int     `json:"item_total,omitempty"`
}

// JobUpdateEvent emits progress or state changes.
// It supports both Spec 1.0 (flat progress fields) and Spec 2.0 (nested progress object).
type JobUpdateEvent struct {
	ProtocolVersion int             `json:"protocol_version"`
	Event           string          `json:"event"` // "job_update" or "progress"
	JobID           string          `json:"job_id"`
	Status          string          `json:"status,omitempty"` // "downloading", "merging"
	State           string          `json:"state,omitempty"`  // "downloading", "merging"
	Percent         float64         `json:"percent"`
	Speed           string          `json:"speed,omitempty"`
	ETA             string          `json:"eta,omitempty"`
	ItemIndex       *int            `json:"item_index,omitempty"`
	ItemTotal       *int            `json:"item_total,omitempty"`
	Progress        *ProgressDetail `json:"progress,omitempty"`
}

// CompletedFileInfo lists files created by a job.
type CompletedFileInfo struct {
	Filename string `json:"filename"`
	Path     string `json:"path"`
}

// JobSummary aggregates item outcomes.
type JobSummary struct {
	TotalItems int `json:"total_items"`
	Succeeded  int `json:"succeeded"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
}

// JobCompleteEvent signals successful finish of a download.
type JobCompleteEvent struct {
	ProtocolVersion int                 `json:"protocol_version"`
	Event           string              `json:"event"` // "job_complete" or "complete"
	JobID           string              `json:"job_id"`
	State           string              `json:"state"` // "completed"
	OutputDir       string              `json:"output_dir"`
	Filename        string              `json:"filename,omitempty"`
	Summary         JobSummary          `json:"summary"`
	Files           []CompletedFileInfo `json:"files,omitempty"`
	CompletedAt     string              `json:"completed_at"`
	Timestamp       string              `json:"timestamp,omitempty"`
}

// JobErrorEvent signals failure or cancellation.
type JobErrorEvent struct {
	ProtocolVersion int    `json:"protocol_version"`
	Event           string `json:"event"` // "job_error" or "error"
	JobID           string `json:"job_id,omitempty"`
	State           string `json:"state"` // "failed" or "cancelled"
	Code            string `json:"code"`
	Message         string `json:"message"`
	DiagnosticID    string `json:"diagnostic_id,omitempty"`
}

// BootstrapEvent reports automatic downloading/extraction of yt-dlp or ffmpeg.
type BootstrapEvent struct {
	ProtocolVersion int     `json:"protocol_version"`
	Event           string  `json:"event"` // "bootstrap" or "bootstrap_progress"
	Component       string  `json:"component"` // "yt-dlp" or "ffmpeg"
	Status          string  `json:"status"`    // "downloading", "extracting", "ready", "error"
	Percent         float64 `json:"percent"`
	Message         string  `json:"message"`
}

// OpenFolderResultEvent reports the outcome of opening a directory.
type OpenFolderResultEvent struct {
	ProtocolVersion int     `json:"protocol_version"`
	RequestID       string  `json:"request_id,omitempty"`
	Event           string  `json:"event"` // "open_folder_result"
	OK              bool    `json:"ok"`
	Path            string  `json:"path"`
	Error           *string `json:"error,omitempty"`
}

// PickFolderResultEvent reports the outcome of the native folder picker.
type PickFolderResultEvent struct {
	ProtocolVersion int     `json:"protocol_version"`
	RequestID       string  `json:"request_id,omitempty"`
	Event           string  `json:"event"` // "pick_folder_result"
	OK              bool    `json:"ok"`
	Path            string  `json:"path,omitempty"`
	Cancelled       bool    `json:"cancelled,omitempty"`
	Error           *string `json:"error,omitempty"`
}

// GetDefaultDirsResultEvent provides resolved absolute paths to standard user folders.
type GetDefaultDirsResultEvent struct {
	ProtocolVersion int               `json:"protocol_version"`
	RequestID       string            `json:"request_id,omitempty"`
	Event           string            `json:"event"` // "get_default_dirs_result"
	OK              bool              `json:"ok"`
	Directories     map[string]string `json:"directories"`
}

// ProtocolErrorEvent reports unknown actions or malformed payloads.
type ProtocolErrorEvent struct {
	ProtocolVersion int    `json:"protocol_version"`
	RequestID       string `json:"request_id,omitempty"`
	Event           string `json:"event"` // "protocol_error"
	Code            string `json:"code"`
	Message         string `json:"message"`
}

// MarshalEvent marshals any event to JSON bytes.
func MarshalEvent(v any) ([]byte, error) {
	return json.Marshal(v)
}

// NewHelloResult creates a standard hello handshake response.
func NewHelloResult(reqID string, engine EngineStatus) HelloResultEvent {
	defaultDir := ""
	if home, err := os.UserHomeDir(); err == nil {
		defaultDir = filepath.Join(home, "Downloads")
	}

	return HelloResultEvent{
		ProtocolVersion: CurrentProtocolVersion,
		RequestID:       reqID,
		Event:           "hello_result",
		HostVersion:     HostVersion,
		Capabilities: []string{
			"queue",
			"cancel",
			"history",
			"playlist",
			"progress",
			"open_folder",
			"pick_folder",
			"bootstrap",
		},
		Engine:             engine,
		DefaultDownloadDir: defaultDir,
	}
}

// NewProtocolError constructs a protocol error event.
func NewProtocolError(reqID, code, msg string) ProtocolErrorEvent {
	return ProtocolErrorEvent{
		ProtocolVersion: CurrentProtocolVersion,
		RequestID:       reqID,
		Event:           "protocol_error",
		Code:            code,
		Message:         msg,
	}
}

// NewJobError constructs a job error event.
func NewJobError(jobID, code, msg, diagID string) JobErrorEvent {
	state := "failed"
	if code == ErrCodeCancelled {
		state = "cancelled"
	}
	return JobErrorEvent{
		ProtocolVersion: CurrentProtocolVersion,
		Event:           "job_error",
		JobID:           jobID,
		State:           state,
		Code:            code,
		Message:         msg,
		DiagnosticID:    diagID,
	}
}

// NewJobComplete constructs a job completion event.
func NewJobComplete(jobID, outputDir, filename string, files []CompletedFileInfo) JobCompleteEvent {
	now := time.Now().UTC().Format(time.RFC3339)
	if len(files) == 0 && filename != "" {
		files = []CompletedFileInfo{{Filename: filename, Path: outputDir + "/" + filename}}
	}
	return JobCompleteEvent{
		ProtocolVersion: CurrentProtocolVersion,
		Event:           "job_complete",
		JobID:           jobID,
		State:           "completed",
		OutputDir:       outputDir,
		Filename:        filename,
		Summary: JobSummary{
			TotalItems: len(files),
			Succeeded:  len(files),
			Failed:     0,
			Skipped:    0,
		},
		Files:       files,
		CompletedAt: now,
		Timestamp:   now,
	}
}
