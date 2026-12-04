package jobs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"breebly/host/internal/engine"
	"breebly/host/internal/protocol"
)

// asyncRig is a manager whose engines are "not installed yet": installing them blocks until the test says so.
type asyncRig struct {
	*propMgr
	release chan struct{}
	started chan struct{}
	calls   int
	mu      sync.Mutex
	result  error
}

func newAsyncRig(t *testing.T, withStore bool) *asyncRig {
	t.Helper()
	p := propNewMgr(t, withStore)
	fake := p.m.ytdlpPath
	p.m.ytdlpPath = "" // engines not installed
	r := &asyncRig{propMgr: p, release: make(chan struct{}), started: make(chan struct{}, 8)}
	p.m.ensure = func(ctx context.Context, cb engine.ProgressCallback) (string, string, error) {
		r.mu.Lock()
		r.calls++
		r.mu.Unlock()
		cb(protocol.BootstrapEvent{ProtocolVersion: 1, Event: "bootstrap_progress", Component: "ffmpeg", Status: "downloading", Percent: 10})
		r.started <- struct{}{}
		<-r.release
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.result != nil {
			return "", "", r.result
		}
		return fake, "", nil
	}
	return r
}

func (r *asyncRig) terminalFor(t *testing.T, id string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range propEvents(t, r.buf) {
		if propIsTerminalEvent(ev) && ev["job_id"] == id {
			out = append(out, ev)
		}
	}
	return out
}

// The point of running the install in the background: the message loop is free while it runs.
func TestStartDoesNotBlockWhileEnginesInstall(t *testing.T) {
	r := newAsyncRig(t, true)
	done := make(chan error, 1)
	go func() {
		done <- r.m.HandleStart(context.Background(), &protocol.StartRequest{JobID: "a", URL: "http://h/a-ok-100", OutputDir: r.dir}, r.w, propLogger())
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("HandleStart blocked while the engines were being installed")
	}
	<-r.started
	// accepted immediately, install progress was forwarded, nothing has run yet
	var sawAccepted, sawBootstrap bool
	for _, ev := range propEvents(t, r.buf) {
		sawAccepted = sawAccepted || (ev["event"] == "job_accepted" && ev["job_id"] == "a")
		sawBootstrap = sawBootstrap || ev["event"] == "bootstrap_progress"
	}
	if !sawAccepted || !sawBootstrap {
		t.Errorf("accepted=%v bootstrap_progress=%v", sawAccepted, sawBootstrap)
	}
	r.m.mu.Lock()
	running := len(r.m.activeCancels)
	r.m.mu.Unlock()
	if running != 0 {
		t.Errorf("a job ran before the engines were installed")
	}
	close(r.release)
	r.waitIdle(t)
	if got := r.terminalFor(t, "a"); len(got) != 1 || (got[0]["event"] != "job_complete" && got[0]["event"] != "complete") {
		t.Errorf("job should complete once the engines are ready: %v", got)
	}
}

func TestCancelWhileEnginesInstallNeverStartsTheJob(t *testing.T) {
	r := newAsyncRig(t, true)
	r.start(t, "a", "http://h/a-ok-100")
	<-r.started
	for range 4 {
		if err := r.m.HandleCancel(context.Background(), "a", r.w, propLogger()); err != nil {
			t.Fatal(err)
		}
	}
	close(r.release)
	r.waitIdle(t)
	got := r.terminalFor(t, "a")
	if len(got) != 1 || got[0]["state"] != "cancelled" {
		t.Fatalf("want exactly one cancelled event, got %v", got)
	}
	r.m.mu.Lock()
	running, queued, pending := len(r.m.activeCancels), len(r.m.queue), len(r.m.pending)
	r.m.mu.Unlock()
	if running != 0 || queued != 0 || pending != 0 {
		t.Errorf("leftovers after cancel: running=%d queued=%d pending=%d", running, queued, pending)
	}
	if h, _ := r.m.store.LoadAll(); len(h) != 1 || h[0].State != "cancelled" {
		t.Errorf("persisted state should be cancelled: %+v", h)
	}
}

func TestDuplicateIDRefusedWhileEnginesInstall(t *testing.T) {
	r := newAsyncRig(t, false)
	r.start(t, "a", "http://h/a-ok-100")
	<-r.started
	err := r.m.HandleStart(context.Background(), &protocol.StartRequest{RequestID: "r2", JobID: "a", URL: "http://h/a-ok-100", OutputDir: r.dir}, r.w, propLogger())
	if err == nil {
		t.Error("a duplicate of a job that is waiting for the engines was accepted")
	}
	close(r.release)
	r.waitIdle(t)
	if got := r.terminalFor(t, "a"); len(got) != 1 {
		t.Errorf("exactly one terminal event expected, got %d", len(got))
	}
}

func TestSeveralJobsShareOneInstall(t *testing.T) {
	r := newAsyncRig(t, false)
	r.setConc(t, 3)
	for _, id := range []string{"a", "b", "c"} {
		r.start(t, id, "http://h/"+id+"-ok-100")
	}
	<-r.started
	close(r.release)
	r.waitIdle(t)
	for _, id := range []string{"a", "b", "c"} {
		if got := r.terminalFor(t, id); len(got) != 1 || strings.Contains(got[0]["event"].(string), "error") {
			t.Errorf("job %s: %v", id, got)
		}
	}
}

// A failed install tells the browser why, with the right code, and does not leave the job "accepted" forever.
func TestEngineInstallFailureIsReportedWithItsCode(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		code string
	}{
		{"checksum mismatch", &engine.VerifyError{Component: "yt-dlp", Detail: "no match"}, protocol.ErrCodeEngineVerifyFail},
		{"no automatic install", &engine.NoAutoInstallError{Component: "ffmpeg", Hint: "brew install ffmpeg"}, protocol.ErrCodeEngineMissing},
		{"network", errors.New("connection refused"), protocol.ErrCodeBootstrapError},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newAsyncRig(t, true)
			r.result = c.err
			r.start(t, "a", "http://h/a-ok-100")
			<-r.started
			close(r.release)
			r.waitIdle(t)
			got := r.terminalFor(t, "a")
			if len(got) != 1 || got[0]["code"] != c.code {
				t.Fatalf("want one job_error with code %s, got %v", c.code, got)
			}
			if h, _ := r.m.store.LoadAll(); len(h) != 1 || h[0].State != "failed" || h[0].ErrorCode != c.code {
				t.Errorf("persisted: %+v", h)
			}
			r.m.mu.Lock()
			pending := len(r.m.pending)
			r.m.mu.Unlock()
			if pending != 0 {
				t.Errorf("job left in pending")
			}
		})
	}
}

func TestQueuedJobKeepsStartWriter(t *testing.T) {
	for _, raise := range []bool{false, true} {
		p := propNewMgr(t, false)
		p.start(t, "first", "http://h/first-ok-300")
		second := &propBuf{}
		if err := p.m.HandleStart(t.Context(), &protocol.StartRequest{JobID: "second", URL: "http://h/second-ok-010", OutputDir: p.dir}, protocol.NewWriter(second, 0), propLogger()); err != nil {
			t.Fatal(err)
		}
		if raise {
			p.setConc(t, 2)
		}
		p.waitIdle(t)
		events := propEvents(t, second)
		if last := events[len(events)-1]; last["event"] != "job_complete" || last["job_id"] != "second" {
			t.Errorf("raise=%t: second writer received %v", raise, events)
		}
	}
}
