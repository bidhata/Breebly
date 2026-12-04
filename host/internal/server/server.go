package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"breebly/host/internal/engine"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
)

// Server handles the Native Messaging stdio request-response loop.
type Server struct {
	reader     *protocol.Reader
	writer     *protocol.Writer
	logger     *logging.Logger
	jobHandler JobHandler
}

// JobHandler delegates execution of start, cancel, and status actions.
type JobHandler interface {
	HandleStart(ctx context.Context, req *protocol.StartRequest, w *protocol.Writer, l *logging.Logger) error
	HandleCancel(ctx context.Context, jobID string, w *protocol.Writer, l *logging.Logger) error
	HandleListJobs(ctx context.Context, req *protocol.ListJobsRequest, w *protocol.Writer, l *logging.Logger) error
	HandleSetConcurrency(ctx context.Context, limit int, w *protocol.Writer, l *logging.Logger) error
	HandleForgetHistory(ctx context.Context, w *protocol.Writer, l *logging.Logger) error
}

// NewServer initializes a Server instance.
func NewServer(r io.Reader, w io.Writer, l *logging.Logger, jh JobHandler) *Server {
	return &Server{
		reader:     protocol.NewReader(r, 0),
		writer:     protocol.NewWriter(w, 0),
		logger:     l,
		jobHandler: jh,
	}
}

// Run executes the Native Messaging loop until stdin reaches EOF or context is cancelled.
func (s *Server) Run(ctx context.Context) error {
	s.logger.Info("server", "Native Messaging host started (PID: %d, OS: %s, Arch: %s)", os.Getpid(), runtime.GOOS, runtime.GOARCH)

	for {
		select {
		case <-ctx.Done():
			s.logger.Info("server", "Context cancelled, exiting loop")
			return ctx.Err()
		default:
		}

		msgBytes, err := s.reader.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, protocol.ErrPrematureEOF) {
				s.logger.Info("server", "Native messaging port closed by browser (EOF). Exiting cleanly.")
				return nil
			}
			s.logger.Error("server", "Read error: %v", err)
			return err
		}

		if err := s.dispatch(ctx, msgBytes); err != nil {
			s.logger.Error("server", "Dispatch error: %v", err)
		}
	}
}

func (s *Server) dispatch(ctx context.Context, raw []byte) error {
	var rawReq protocol.RawRequest
	if err := json.Unmarshal(raw, &rawReq); err != nil {
		s.logger.Error("server", "Failed to parse JSON request: %v", err)
		errEvent := protocol.NewProtocolError("", protocol.ErrCodeInvalidRequest, "Malformed JSON payload")
		return s.sendEvent(errEvent)
	}

	s.logger.Info("server", "Received action: %q (req_id: %q)", rawReq.Action, rawReq.RequestID)

	switch rawReq.Action {
	case "hello":
		var helloReq protocol.HelloRequest
		if err := json.Unmarshal(raw, &helloReq); err != nil {
			return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid hello payload"))
		}
		s.logger.Info("server", "Extension handshake from %s %s (browser: %s)",
			helloReq.Extension.Name, helloReq.Extension.Version, helloReq.Extension.Browser)

		engineStatus := engine.DetectEngineStatus(ctx)
		resp := protocol.NewHelloResult(rawReq.RequestID, engineStatus)
		return s.sendEvent(resp)

	case "get_engine_status":
		engineStatus := engine.DetectEngineStatus(ctx)
		resp := map[string]any{
			"protocol_version": protocol.CurrentProtocolVersion,
			"request_id":       rawReq.RequestID,
			"event":            "engine_status",
			"engine":           engineStatus,
		}
		return s.sendEvent(resp)

	case "open_folder":
		var openReq protocol.OpenFolderRequest
		if err := json.Unmarshal(raw, &openReq); err != nil {
			return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid open_folder payload"))
		}
		return s.handleOpenFolder(openReq)

	case "pick_folder":
		var pickReq protocol.PickFolderRequest
		if err := json.Unmarshal(raw, &pickReq); err != nil {
			return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid pick_folder payload"))
		}
		return s.handlePickFolder(ctx, pickReq)

	case "get_default_dirs":
		return s.handleGetDefaultDirs(rawReq.RequestID)

	case "start":
		if s.jobHandler != nil {
			var startReq protocol.StartRequest
			if err := json.Unmarshal(raw, &startReq); err != nil {
				return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid start payload"))
			}
			return s.jobHandler.HandleStart(ctx, &startReq, s.writer, s.logger)
		}
		// Fallback if no job handler registered yet
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInternalError, "Job handler not configured"))

	case "cancel":
		if s.jobHandler != nil {
			var cancelReq protocol.CancelRequest
			if err := json.Unmarshal(raw, &cancelReq); err != nil {
				return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid cancel payload"))
			}
			return s.jobHandler.HandleCancel(ctx, cancelReq.JobID, s.writer, s.logger)
		}
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInternalError, "Job handler not configured"))

	case "list_jobs":
		if s.jobHandler != nil {
			var listReq protocol.ListJobsRequest
			if err := json.Unmarshal(raw, &listReq); err != nil {
				return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid list_jobs payload"))
			}
			return s.jobHandler.HandleListJobs(ctx, &listReq, s.writer, s.logger)
		}
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInternalError, "Job handler not configured"))

	case "set_concurrency":
		if s.jobHandler != nil {
			var concReq protocol.SetConcurrencyRequest
			if err := json.Unmarshal(raw, &concReq); err != nil {
				return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, "Invalid set_concurrency payload"))
			}
			return s.jobHandler.HandleSetConcurrency(ctx, concReq.Limit, s.writer, s.logger)
		}
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInternalError, "Job handler not configured"))

	case "forget_history":
		if s.jobHandler != nil {
			return s.jobHandler.HandleForgetHistory(ctx, s.writer, s.logger)
		}
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInternalError, "Job handler not configured"))

	default:
		s.logger.Warn("server", "Unknown action requested: %q", rawReq.Action)
		return s.sendEvent(protocol.NewProtocolError(rawReq.RequestID, protocol.ErrCodeInvalidRequest, fmt.Sprintf("Unknown action: %s", rawReq.Action)))
	}
}

