package logging

import (
	"breebly/host/internal/appdir"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return "UNKNOWN"
	}
}

// Logger writes redacted logs to a file or custom writer.
type Logger struct {
	mu         sync.Mutex
	out        io.Writer
	filePath   string
	maxSize    int64
	minLevel   Level
	isTestSink bool
}

const (
	DefaultMaxLogSize int64 = 5 * 1024 * 1024 // 5 MB
)

// NewLogger creates a logger with specified output writer or file.
func NewLogger(out io.Writer, minLevel Level) *Logger {
	return &Logger{
		out:        out,
		maxSize:    DefaultMaxLogSize,
		minLevel:   minLevel,
		isTestSink: true,
	}
}

// NewFileLogger creates a logger that writes to a rotated log file in the specified directory.
func NewFileLogger(logDir string, minLevel Level) (*Logger, error) {
	if logDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			configDir = os.TempDir()
		}
		logDir = filepath.Join(appdir.Dir(configDir), "logs")
	}

	if err := os.MkdirAll(logDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create log directory %q: %w", logDir, err)
	}

	filePath := filepath.Join(logDir, "host.log")
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open log file %q: %w", filePath, err)
	}

	return &Logger{
		out:        f,
		filePath:   filePath,
		maxSize:    DefaultMaxLogSize,
		minLevel:   minLevel,
		isTestSink: false,
	}, nil
}

var oneLine = strings.NewReplacer("\r", "\\r", "\n", "\\n")

// Log writes a leveled, redacted log entry.
func (l *Logger) Log(lvl Level, component string, format string, args ...any) {
	if lvl < l.minLevel {
		return
	}

	rawMsg := fmt.Sprintf(format, args...)
	// One call is one line: escape line breaks so a message cannot forge a second log record.
	redactedMsg := oneLine.Replace(RedactString(rawMsg))
	component = oneLine.Replace(RedactString(component))

	timestamp := time.Now().UTC().Format(time.RFC3339)
	entry := fmt.Appendf(nil, "[%s] [%s] [%s] %s\n", timestamp, lvl.String(), component, redactedMsg)

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.isTestSink && l.filePath != "" {
		l.rotateIfNeeded()
	}

	if l.out != nil {
		_, _ = l.out.Write(entry)
	}
}

func (l *Logger) Debug(component string, format string, args ...any) {
	l.Log(LevelDebug, component, format, args...)
}

func (l *Logger) Info(component string, format string, args ...any) {
	l.Log(LevelInfo, component, format, args...)
}

func (l *Logger) Warn(component string, format string, args ...any) {
	l.Log(LevelWarn, component, format, args...)
}

func (l *Logger) Error(component string, format string, args ...any) {
	l.Log(LevelError, component, format, args...)
}

func (l *Logger) rotateIfNeeded() {
	fi, err := os.Stat(l.filePath)
	if err != nil || fi.Size() < l.maxSize {
		return
	}

	if closer, ok := l.out.(io.Closer); ok {
		_ = closer.Close()
	}

	// Rotate: host.log.1 -> host.log.2, host.log -> host.log.1
	backupPath := l.filePath + ".1"
	_ = os.Remove(backupPath)
	_ = os.Rename(l.filePath, backupPath)

	f, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		l.out = f
	}
}

// Close closes the underlying log file if applicable.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if closer, ok := l.out.(io.Closer); ok && !l.isTestSink {
		return closer.Close()
	}
	return nil
}
