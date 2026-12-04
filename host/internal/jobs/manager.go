package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"breebly/host/internal/engine"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
	"breebly/host/internal/storage"
)

// Manager controls the concurrency, execution, and persistent lifecycle of download jobs.
type Manager struct {
	mu          sync.Mutex
	concurrency int

	// Active running jobs
	activeCancels map[string]context.CancelFunc
	runningCount  int

	// Queued jobs
	queue []*protocol.CanonicalJobSpec

	// Persistent Store
	store   *storage.StateStore
	history []*storage.PersistedJob

	// Engine paths cache (guarded by mu)
	ytdlpPath  string
	ffmpegPath string

	// ensure installs yt-dlp and ffmpeg when they are missing. It is a field so tests can replace it.
	ensure func(ctx context.Context, onProgress engine.ProgressCallback) (ytdlp, ffmpeg string, err error)

	// pending holds jobs that were accepted while the engines were still being installed; the value is
	// true once the user cancelled them. Guarded by mu.
	pending map[string]bool
}

// NewManager creates a Job Manager with the specified StateStore.
func NewManager(store *storage.StateStore) *Manager {
	mgr := &Manager{
		concurrency:   1,
		activeCancels: make(map[string]context.CancelFunc),
		ensure:        engine.EnsureEngines,
		pending:       make(map[string]bool),
		queue:         make([]*protocol.CanonicalJobSpec, 0),
		history:       make([]*storage.PersistedJob, 0),
		store:         store,
	}

	if store != nil {
		// Recover interrupted jobs from previous sessions
		if recovered, err := store.RecoverInterrupted(); err == nil {
			mgr.history = recovered
		} else if all, err := store.LoadAll(); err == nil {
			mgr.history = all
		}
	}

	return mgr
}

