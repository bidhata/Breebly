package storage

import (
	"breebly/host/internal/appdir"
	"breebly/host/internal/protocol"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// PersistedJob represents a sanitized job record stored on disk.
// NEVER contains cookie values or authorization tokens.
type PersistedJob struct {
	JobID        string    `json:"job_id"`
	URL          string    `json:"url"`
	Title        string    `json:"title"`
	Format       string    `json:"format"`
	Quality      string    `json:"quality"`
	OutputDir    string    `json:"output_dir"`
	State        string    `json:"state"` // "completed", "failed", "cancelled", "interrupted"
	Filename     string    `json:"filename,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	CompletedAt  string    `json:"completed_at,omitempty"`
	ErrorCode    string    `json:"error_code,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
}

// StateStore persists job history and handles crash recovery.
type StateStore struct {
	mu       sync.Mutex
	filePath string
	maxItems int
	leases   map[string]*os.File
}

// NewStateStore creates or loads a state store at the specified directory.
func NewStateStore(dir string, maxItems int) (*StateStore, error) {
	if maxItems <= 0 {
		maxItems = 50
	}
	if dir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			configDir = os.TempDir()
		}
		dir = filepath.Join(appdir.Dir(configDir), "state")
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create state dir: %w", err)
	}

	filePath := filepath.Join(dir, "jobs.json")
	return &StateStore{
		filePath: filePath,
		maxItems: maxItems,
		leases:   make(map[string]*os.File),
	}, nil
}

// LoadAll returns all stored job records.
func (s *StateStore) LoadAll() ([]*PersistedJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.loadLocked()
}

func (s *StateStore) loadLocked() ([]*PersistedJob, error) {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []*PersistedJob{}, nil
		}
		return nil, err
	}

	var jobs []*PersistedJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return []*PersistedJob{}, nil // Return empty if corrupted
	}
	// A hand-edited or damaged file can hold null entries ([null]); callers dereference every element.
	clean := jobs[:0]
	for _, j := range jobs {
		if j != nil {
			clean = append(clean, j)
		}
	}
	return clean, nil
}

// The transaction lock is a stable inode. Closing its handle releases it even if the host crashes.
func (s *StateStore) lockFile() (*os.File, error) {
	deadline := time.Now().Add(3 * time.Second)
	for {
		f, err := tryLock(s.filePath + ".guard")
		if f != nil || err != nil {
			return f, err
		}
		if time.Now().After(deadline) {
			return nil, errors.New("timed out locking job history")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *StateStore) leasePath(id string) string {
	return fmt.Sprintf("%s.%x.live", s.filePath, sha256.Sum256([]byte(id)))
}

var ErrJobActive = errors.New("another companion owns this job")

// BeginJob holds a kernel lock for the lifetime of a live job. Recovery in another host can
// distinguish a running owner from a crashed one without relying on a PID or a timeout.
func (s *StateStore) BeginJob(job *PersistedJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	guard, err := s.lockFile()
	if err != nil {
		return err
	}
	defer guard.Close()
	lease, err := tryLock(s.leasePath(job.JobID))
	if err != nil {
		return err
	}
	if lease == nil {
		return ErrJobActive
	}
	s.leases[job.JobID] = lease
	if err := s.upsertLocked(job); err != nil {
		s.releaseLease(job.JobID, guard)
		return err
	}
	return nil
}

// Closing our own handle is always safe. Only the guard holder may remove the
// pathname: another process could otherwise have just locked the same file.
func (s *StateStore) releaseLease(id string, guard *os.File) {
	if f := s.leases[id]; f != nil {
		f.Close()
		if guard != nil {
			os.Remove(s.leasePath(id))
		}
		delete(s.leases, id)
	}
}

func (j *PersistedJob) Live() bool {
	switch j.State {
	case "accepted", "queued", "downloading", "merging":
		return true
	}
	return false
}

// SaveJob inserts or updates a job record atomically.
func (s *StateStore) SaveJob(job *PersistedJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	guard, err := s.lockFile()
	if guard != nil {
		defer guard.Close()
	}
	if !job.Live() {
		defer s.releaseLease(job.JobID, guard)
	}
	if err != nil {
		return err
	}
	return s.upsertLocked(job)
}

func (s *StateStore) upsertLocked(job *PersistedJob) error {
	jobs, err := s.loadLocked()
	if err != nil {
		return err
	}

	// Update existing or prepend new
	var justFinished *PersistedJob
	found := false
	for i, existing := range jobs {
		if existing.JobID == job.JobID {
			if existing.Live() && !job.Live() {
				justFinished = job
			}
			jobs[i] = job
			found = true
			break
		}
	}

	if !found {
		jobs = append([]*PersistedJob{job}, jobs...)
	}

	return s.saveLocked(s.limitHistory(jobs, justFinished))
}

// Preserve order, reserving one finished slot for the job whose terminal state
// is being published. All live records remain exempt from the cap.
func (s *StateStore) limitHistory(jobs []*PersistedJob, justFinished *PersistedJob) []*PersistedJob {
	limit := s.maxItems
	if justFinished != nil {
		limit--
	}
	finished := 0
	return slices.DeleteFunc(jobs, func(j *PersistedJob) bool {
		if j == justFinished || j.Live() {
			return false
		}
		finished++
		return finished > limit
	})
}

func (s *StateStore) saveLocked(jobs []*PersistedJob) error {
	data, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		return err
	}

	// Write a uniquely named temp file next to the destination, then rename it over the old file in one
	// step. On filesystems with atomic rename, readers see only complete snapshots.
	tmp, err := os.CreateTemp(filepath.Dir(s.filePath), filepath.Base(s.filePath)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.filePath); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// ClearHistory drops finished entries, preserving work owned by any running companion.
func (s *StateStore) ClearHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	guard, err := s.lockFile()
	if err != nil {
		return err
	}
	defer guard.Close()
	jobs, err := s.loadLocked()
	if err != nil {
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(j *PersistedJob) bool { return !j.Live() })
	return s.saveLocked(jobs)
}

// RecoverInterrupted also handles records from older versions which had no lifetime lock.
func (s *StateStore) RecoverInterrupted() ([]*PersistedJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	guard, err := s.lockFile()
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	jobs, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	modified := false
	for _, j := range jobs {
		if !j.Live() || s.leases[j.JobID] != nil {
			continue
		}
		path := s.leasePath(j.JobID)
		lease, err := tryLock(path)
		if err != nil {
			return nil, err
		}
		if lease == nil {
			continue
		}
		lease.Close()
		os.Remove(path)
		j.State = "interrupted"
		j.ErrorCode = protocol.ErrCodeInterrupted
		j.ErrorMessage = "Download was interrupted by browser or host termination"
		j.UpdatedAt = time.Now().UTC()
		modified = true
	}
	retained := s.limitHistory(jobs, nil)
	if modified || len(retained) != len(jobs) {
		return retained, s.saveLocked(retained)
	}
	return jobs, nil
}
