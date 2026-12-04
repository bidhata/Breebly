package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	// DefaultMaxReadSize is 1 MB as defined by Chrome native messaging for incoming messages.
	DefaultMaxReadSize uint32 = 1024 * 1024
	// DefaultMaxWriteSize is 4 MB as defined by Chrome native messaging for outgoing messages.
	DefaultMaxWriteSize uint32 = 4 * 1024 * 1024
)

var (
	ErrMessageTooLarge = errors.New("message exceeds maximum permitted size")
	ErrZeroLength      = errors.New("message has zero length")
	ErrPrematureEOF    = errors.New("premature end of stream while reading message")
)

// Reader reads 4-byte little-endian length-prefixed messages.
type Reader struct {
	r       io.Reader
	maxSize uint32
}

// NewReader creates a Reader with the specified maximum message size.
// If maxSize is 0, DefaultMaxReadSize is used.
func NewReader(r io.Reader, maxSize uint32) *Reader {
	if maxSize == 0 {
		maxSize = DefaultMaxReadSize
	}
	return &Reader{r: r, maxSize: maxSize}
}

// ReadMessage reads the 4-byte little-endian length prefix followed by the payload.
func (r *Reader) ReadMessage() ([]byte, error) {
	var length uint32
	if err := binary.Read(r.r, binary.LittleEndian, &length); err != nil {
		return nil, err
	}

	if length == 0 {
		return nil, ErrZeroLength
	}

	if length > r.maxSize {
		return nil, fmt.Errorf("%w: got %d bytes, max is %d bytes", ErrMessageTooLarge, length, r.maxSize)
	}

	buf := make([]byte, length)
	if _, err := io.ReadFull(r.r, buf); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, ErrPrematureEOF
		}
		return nil, err
	}

	return buf, nil
}

// Writer writes 4-byte little-endian length-prefixed messages with thread-safe serialization.
type Writer struct {
	w       io.Writer
	mu      sync.Mutex
	maxSize uint32
}

// NewWriter creates a Writer with the specified maximum message size.
// If maxSize is 0, DefaultMaxWriteSize is used.
func NewWriter(w io.Writer, maxSize uint32) *Writer {
	if maxSize == 0 {
		maxSize = DefaultMaxWriteSize
	}
	return &Writer{w: w, maxSize: maxSize}
}

// WriteMessage writes the 4-byte little-endian length prefix followed by the payload atomically.
func (w *Writer) WriteMessage(payload []byte) error {
	length := uint32(len(payload))
	if length == 0 {
		return ErrZeroLength
	}
	if length > w.maxSize {
		return fmt.Errorf("%w: payload %d bytes exceeds max %d bytes", ErrMessageTooLarge, length, w.maxSize)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	// Write length prefix and payload in a single write operation if possible to avoid interleaving
	frame := make([]byte, 4+length)
	binary.LittleEndian.PutUint32(frame[:4], length)
	copy(frame[4:], payload)

	_, err := w.w.Write(frame)
	return err
}