// HandleStart validates, accepts, enqueues, and persists a download job.
func (m *Manager) HandleStart(
	ctx context.Context,
	req *protocol.StartRequest,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	spec, err := req.Normalize()
	if err != nil {
		logger.Error("manager", "Start request normalization failed: %v", err)
		emitJobError(writer, req.JobID, protocol.ErrCodeInvalidRequest, err.Error())
		return err
	}

	// A job id names exactly one live job. Starting a second one under the same id would overwrite its
	// cancel handle (making the first run impossible to cancel) and produce two terminal events for one id.
	// The refusal is a protocol_error, not a job_error: a job_error carrying this id would tell the browser
	// that the original, still-running job had failed.
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isLiveLocked(spec.JobID) {
		logger.Warn("manager", "Rejected start: job id %q is already running or queued", spec.JobID)
		if payload, err := protocol.MarshalEvent(protocol.NewProtocolError(req.RequestID, protocol.ErrCodeInvalidRequest,
			"A job with this id is already running or queued")); err == nil {
			_ = writer.WriteMessage(payload)
		}
		return fmt.Errorf("duplicate job id %q", spec.JobID)
	}

	// Persist initial state
	pJob := &storage.PersistedJob{
		JobID:     spec.JobID,
		URL:       spec.URL,
		Title:     spec.Title,
		Format:    spec.Format,
		Quality:   spec.Quality,
		OutputDir: spec.OutputDir,
		State:     "accepted",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if m.store != nil {
		if err := m.store.BeginJob(pJob); err != nil {
			if errors.Is(err, storage.ErrJobActive) {
				payload, _ := protocol.MarshalEvent(protocol.NewProtocolError(req.RequestID, protocol.ErrCodeInvalidRequest, err.Error()))
				_ = writer.WriteMessage(payload)
			} else {
				emitJobError(writer, spec.JobID, protocol.ErrCodeInternalError, "Could not save this job")
			}
			return err
		}
	}
	m.rememberJobLocked(pJob)

	// 1. Immediate acceptance response
	acceptEv := protocol.JobAcceptedEvent{
		ProtocolVersion: protocol.CurrentProtocolVersion,
		Event:           "job_accepted",
		JobID:           spec.JobID,
		State:           "accepted",
	}
	payload, _ := protocol.MarshalEvent(acceptEv)
	_ = writer.WriteMessage(payload)

	// 2. Make sure the engines (yt-dlp, ffmpeg) are installed. A first run can download 100+ MB, so that
	// happens in the background: the message loop must stay free to read cancels and other requests.
	if m.ytdlpPath != "" {
		m.enqueueLocked(spec, pJob, writer, logger)
		return nil
	}
	m.pending[spec.JobID] = false
	go m.bootstrapThenEnqueue(ctx, spec, pJob, writer, logger)
	return nil
}

// bootstrapThenEnqueue installs the engines, then queues the job unless it was cancelled meanwhile.
func (m *Manager) bootstrapThenEnqueue(ctx context.Context, spec *protocol.CanonicalJobSpec, pJob *storage.PersistedJob, writer *protocol.Writer, logger *logging.Logger) {
	ytdlp, ffmpeg, err := m.ensure(ctx, func(ev protocol.BootstrapEvent) {
		if payload, mErr := protocol.MarshalEvent(ev); mErr == nil {
			_ = writer.WriteMessage(payload)
		}
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	cancelled := m.pending[spec.JobID]
	delete(m.pending, spec.JobID)
	if err == nil && m.ytdlpPath == "" {
		m.ytdlpPath = ytdlp
	}
	if err == nil && ffmpeg != "" {
		m.ffmpegPath = ffmpeg
	}

	if cancelled {
		return // HandleCancel already told the browser and recorded it
	}
	if err != nil {
		logger.Error("manager", "Engine bootstrap failed: %v", err)
		code := engine.ErrorCode(err)
		pJob.State = "failed"
		pJob.ErrorCode = code
		pJob.ErrorMessage = err.Error()
		pJob.UpdatedAt = time.Now().UTC()
		m.saveJobLocked(pJob)
		emitJobError(writer, spec.JobID, code, fmt.Sprintf("Failed to set up the download tools: %v", err))
		return
	}
	m.enqueueLocked(spec, pJob, writer, logger)
}

// enqueueLocked starts the job if a slot is free, otherwise queues it.
func (m *Manager) enqueueLocked(spec *protocol.CanonicalJobSpec, pJob *storage.PersistedJob, writer *protocol.Writer, logger *logging.Logger) {
	pJob.State = "queued"
	pJob.UpdatedAt = time.Now().UTC()
	m.saveJobLocked(pJob)

	if m.runningCount < m.concurrency {
		m.startJobLocked(spec, pJob, writer, logger)
	} else {
		m.queue = append(m.queue, spec)
		logger.Info("manager", "Job %s added to queue (queue size: %d)", spec.JobID, len(m.queue))
	}

}

// isLiveLocked reports whether a job with this id is running or waiting in the queue. Caller holds m.mu.
func (m *Manager) isLiveLocked(jobID string) bool {
	if _, running := m.activeCancels[jobID]; running {
		return true
	}
	if _, booting := m.pending[jobID]; booting {
		return true
	}
	for _, q := range m.queue {
		if q.JobID == jobID {
			return true
		}
	}
	return false
}

func (m *Manager) startJobLocked(
	spec *protocol.CanonicalJobSpec,
	pJob *storage.PersistedJob,
	writer *protocol.Writer,
	logger *logging.Logger,
) {
	m.runningCount++
	ytdlpPath, ffmpegPath := m.ytdlpPath, m.ffmpegPath
	if ffmpegPath == "" { // the user may have installed ffmpeg since the engines were checked
		if p, ok := engine.FindBinary("ffmpeg"); ok {
			m.ffmpegPath, ffmpegPath = p, p
		}
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	m.activeCancels[spec.JobID] = cancel

	pJob.State = "downloading"
	pJob.UpdatedAt = time.Now().UTC()
	m.saveJobLocked(pJob)

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.activeCancels, spec.JobID)
			m.runningCount--

			// Dispatch next job in queue if any
			if len(m.queue) > 0 && m.runningCount < m.concurrency {
				nextSpec := m.queue[0]
				m.queue = m.queue[1:]

				// Find or create matching persisted record
				var nextPJob *storage.PersistedJob
				for _, h := range m.history {
					if h.JobID == nextSpec.JobID {
						nextPJob = h
						break
					}
				}
				if nextPJob == nil {
					nextPJob = &storage.PersistedJob{
						JobID:     nextSpec.JobID,
						URL:       nextSpec.URL,
						Title:     nextSpec.Title,
						Format:    nextSpec.Format,
						Quality:   nextSpec.Quality,
						OutputDir: nextSpec.OutputDir,
						State:     "queued",
						CreatedAt: time.Now().UTC(),
						UpdatedAt: time.Now().UTC(),
					}
				}
				m.startJobLocked(nextSpec, nextPJob, writer, logger)
			}
			m.mu.Unlock()
		}()

		err := ExecuteJob(jobCtx, ytdlpPath, ffmpegPath, spec, writer, logger)

		m.mu.Lock()
		pJob.UpdatedAt = time.Now().UTC()
		if err == nil {
			pJob.State = "completed"
			pJob.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		} else if jobCtx.Err() != nil {
			pJob.State = "cancelled"
			pJob.ErrorCode = protocol.ErrCodeCancelled
			pJob.ErrorMessage = "Download cancelled by user"
		} else {
			pJob.State = "failed"
			pJob.ErrorCode = ErrorCode(err)
			pJob.ErrorMessage = err.Error()
		}
		m.saveJobLocked(pJob)
		m.mu.Unlock()
	}()
}

// HandleCancel cancels an active or queued job.
func (m *Manager) HandleCancel(
	ctx context.Context,
	jobID string,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// A job still waiting for the engines to be installed
	if _, booting := m.pending[jobID]; booting {
		m.pending[jobID] = true
		logger.Info("manager", "Cancelling job %s while the engines are being installed", jobID)
		for _, h := range m.history {
			if h.JobID == jobID {
				h.State = "cancelled"
				h.ErrorCode = protocol.ErrCodeCancelled
				h.ErrorMessage = "Cancelled before it started"
				h.UpdatedAt = time.Now().UTC()
				m.saveJobLocked(h)
				break
			}
		}
		emitJobError(writer, jobID, protocol.ErrCodeCancelled, "Cancelled before it started")
		return nil
	}

	// Check active jobs
	if cancel, found := m.activeCancels[jobID]; found {
		logger.Info("manager", "Cancelling active job %s", jobID)
		cancel()
		return nil
	}

	// Check queued jobs
	for i, qJob := range m.queue {
		if qJob.JobID == jobID {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			logger.Info("manager", "Removed job %s from queue", jobID)

			for _, h := range m.history {
				if h.JobID == jobID {
					h.State = "cancelled"
					h.ErrorCode = protocol.ErrCodeCancelled
					h.ErrorMessage = "Cancelled while queued"
					h.UpdatedAt = time.Now().UTC()
					m.saveJobLocked(h)
					break
				}
			}

			emitJobError(writer, jobID, protocol.ErrCodeCancelled, "Cancelled while queued")
			return nil
		}
	}

	logger.Warn("manager", "Cancel requested for non-existent job: %s", jobID)
	return nil
}

// HandleSetConcurrency updates the concurrent downloads limit (1 to 3).
func (m *Manager) HandleSetConcurrency(
	ctx context.Context,
	limit int,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if limit < 1 {
		limit = 1
	} else if limit > 3 {
		limit = 3
	}

	m.concurrency = limit
	logger.Info("manager", "Concurrency limit set to %d", limit)

	// If limit increased, dispatch waiting jobs
	for len(m.queue) > 0 && m.runningCount < m.concurrency {
		nextSpec := m.queue[0]
		m.queue = m.queue[1:]

		var nextPJob *storage.PersistedJob
		for _, h := range m.history {
			if h.JobID == nextSpec.JobID {
				nextPJob = h
				break
			}
		}
		if nextPJob == nil {
			nextPJob = &storage.PersistedJob{
				JobID:     nextSpec.JobID,
				URL:       nextSpec.URL,
				Title:     nextSpec.Title,
				Format:    nextSpec.Format,
				Quality:   nextSpec.Quality,
				OutputDir: nextSpec.OutputDir,
				State:     "queued",
				CreatedAt: time.Now().UTC(),
				UpdatedAt: time.Now().UTC(),
			}
		}
		m.startJobLocked(nextSpec, nextPJob, writer, logger)
	}

	resp := map[string]any{
		"protocol_version": protocol.CurrentProtocolVersion,
		"event":            "set_concurrency_result",
		"concurrency":      m.concurrency,
	}
	payload, _ := protocol.MarshalEvent(resp)
	return writer.WriteMessage(payload)
}

// HandleForgetHistory removes all saved history.
func (m *Manager) HandleForgetHistory(
	ctx context.Context,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.history = slices.DeleteFunc(m.history, func(j *storage.PersistedJob) bool { return !j.Live() })
	if m.store != nil {
		if err := m.store.ClearHistory(); err != nil {
			return err
		}
	}
	logger.Info("manager", "History cleared by user")

	resp := map[string]any{
		"protocol_version": protocol.CurrentProtocolVersion,
		"event":            "forget_history_result",
		"ok":               true,
	}
	payload, _ := protocol.MarshalEvent(resp)
	return writer.WriteMessage(payload)
}

// HandleListJobs returns the authoritative snapshot of active, queued, and historical jobs.
func (m *Manager) HandleListJobs(
	ctx context.Context,
	req *protocol.ListJobsRequest,
	writer *protocol.Writer,
	logger *logging.Logger,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	activeIDs := make([]string, 0, len(m.activeCancels))
	for id := range m.activeCancels {
		activeIDs = append(activeIDs, id)
	}

	queuedIDs := make([]string, 0, len(m.queue))
	for _, q := range m.queue {
		queuedIDs = append(queuedIDs, q.JobID)
	}

	for id, cancelled := range m.pending {
		if !cancelled {
			queuedIDs = append(queuedIDs, id)
		}
	}

	limit := 50
	if req.HistoryLimit > 0 {
		limit = req.HistoryLimit
	}
	histSlice := m.history
	if m.store != nil {
		var err error
		histSlice, err = m.store.RecoverInterrupted()
		if err != nil {
			return err
		}
	}
	// Always include live jobs, including those owned by another browser.
	finished := 0
	snapshot := make([]*storage.PersistedJob, 0, len(histSlice))
	for _, j := range histSlice {
		if !j.Live() {
			finished++
			if finished > limit {
				continue
			}
		}
		snapshot = append(snapshot, j)
	}

	resp := map[string]any{
		"protocol_version": protocol.CurrentProtocolVersion,
		"request_id":       req.RequestID,
		"event":            "list_jobs_result",
		"concurrency":      m.concurrency,
		"active_jobs":      activeIDs,
		"queued_jobs":      queuedIDs,
		"history":          snapshot,
	}

	payload, err := protocol.MarshalEvent(resp)
	if err != nil {
		return err
	}
	return writer.WriteMessage(payload)
}

func (m *Manager) saveJobLocked(job *storage.PersistedJob) {
	m.rememberJobLocked(job)
	if m.store != nil {
		_ = m.store.SaveJob(job)
	}
}

func (m *Manager) rememberJobLocked(job *storage.PersistedJob) {
	found := false
	for i, h := range m.history {
		if h.JobID == job.JobID {
			m.history[i] = job
			found = true
			break
		}
	}
	if !found {
		m.history = append([]*storage.PersistedJob{job}, m.history...)
	}

	// Keep the newest 50, but drop only finished jobs: evicting a running or queued one would hide it
	// from the browser's job list while it is still working.
	for len(m.history) > 50 {
		evicted := false
		for i := len(m.history) - 1; i >= 0; i-- {
			switch m.history[i].State {
			case "completed", "failed", "cancelled", "interrupted":
				m.history = append(m.history[:i], m.history[i+1:]...)
				evicted = true
			}
			if evicted {
				break
			}
		}
		if !evicted {
			break // everything left is live; never drop it
		}
	}

}
