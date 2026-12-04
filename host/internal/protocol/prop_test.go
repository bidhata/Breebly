package protocol

// Property / fuzz tests for the audit (core_go). Every identifier is prefixed with "prop".
// Reproduce a random failure with: PROP_SEED=<seed from the log> go test -run <Name> ./host/internal/protocol/

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func propKnownBug(t *testing.T, id, what string) {
	t.Helper()
	if os.Getenv("PROP_KNOWN_BUGS") != "1" {
		t.Skipf("KNOWN BUG %s: %s (run with PROP_KNOWN_BUGS=1 to see it fail)", id, what)
	}
}

func propRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := time.Now().UnixNano()
	if s := os.Getenv("PROP_SEED"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			seed = v
		}
	}
	t.Logf("PROP_SEED=%d", seed)
	return rand.New(rand.NewSource(seed))
}

// countingReader counts bytes handed out.
type propCountingReader struct {
	r io.Reader
	n int
}

func (c *propCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// P-F1: the length prefix equals len(payload) and frame is exactly 4+len, for EVERY length 1..65536.
func TestPropFramePrefixExhaustive(t *testing.T) {
	var sink bytes.Buffer
	w := NewWriter(&sink, 1<<20)
	for n := 1; n <= 65536; n++ {
		sink.Reset()
		if err := w.WriteMessage(make([]byte, n)); err != nil {
			t.Fatalf("len=%d: %v", n, err)
		}
		b := sink.Bytes()
		if len(b) != 4+n || binary.LittleEndian.Uint32(b[:4]) != uint32(n) {
			t.Fatalf("len=%d: frame len %d prefix %d", n, len(b), binary.LittleEndian.Uint32(b[:4]))
		}
	}
}

// P-F2: round trip of random payloads, random sizes up to the default read cap, random chunking of the stream.
func TestPropFrameRoundTripRandom(t *testing.T) {
	rng := propRand(t)
	for iter := 0; iter < 300; iter++ {
		var msgs [][]byte
		var stream bytes.Buffer
		w := NewWriter(&stream, 0)
		for i, k := 0, 1+rng.Intn(5); i < k; i++ {
			size := 1 + rng.Intn(5000)
			if rng.Intn(20) == 0 {
				size = int(DefaultMaxReadSize) // boundary
			}
			p := make([]byte, size)
			rng.Read(p)
			msgs = append(msgs, p)
			if err := w.WriteMessage(p); err != nil {
				t.Fatalf("seed iter %d write: %v", iter, err)
			}
		}
		// iotest-like one/few byte reads
		r := NewReader(&propChunky{r: bytes.NewReader(stream.Bytes()), rng: rng}, 0)
		for i, want := range msgs {
			got, err := r.ReadMessage()
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("iter %d msg %d: err=%v equal=%v", iter, i, err, bytes.Equal(got, want))
			}
		}
		if _, err := r.ReadMessage(); err != io.EOF {
			t.Fatalf("iter %d: expected clean io.EOF at end of stream, got %v", iter, err)
		}
	}
}

type propChunky struct {
	r   io.Reader
	rng *rand.Rand
}

func (c *propChunky) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1+c.rng.Intn(len(p))]
		if len(p) > 4096 {
			p = p[:4096]
		}
	}
	return c.r.Read(p)
}

