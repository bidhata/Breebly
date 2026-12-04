package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"testing"
)

func TestFramingRoundTrip(t *testing.T) {
	buf := new(bytes.Buffer)
	writer := NewWriter(buf, 0)
	reader := NewReader(buf, 0)

	messages := []string{
		`{"action":"hello","protocol_version":1}`,
		`{"event":"hello_result","host_version":"1.0.0"}`,
		`{"unicode":"🎉 日本語 🚀 testing special chars and \n \t"}`,
	}

	for _, msg := range messages {
		if err := writer.WriteMessage([]byte(msg)); err != nil {
			t.Fatalf("failed to write message %q: %v", msg, err)
		}
	}

	for _, want := range messages {
		got, err := reader.ReadMessage()
		if err != nil {
			t.Fatalf("failed to read message: %v", err)
		}
		if string(got) != want {
			t.Errorf("read mismatch: got %q, want %q", string(got), want)
		}
	}
}

func TestLittleEndianFraming(t *testing.T) {
	buf := new(bytes.Buffer)
	writer := NewWriter(buf, 0)

	msg := []byte("hello")
	if err := writer.WriteMessage(msg); err != nil {
		t.Fatalf("WriteMessage failed: %v", err)
	}

	raw := buf.Bytes()
	if len(raw) != 4+len(msg) {
		t.Fatalf("expected 9 bytes, got %d", len(raw))
	}

	// Verify little-endian 4-byte prefix: length 5 -> [5, 0, 0, 0]
	if raw[0] != 5 || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
		t.Errorf("expected [5,0,0,0], got %v", raw[:4])
	}
	if string(raw[4:]) != "hello" {
		t.Errorf("expected payload 'hello', got %q", string(raw[4:]))
	}
}

func TestMessageSizeLimits(t *testing.T) {
	// Writer limit check
	buf := new(bytes.Buffer)
	writer := NewWriter(buf, 100)

	bigPayload := make([]byte, 101)
	err := writer.WriteMessage(bigPayload)
	if !errors.Is(err, ErrMessageTooLarge) {
		t.Errorf("expected ErrMessageTooLarge, got %v", err)
	}

	// Zero length check
	err = writer.WriteMessage([]byte{})
	if !errors.Is(err, ErrZeroLength) {
		t.Errorf("expected ErrZeroLength, got %v", err)
	}

	// Reader limit check
	prefix := make([]byte, 4)
	binary.LittleEndian.PutUint32(prefix, 500)
	readerBuf := bytes.NewReader(prefix)
	reader := NewReader(readerBuf, 200)

	_, err = reader.ReadMessage()
	if !errors.Is(err, ErrMessageTooLarge) {
		t.Errorf("expected ErrMessageTooLarge on reader, got %v", err)
	}
}

func TestPrematureEOF(t *testing.T) {
	// Header says 10 bytes, but stream ends after 4 bytes
	prefix := make([]byte, 4)
	binary.LittleEndian.PutUint32(prefix, 10)
	data := append(prefix, []byte("short")...) // only 5 bytes of payload

	reader := NewReader(bytes.NewReader(data), 0)
	_, err := reader.ReadMessage()
	if !errors.Is(err, ErrPrematureEOF) {
		t.Errorf("expected ErrPrematureEOF, got %v", err)
	}

	// Empty stream returns EOF
	reader = NewReader(bytes.NewReader(nil), 0)
	_, err = reader.ReadMessage()
	if !errors.Is(err, io.EOF) {
		t.Errorf("expected io.EOF on empty stream, got %v", err)
	}
}

func TestConcurrentWrites(t *testing.T) {
	buf := new(bytes.Buffer)
	writer := NewWriter(buf, 0)

	numGoroutines := 20
	messagesPerGoroutine := 50
	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	for i := range numGoroutines {
		go func(id int) {
			defer wg.Done()
			for j := range messagesPerGoroutine {
				msg := []byte(`{"id":` + string(rune('A'+id)) + `,"seq":` + string(rune('0'+(j%10))) + `}`)
				if err := writer.WriteMessage(msg); err != nil {
					t.Errorf("concurrent write failed: %v", err)
				}
			}
		}(i)
	}

	wg.Wait()

	// Verify all messages can be read back cleanly with intact framing
	reader := NewReader(buf, 0)
	totalRead := 0
	expectedTotal := numGoroutines * messagesPerGoroutine

	for {
		msg, err := reader.ReadMessage()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("framing corruption detected at message %d: %v", totalRead, err)
		}
		if len(msg) == 0 {
			t.Fatalf("empty message read at %d", totalRead)
		}
		totalRead++
	}

	if totalRead != expectedTotal {
		t.Errorf("expected %d messages, read %d", expectedTotal, totalRead)
	}
}

func BenchmarkReadProgressFrame(b *testing.B) {
	var frame bytes.Buffer
	if err := NewWriter(&frame, 0).WriteMessage([]byte(`{"event":"job_update","job_id":"example","percent":42}`)); err != nil {
		b.Fatal(err)
	}
	var stream bytes.Reader
	r := NewReader(&stream, 0)
	for b.Loop() {
		stream.Reset(frame.Bytes())
		if _, err := r.ReadMessage(); err != nil {
			b.Fatal(err)
		}
	}
}

type partialFrameWriter struct {
	n   int
	err error
}

func (w partialFrameWriter) Write([]byte) (int, error) { return w.n, w.err }

func TestWriteMessageReportsIncompleteFrames(t *testing.T) {
	payload := []byte("progress")
	for n := range 4 + len(payload) {
		for _, cause := range []error{nil, io.ErrClosedPipe} {
			w := NewWriter(partialFrameWriter{n, cause}, 0)
			want := cause
			if want == nil {
				want = io.ErrShortWrite
			}
			if err := w.WriteMessage(payload); !errors.Is(err, want) {
				t.Fatalf("accepted %d bytes, cause=%v: got %v, want %v", n, cause, err, want)
			}
		}
	}
}