func (s *Server) handleOpenFolder(req protocol.OpenFolderRequest) error {
	folderPath := strings.TrimSpace(req.Path)
	if folderPath == "" {
		return s.sendOpenFolderResult(req.RequestID, false, folderPath, "Path cannot be empty")
	}

	// Expand leading ~
	if strings.HasPrefix(folderPath, "~") {
		home, err := os.UserHomeDir()
		if err == nil {
			folderPath = filepath.Join(home, strings.TrimPrefix(folderPath, "~"))
		}
	}

	absPath, err := filepath.Abs(folderPath)
	if err != nil {
		return s.sendOpenFolderResult(req.RequestID, false, folderPath, fmt.Sprintf("Invalid path: %v", err))
	}

	fi, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return s.sendOpenFolderResult(req.RequestID, false, absPath, "Folder does not exist")
		}
		return s.sendOpenFolderResult(req.RequestID, false, absPath, err.Error())
	}

	if !fi.IsDir() {
		return s.sendOpenFolderResult(req.RequestID, false, absPath, "Specified path is not a directory")
	}

	// Launch OS file manager without shell
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", absPath)
	case "darwin":
		cmd = exec.Command("open", absPath)
	default:
		cmd = exec.Command("xdg-open", absPath)
	}

	if err := cmd.Start(); err != nil {
		s.logger.Error("server", "Failed to launch file manager: %v", err)
		return s.sendOpenFolderResult(req.RequestID, false, absPath, fmt.Sprintf("Failed to launch file manager: %v", err))
	}

	// A successful Start needs a Wait to release process resources, even for a GUI launcher.
	go cmd.Wait()
	return s.sendOpenFolderResult(req.RequestID, true, absPath, "")
}

func (s *Server) sendOpenFolderResult(reqID string, ok bool, path, errMsg string) error {
	var errPtr *string
	if errMsg != "" {
		errPtr = &errMsg
	}
	event := protocol.OpenFolderResultEvent{
		ProtocolVersion: protocol.CurrentProtocolVersion,
		RequestID:       reqID,
		Event:           "open_folder_result",
		OK:              ok,
		Path:            path,
		Error:           errPtr,
	}
	return s.sendEvent(event)
}

func (s *Server) handlePickFolder(ctx context.Context, req protocol.PickFolderRequest) error {
	s.logger.Info("server", "Displaying native folder picker dialog (title: %q)", req.Title)

	path, cancelled, err := PickFolder(ctx, req.Title, req.InitialPath)
	var errPtr *string
	if err != nil {
		errMsg := err.Error()
		errPtr = &errMsg
	}

	event := protocol.PickFolderResultEvent{
		ProtocolVersion: protocol.CurrentProtocolVersion,
		RequestID:       req.RequestID,
		Event:           "pick_folder_result",
		OK:              err == nil && !cancelled && path != "",
		Path:            path,
		Cancelled:       cancelled,
		Error:           errPtr,
	}

	if event.OK {
		s.logger.Info("server", "Folder picker selected: %s", path)
	} else if cancelled {
		s.logger.Info("server", "Folder picker cancelled by user")
	} else if err != nil {
		s.logger.Error("server", "Folder picker error: %v", err)
	}

	return s.sendEvent(event)
}

func (s *Server) handleGetDefaultDirs(requestID string) error {
	dirs := GetStandardDirectories()
	event := protocol.GetDefaultDirsResultEvent{
		ProtocolVersion: protocol.CurrentProtocolVersion,
		RequestID:       requestID,
		Event:           "get_default_dirs_result",
		OK:              true,
		Directories:     dirs,
	}
	return s.sendEvent(event)
}

func (s *Server) sendEvent(v any) error {
	payload, err := protocol.MarshalEvent(v)
	if err != nil {
		return err
	}
	return s.writer.WriteMessage(payload)
}