func FuzzPropFrameRoundTrip(f *testing.F) {
	f.Add([]byte("{}"))
	f.Add([]byte{0})
	f.Fuzz(func(t *testing.T, payload []byte) {
		var b bytes.Buffer
		err := NewWriter(&b, DefaultMaxReadSize).WriteMessage(payload)
		if len(payload) == 0 {
			if !errors.Is(err, ErrZeroLength) || b.Len() != 0 {
				t.Fatalf("empty payload: err=%v written=%d", err, b.Len())
			}
			return
		}
		if uint64(len(payload)) > uint64(DefaultMaxReadSize) {
			if !errors.Is(err, ErrMessageTooLarge) || b.Len() != 0 {
				t.Fatalf("oversize payload: err=%v written=%d", err, b.Len())
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := NewReader(&b, 0).ReadMessage()
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("round trip failed err=%v", err)
		}
	})
}

// P-F3: the reader decides on the cap BEFORE allocating or reading the payload.
// Exhaustive: maxSize 1..40 x declared length 0..100 (all combinations), plus the 32-bit extremes.
func TestPropReaderCapExhaustive(t *testing.T) {
	for max := uint32(1); max <= 40; max++ {
		for length := uint32(0); length <= 100; length++ {
			stream := make([]byte, 4+int(length))
			binary.LittleEndian.PutUint32(stream, length)
			for i := 4; i < len(stream); i++ {
				stream[i] = 'x'
			}
			cr := &propCountingReader{r: bytes.NewReader(stream)}
			got, err := NewReader(cr, max).ReadMessage()
			switch {
			case length == 0:
				if !errors.Is(err, ErrZeroLength) {
					t.Fatalf("max=%d len=0: %v", max, err)
				}
			case length > max:
				if !errors.Is(err, ErrMessageTooLarge) || cr.n != 4 {
					t.Fatalf("max=%d len=%d: err=%v consumed=%d (want only the 4 header bytes)", max, length, err, cr.n)
				}
			default:
				if err != nil || uint32(len(got)) != length {
					t.Fatalf("max=%d len=%d: err=%v got=%d", max, length, err, len(got))
				}
			}
		}
	}
}

// P-F3b: a lying 4 GiB-1 header never makes the reader allocate (heap growth stays tiny).
func TestPropReaderNoHugeAllocation(t *testing.T) {
	hdr := []byte{0xff, 0xff, 0xff, 0xff}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	for i := 0; i < 1000; i++ {
		_, err := NewReader(bytes.NewReader(hdr), 0).ReadMessage()
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&m1)
	if d := m1.TotalAlloc - m0.TotalAlloc; d > 8<<20 {
		t.Fatalf("1000 oversize headers allocated %d bytes", d)
	}
}

// P-F4: writer accept/reject boundary. Exhaustive: maxSize 1..40 x payload length 0..100; rejected writes emit 0 bytes.
func TestPropWriterBoundsExhaustive(t *testing.T) {
	for max := uint32(1); max <= 40; max++ {
		for n := 0; n <= 100; n++ {
			var b bytes.Buffer
			err := NewWriter(&b, max).WriteMessage(make([]byte, n))
			ok := n >= 1 && uint32(n) <= max
			if ok != (err == nil) {
				t.Fatalf("max=%d n=%d err=%v", max, n, err)
			}
			if !ok && b.Len() != 0 {
				t.Fatalf("max=%d n=%d: rejected write still emitted %d bytes", max, n, b.Len())
			}
			if !ok && n > 0 && !errors.Is(err, ErrMessageTooLarge) {
				t.Fatalf("wrong error %v", err)
			}
		}
	}
}

// P-F5: every strict prefix of a valid frame stream yields an error, never a (partial) message.
// Exhaustive over every truncation point of frames of length 1..64.
func TestPropTruncationExhaustive(t *testing.T) {
	for n := 1; n <= 64; n++ {
		var b bytes.Buffer
		p := bytes.Repeat([]byte{'z'}, n)
		_ = NewWriter(&b, 0).WriteMessage(p)
		full := b.Bytes()
		for cut := 0; cut < len(full); cut++ {
			got, err := NewReader(bytes.NewReader(full[:cut]), 0).ReadMessage()
			if err == nil || got != nil {
				t.Fatalf("n=%d cut=%d: got %d bytes with nil error", n, cut, len(got))
			}
			switch {
			case cut == 0:
				if err != io.EOF {
					t.Fatalf("empty stream must be io.EOF, got %v", err)
				}
			case cut < 4:
				// documented behaviour: header truncation surfaces io.ErrUnexpectedEOF (not ErrPrematureEOF)
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("cut=%d header truncation: %v", cut, err)
				}
			default:
				if !errors.Is(err, ErrPrematureEOF) {
					t.Fatalf("n=%d cut=%d: %v", n, cut, err)
				}
			}
		}
	}
}

