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

type queuedJob struct {
	spec   *protocol.CanonicalJobSpec
	record *storage.PersistedJob
	writer *protocol.Writer
	logger *logging.Logger
}

// Manager controls the concurrency, execution, and persistent lifecycle of download jobs.
type Manager struct {
	mu          sync.Mutex
	concurrency int

	// Active running jobs
	activeCancels map[string]context.CancelFunc

	// Queued jobs
	queue []queuedJob

	// Persistent Store
	store   *storage.StateStore
	history []*storage.PersistedJob

	// Engine paths cache (guarded by mu)
	ytdlpPath  string
	ffmpegPath string

	// ensure installs yt-dlp and ffmpeg when they are missing. It is a field so tests can replace it.
	ensure func(ctx context.Context, onProgress engine.ProgressCallback) (ytdlp, ffmpeg string, err error)

	// pending holds jobs that were accepted while the engines were still being installed; the record is
	// nil once the user cancelled them. Guarded by mu.
	pending map[string]*storage.PersistedJob
}

// NewManager creates a Job Manager with the specified StateStore.
func NewManager(store *storage.StateStore) *Manager {
	mgr := &Manager{
		concurrency:   1,
		activeCancels: make(map[string]context.CancelFunc),
		ensure:        engine.EnsureEngines,
		pending:       make(map[string]*storage.PersistedJob),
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
	m.pending[spec.JobID] = pJob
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
	cancelled := m.pending[spec.JobID] == nil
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
		m.finishLocked(pJob, nil, &JobError{Code: engine.ErrorCode(err), Message: fmt.Sprintf("Failed to set up the download tools: %v", err)}, writer, logger)
		return
	}
	m.enqueueLocked(spec, pJob, writer, logger)
}

// enqueueLocked starts the job if a slot is free, otherwise queues it.
func (m *Manager) enqueueLocked(spec *protocol.CanonicalJobSpec, pJob *storage.PersistedJob, writer *protocol.Writer, logger *logging.Logger) {
	pJob.State = "queued"
	pJob.UpdatedAt = time.Now().UTC()
	if !m.saveLiveLocked(pJob, writer, logger) {
		return
	}

	job := queuedJob{spec, pJob, writer, logger}
	if len(m.activeCancels) < m.concurrency {
		m.startJobLocked(job)
	} else {
		m.queue = append(m.queue, job)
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
		if q.spec.JobID == jobID {
			return true
		}
	}
	return false
}

func (m *Manager) dispatchLocked() {
	for len(m.queue) > 0 && len(m.activeCancels) < m.concurrency {
		job := m.queue[0]
		m.queue[0] = queuedJob{} // release the spec (including any cookies) when dequeued
		m.queue = m.queue[1:]
		m.startJobLocked(job)
	}
}

