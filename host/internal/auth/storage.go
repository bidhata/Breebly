package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"breebly/host/internal/logging"
)

const (
	CookieFilePrefix = "ytdlp-cookies-"
	CookieFileSuffix = ".txt"

	// emptyFileGrace is how long a still-empty temp file is left alone before it counts as stale.
	emptyFileGrace = time.Minute
	StaleThreshold = 2 * time.Hour
)

// TempCookieManager handles creation, permissions, and cleanup of sensitive cookie files.
type TempCookieManager struct {
	baseDir string
	logger  *logging.Logger
}

// NewTempCookieManager creates a manager using the system or app-specific temp directory.
func NewTempCookieManager(logger *logging.Logger) *TempCookieManager {
	return &TempCookieManager{
		baseDir: os.TempDir(),
		logger:  logger,
	}
}

// WriteTempCookieFile writes the Netscape cookie content to a secure temporary file.
// It returns the file path and a cleanup function that attempts to delete it.
func (m *TempCookieManager) WriteTempCookieFile(jobID, cookieContent string) (string, func(), error) {
	if strings.TrimSpace(cookieContent) == "" {
		return "", func() {}, nil
	}

	pattern := fmt.Sprintf("%s%s-*%s", CookieFilePrefix, safeFileNamePart(jobID), CookieFileSuffix)
	f, err := os.CreateTemp(m.baseDir, pattern)
	if err != nil {
		return "", func() {}, fmt.Errorf("failed to create temporary cookie file: %w", err)
	}

	filePath := f.Name()

	// Enforce restrictive permissions (0600: read/write by owner only)
	_ = f.Chmod(0600)

	if _, err := f.WriteString(cookieContent); err != nil {
		_ = f.Close()
		_ = os.Remove(filePath)
		return "", func() {}, fmt.Errorf("failed to write cookies to temp file: %w", err)
	}

	if err := f.Close(); err != nil {
		_ = os.Remove(filePath)
		return "", func() {}, fmt.Errorf("failed to close temp cookie file: %w", err)
	}

	cleanup := func() {
		err := os.Remove(filePath)
		if err != nil {
			if m.logger != nil && !errors.Is(err, os.ErrNotExist) {
				m.logger.Warn("auth", "Could not remove temporary cookie file: %v", err)
			}
			return
		}
		if m.logger != nil {
			m.logger.Debug("auth", "Cleaned up temporary cookie file for job %s: %s", jobID, filePath)
		}
	}

	return filePath, cleanup, nil
}

// CleanStaleTempFiles scans and deletes leftover cookie files from earlier interrupted sessions.
func (m *TempCookieManager) CleanStaleTempFiles() int {
	entries, err := os.ReadDir(m.baseDir)
	if err != nil {
		return 0
	}

	cleaned := 0
	now := time.Now()

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, CookieFilePrefix) && strings.HasSuffix(name, CookieFileSuffix) {
			fullPath := filepath.Join(m.baseDir, name)
			fi, err := entry.Info()
			if err != nil {
				continue
			}

			// Remove if older than StaleThreshold, or if empty for long enough that no job is still about to
			// write to it (another host process may have just created it for a job that is starting now).
			if age := now.Sub(fi.ModTime()); age > StaleThreshold || (fi.Size() == 0 && age > emptyFileGrace) {
				if err := os.Remove(fullPath); err == nil {
					cleaned++
					if m.logger != nil {
						m.logger.Info("auth", "Removed stale temporary cookie file: %s", fullPath)
					}
				}
			}
		}
	}

	return cleaned
}

// safeFileNamePart keeps only characters that are safe in a file name (and short), so any job id can be
// used in the temp cookie file's name without a path separator or odd character making creation fail.
func safeFileNamePart(id string) string {
	var b strings.Builder
	for _, r := range id {
		if b.Len() >= 40 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