// P-F6: concurrent writers never interleave frames (mutex + single Write call).
func TestPropConcurrentWritersNoInterleave(t *testing.T) {
	var out bytes.Buffer
	w := NewWriter(&out, 0)
	const writers, per = 16, 200
	var wg sync.WaitGroup
	for g := 0; g < writers; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				msg := []byte(fmt.Sprintf("%d:%d:%s", g, i, strings.Repeat(string(rune('a'+g)), 1+i)))
				if err := w.WriteMessage(msg); err != nil {
					t.Error(err)
				}
			}
		}(g)
	}
	wg.Wait()
	r := NewReader(&out, 0)
	seen := map[string]bool{}
	for k := 0; k < writers*per; k++ {
		m, err := r.ReadMessage()
		if err != nil {
			t.Fatalf("frame %d: %v", k, err)
		}
		parts := strings.SplitN(string(m), ":", 3)
		g, _ := strconv.Atoi(parts[0])
		i, _ := strconv.Atoi(parts[1])
		if parts[2] != strings.Repeat(string(rune('a'+g)), 1+i) {
			t.Fatalf("corrupted frame %q", m)
		}
		seen[parts[0]+":"+parts[1]] = true
	}
	if len(seen) != writers*per {
		t.Fatalf("lost/duplicated frames: %d unique of %d", len(seen), writers*per)
	}
}

// P-F7 (characterisation): after ErrMessageTooLarge the reader does not drain the payload, so the stream is desynchronised.
// server.go:59-66 returns on any non-EOF read error, so the host exits instead of resynchronising.
func TestPropReaderDesyncsAfterOversize(t *testing.T) {
	var b bytes.Buffer
	w := NewWriter(&b, 0)
	_ = w.WriteMessage([]byte(strings.Repeat("A", 10))) // will exceed cap 5
	_ = w.WriteMessage([]byte("ok"))
	r := NewReader(&b, 5)
	if _, err := r.ReadMessage(); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatal(err)
	}
	got, err := r.ReadMessage()
	if err == nil && string(got) == "ok" {
		t.Fatal("reader unexpectedly resynchronised")
	}
	t.Logf("second read after oversize: got=%q err=%v (garbage/desync, as expected)", got, err)
}

// ---------------- messages.go ----------------

func propStr(rng *rand.Rand) string {
	alphabet := []string{"a", "B", " ", "\t", "é", "İ", "-", "/", ".", "1", "MP3", "mp4", "1080P", "~"}
	var sb strings.Builder
	for i, n := 0, rng.Intn(6); i < n; i++ {
		sb.WriteString(alphabet[rng.Intn(len(alphabet))])
	}
	return sb.String()
}

func propPtr(rng *rand.Rand) *string {
	if rng.Intn(3) == 0 {
		return nil
	}
	s := propStr(rng)
	return &s
}

type propFields struct {
	JobID, URL, Title, Format, Quality, OutDir string
	Playlist, Subfolder                        bool
	Items, Cookies, UA, Ref, Org, Flags        *string
}

func propFlat(f propFields) *StartRequest {
	return &StartRequest{
		JobID: f.JobID, URL: f.URL, Title: f.Title, Format: f.Format, Quality: f.Quality, OutputDir: f.OutDir,
		Playlist: f.Playlist, PlaylistItems: f.Items, PlaylistSubfolder: f.Subfolder, Cookies: f.Cookies,
		UserAgent: f.UA, Referer: f.Ref, Origin: f.Org, CustomFlags: f.Flags,
	}
}

func propNested(f propFields) *StartRequest {
	r := &StartRequest{}
	r.Job = &struct {
		JobID          string          `json:"job_id"`
		Source         JobSource       `json:"source"`
		Format         JobFormat       `json:"format"`
		Playlist       JobPlaylist     `json:"playlist"`
		Output         JobOutput       `json:"output"`
		Options        JobOptions      `json:"options"`
		Authentication JobAuth         `json:"authentication"`
		MediaContext   JobMediaContext `json:"media_context"`
	}{
		JobID:          f.JobID,
		Source:         JobSource{URL: f.URL, Title: f.Title},
		Format:         JobFormat{ContainerPreference: f.Format, Quality: f.Quality},
		Playlist:       JobPlaylist{Enabled: f.Playlist, Items: f.Items, Subfolder: f.Subfolder},
		Output:         JobOutput{Directory: f.OutDir},
		Options:        JobOptions{CustomFlags: f.Flags},
		Authentication: JobAuth{CookiesNetscape: f.Cookies},
		MediaContext:   JobMediaContext{UserAgent: f.UA, Referer: f.Ref, Origin: f.Org},
	}
	return r
}