func (m *Manager) startJobLocked(job queuedJob) {
	spec, pJob := job.spec, job.record
	ytdlpPath, ffmpegPath := m.ytdlpPath, m.ffmpegPath
	if ffmpegPath == "" { // the user may have installed ffmpeg since the engines were checked
		if p, ok := engine.FindBinary("ffmpeg"); ok {
			m.ffmpegPath, ffmpegPath = p, p
		}
	}
	pJob.State = "downloading"
	pJob.UpdatedAt = time.Now().UTC()
	if !m.saveLiveLocked(pJob, job.writer, job.logger) {
		return
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	m.activeCancels[spec.JobID] = cancel
	go func() {
		complete, failure := runJob(jobCtx, ytdlpPath, ffmpegPath, spec, job.writer, job.logger)
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.activeCancels, spec.JobID)
		m.finishLocked(pJob, complete, failure, job.writer, job.logger)
		m.dispatchLocked()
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
	if record, booting := m.pending[jobID]; booting {
		if record == nil {
			return nil
		}
		m.pending[jobID] = nil
		logger.Info("manager", "Cancelling job %s while the engines are being installed", jobID)
		return m.finishLocked(record, nil, &JobError{Code: protocol.ErrCodeCancelled, Message: "Cancelled before it started"}, writer, logger)
	}

	// Check active jobs
	if cancel, found := m.activeCancels[jobID]; found {
		logger.Info("manager", "Cancelling active job %s", jobID)
		cancel()
		return nil
	}

	// Check queued jobs
	for i, qJob := range m.queue {
		if qJob.spec.JobID == jobID {
			m.queue = slices.Delete(m.queue, i, i+1)
			logger.Info("manager", "Removed job %s from queue", jobID)

			return m.finishLocked(qJob.record, nil, &JobError{Code: protocol.ErrCodeCancelled, Message: "Cancelled while queued"}, writer, logger)
		}
	}

	logger.Warn("manager", "Cancel requested for non-existent job: %s", jobID)
	return nil
}

// finishLocked commits the outcome before publishing it or dispatching another job.
func (m *Manager) finishLocked(record *storage.PersistedJob, complete *protocol.JobCompleteEvent, failure *JobError, writer *protocol.Writer, logger *logging.Logger) error {
	record.UpdatedAt = time.Now().UTC()
	if failure == nil {
		record.State = "completed"
		record.Filename = complete.Filename
		record.OutputDir = complete.OutputDir
		record.CompletedAt = complete.CompletedAt
	} else {
		record.State = "failed"
		if failure.Code == protocol.ErrCodeCancelled {
			record.State = "cancelled"
		}
		record.ErrorCode = failure.Code
		record.ErrorMessage = failure.Message
	}
	err := m.saveJobLocked(record)
	if err != nil {
		message := "Could not save the final job state. Job history may be out of date."
		if complete != nil {
			message = "The downloader finished, but its result could not be saved. Check the output folder before retrying."
		}
		logger.Error("manager", "Could not save %s state for job %s: %v", record.State, record.JobID, err)
		failure = &JobError{Code: protocol.ErrCodeInternalError, Message: message}
		record.State = "failed"
		record.CompletedAt = ""
		record.ErrorCode = failure.Code
		record.ErrorMessage = message
	}
	publishOutcome(writer, record.JobID, complete, failure)
	return err
}

// Once acceptance has been sent, a transition that can't be saved must end the
// job explicitly. Don't launch an untracked download.
func (m *Manager) saveLiveLocked(record *storage.PersistedJob, writer *protocol.Writer, logger *logging.Logger) bool {
	if err := m.saveJobLocked(record); err != nil {
		logger.Error("manager", "Could not save %s state for job %s: %v", record.State, record.JobID, err)
		m.finishLocked(record, nil, &JobError{Code: protocol.ErrCodeInternalError, Message: "Could not save this job; the download was not started."}, writer, logger)
		return false
	}
	return true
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

	m.concurrency = min(3, max(1, limit))
	logger.Info("manager", "Concurrency limit set to %d", m.concurrency)
	m.dispatchLocked()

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

	if m.store != nil {
		if err := m.store.ClearHistory(); err != nil {
			return err
		}
	}
	m.history = slices.DeleteFunc(m.history, func(j *storage.PersistedJob) bool { return !j.Live() })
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
		queuedIDs = append(queuedIDs, q.spec.JobID)
	}

	for id, record := range m.pending {
		if record != nil {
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

func (m *Manager) saveJobLocked(job *storage.PersistedJob) error {
	m.rememberJobLocked(job)
	if m.store != nil {
		return m.store.SaveJob(job)
	}
	return nil
}

func (m *Manager) rememberJobLocked(job *storage.PersistedJob) {
	i := slices.IndexFunc(m.history, func(h *storage.PersistedJob) bool { return h.JobID == job.JobID })
	if i < 0 {
		m.history = slices.Insert(m.history, 0, job)
	} else if !job.Live() {
		// This outcome must survive the retention pass even if it was the oldest queued job.
		copy(m.history[1:i+1], m.history[:i])
		m.history[0] = job
	} else {
		m.history[i] = job
	}
	if len(m.history) <= 50 {
		return
	}
	finished := 0
	m.history = slices.DeleteFunc(m.history, func(h *storage.PersistedJob) bool {
		if h.Live() {
			return false
		}
		finished++
		return finished > 50
	})
}