// P-N1: flat and nested forms normalise identically (random fields incl. whitespace, case, nil pointers).
func TestPropNormalizeFlatNestedEquivalent(t *testing.T) {
	rng := propRand(t)
	valid := 0
	for i := 0; i < 20000; i++ {
		f := propFields{
			JobID: propStr(rng), URL: "http://h/" + propStr(rng), Title: propStr(rng), Format: propStr(rng), Quality: propStr(rng),
			OutDir: propStr(rng), Playlist: rng.Intn(2) == 0, Subfolder: rng.Intn(2) == 0,
			Items: propPtr(rng), Cookies: propPtr(rng), UA: propPtr(rng), Ref: propPtr(rng), Org: propPtr(rng), Flags: propPtr(rng),
		}
		if rng.Intn(10) == 0 {
			f.URL = propStr(rng)
		}
		a, errA := propFlat(f).Normalize()
		b, errB := propNested(f).Normalize()
		if (errA == nil) != (errB == nil) {
			t.Fatalf("validity differs flat=%v nested=%v for %+v", errA, errB, f)
		}
		if errA != nil {
			continue
		}
		valid++
		if *a != *b {
			t.Fatalf("flat %+v != nested %+v for input %+v", *a, *b, f)
		}
	}
	if valid < 1000 {
		t.Fatalf("generator too weak: only %d valid", valid)
	}
	t.Logf("valid cases compared: %d", valid)
}

// P-N2: Normalize is a projection: re-encoding the canonical spec as a flat request and normalising again is the identity.
func TestPropNormalizeIdempotent(t *testing.T) {
	rng := propRand(t)
	for i := 0; i < 20000; i++ {
		f := propFields{
			JobID: propStr(rng), URL: "https://h/" + propStr(rng), Title: propStr(rng), Format: propStr(rng), Quality: propStr(rng),
			OutDir: propStr(rng), Playlist: rng.Intn(2) == 0, Subfolder: rng.Intn(2) == 0,
			Items: propPtr(rng), Cookies: propPtr(rng), UA: propPtr(rng), Ref: propPtr(rng), Org: propPtr(rng), Flags: propPtr(rng),
		}
		a, err := propFlat(f).Normalize()
		if err != nil {
			continue
		}
		again, err := propFlat(propFields{a.JobID, a.URL, a.Title, a.Format, a.Quality, a.OutputDir, a.Playlist, a.Subfolder,
			&a.PlaylistItems, &a.Cookies, &a.UserAgent, &a.Referer, &a.Origin, &a.CustomFlags}).Normalize()
		if err != nil || *again != *a {
			t.Fatalf("not idempotent: first=%+v second=%+v err=%v (input %+v)", *a, again, err, f)
		}
	}
}

func FuzzPropNormalizeJSON(f *testing.F) {
	f.Add([]byte(`{"job_id":"a","url":"https://x/y"}`))
	f.Add([]byte(`{"job":{"job_id":"a","source":{"url":"http://x"},"format":{"kind":"audio"}}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var req StartRequest
		if json.Unmarshal(data, &req) != nil {
			return
		}
		spec, err := req.Normalize() // must never panic
		if err != nil {
			return
		}
		if spec.JobID == "" || spec.URL == "" || spec.Format == "" || spec.Quality == "" {
			t.Fatalf("success with empty mandatory field: %+v", *spec)
		}
		u, perr := url.Parse(spec.URL)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			t.Fatalf("accepted URL %q is not http(s) with host", spec.URL)
		}
		if strings.HasPrefix(spec.URL, "-") {
			t.Fatalf("accepted URL %q looks like an option", spec.URL)
		}
		for _, s := range []string{spec.JobID, spec.URL, spec.Title, spec.OutputDir, spec.PlaylistItems, spec.UserAgent, spec.Referer, spec.Origin, spec.CustomFlags} {
			if s != strings.TrimSpace(s) {
				t.Fatalf("field not trimmed: %q", s)
			}
		}
		// idempotence through the flat encoding
		again, err := propFlat(propFields{spec.JobID, spec.URL, spec.Title, spec.Format, spec.Quality, spec.OutputDir, spec.Playlist, spec.Subfolder,
			&spec.PlaylistItems, &spec.Cookies, &spec.UserAgent, &spec.Referer, &spec.Origin, &spec.CustomFlags}).Normalize()
		if err != nil || *again != *spec {
			t.Fatalf("not idempotent: %+v vs %+v (%v)", *spec, again, err)
		}
	})
}

// P-N3: ValidateURL accepts only http/https with a host. Exhaustive over scheme x host x tail grid.
func TestPropValidateURLGridExhaustive(t *testing.T) {
	schemes := []string{"", "http", "https", "HTTP", "HtTpS", "ftp", "file", "javascript", "data", "ssh", "-http", "http ", "chrome-extension"}
	hosts := []string{"", "h", "example.com", "[::1]", "a b", "-x"}
	tails := []string{"", "/", "/p?q=1#f", "/--exec"}
	n := 0
	for _, s := range schemes {
		for _, h := range hosts {
			for _, tl := range tails {
				raw := s + "://" + h + tl
				n++
				err := ValidateURL(raw)
				if err == nil {
					u, perr := url.Parse(raw)
					ls := strings.ToLower(u.Scheme)
					if perr != nil || (ls != "http" && ls != "https") || u.Host == "" {
						t.Fatalf("accepted %q", raw)
					}
				}
			}
		}
	}
	t.Logf("grid size %d", n)
	// non-"//" forms
	for _, raw := range []string{"http:example.com", "http:/example.com", "https:", "//example.com", "example.com", "http://", "javascript:alert(1)", "file:///etc/passwd"} {
		if ValidateURL(raw) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

// P-N4: NewJobError state is "cancelled" iff the code is CANCELLED. Exhaustive over all 12 declared codes + sample strings.
func TestPropJobErrorStateExhaustive(t *testing.T) {
	codes := []string{ErrCodeInvalidRequest, ErrCodeInvalidFlags, ErrCodeAuthRequired, ErrCodeDRMProtected,
		ErrCodeEngineMissing, ErrCodeEngineVerifyFail, ErrCodeOutputDirError, ErrCodeCancelled,
		ErrCodeInterrupted, ErrCodeYtdlpError, ErrCodeBootstrapError, ErrCodeInternalError, "", "cancelled", "CANCELLED "}
	for _, c := range codes {
		ev := NewJobError("j", c, "m", "")
		want := "failed"
		if c == "CANCELLED" {
			want = "cancelled"
		}
		if ev.State != want || ev.Event != "job_error" {
			t.Errorf("code %q: state %q", c, ev.State)
		}
	}
}

// P-N5: NewJobComplete summary is consistent with files; JSON round-trips.
func TestPropJobCompleteConsistent(t *testing.T) {
	rng := propRand(t)
	for i := 0; i < 2000; i++ {
		var files []CompletedFileInfo
		for k, n := 0, rng.Intn(4); k < n; k++ {
			files = append(files, CompletedFileInfo{Filename: propStr(rng), Path: propStr(rng)})
		}
		fn := propStr(rng)
		ev := NewJobComplete("j", "/o", fn, files)
		wantTotal := len(files)
		if len(files) == 0 && fn != "" {
			wantTotal = 1
		}
		if ev.Summary.TotalItems != wantTotal || ev.Summary.Succeeded != wantTotal || len(ev.Files) != wantTotal {
			t.Fatalf("summary mismatch %+v files=%d", ev.Summary, len(ev.Files))
		}
		b, err := MarshalEvent(ev)
		if err != nil {
			t.Fatal(err)
		}
		var back JobCompleteEvent
		if err := json.Unmarshal(b, &back); err != nil || back.JobID != "j" || back.State != "completed" {
			t.Fatalf("roundtrip %v", err)
		}
	}
}

// KNOWN BUG P-K1: Normalize initialises Subfolder=true (messages.go: "Subfolder: true") but BOTH branches overwrite it
// (spec.Subfolder = j.Playlist.Subfolder / r.PlaylistSubfolder), so an omitted flag gives false.
func TestPropNormalizeSubfolderDefault(t *testing.T) {
	propKnownBug(t, "P-K1", "omitted playlist_subfolder normalises to false although the default is initialised to true")
	var req StartRequest
	if err := json.Unmarshal([]byte(`{"job_id":"a","url":"https://x/y","playlist":true}`), &req); err != nil {
		t.Fatal(err)
	}
	spec, err := req.Normalize()
	if err != nil || !spec.Subfolder {
		t.Fatalf("Subfolder=%v err=%v; the initialiser Subfolder:true is dead", spec.Subfolder, err)
	}
}

// Characterisation P-K2: Format/Quality are not validated; any string passes Normalize (BuildArgs silently maps unknown to mp4/best).
func TestPropNormalizeDoesNotValidateFormat(t *testing.T) {
	req := StartRequest{JobID: "a", URL: "https://x/y", Format: "../../etc", Quality: "9999p"}
	spec, err := req.Normalize()
	if err != nil || spec.Format != "../../etc" || spec.Quality != "9999p" {
		t.Fatalf("unexpected: %+v %v", spec, err)
	}
}
