package storage

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestStateStoreLifecycle(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-store-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, err := NewStateStore(tempDir, 3)
	if err != nil {
		t.Fatalf("NewStateStore failed: %v", err)
	}

	// 1. Initial state empty
	all, err := store.LoadAll()
	if err != nil || len(all) != 0 {
		t.Fatalf("expected empty store, got: %v", all)
	}

	// 2. Save jobs
	job1 := &PersistedJob{
		JobID:     "j1",
		URL:       "https://example.com/1",
		Title:     "Video 1",
		State:     "completed",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := store.SaveJob(job1); err != nil {
		t.Fatalf("SaveJob failed: %v", err)
	}

	all, _ = store.LoadAll()
	if len(all) != 1 || all[0].JobID != "j1" {
		t.Fatalf("job1 not loaded properly: %v", all)
	}

	// 3. Update job1 state
	job1.State = "completed"
	job1.Filename = "video1.mp4"
	_ = store.SaveJob(job1)

	all, _ = store.LoadAll()
	if len(all) != 1 || all[0].Filename != "video1.mp4" {
		t.Errorf("job1 not updated properly: %v", all[0])
	}

	// 4. Test max retention cap (limit = 3)
	_ = store.SaveJob(&PersistedJob{JobID: "j2", State: "completed"})
	_ = store.SaveJob(&PersistedJob{JobID: "j3", State: "completed"})
	_ = store.SaveJob(&PersistedJob{JobID: "j4", State: "completed"})

	all, _ = store.LoadAll()
	if len(all) != 3 {
		t.Errorf("expected retention cap 3, got %d", len(all))
	}

	// 5. Clear history
	if err := store.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory failed: %v", err)
	}
	all, _ = store.LoadAll()
	if len(all) != 0 {
		t.Errorf("expected 0 after ClearHistory, got %d", len(all))
	}
}

func TestRecoverInterrupted(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "uvd-recover-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, _ := NewStateStore(tempDir, 10)

	// Simulate jobs in flight before host crash
	_ = store.SaveJob(&PersistedJob{JobID: "c1", State: "completed"})
	_ = store.SaveJob(&PersistedJob{JobID: "d1", State: "downloading"})
	_ = store.SaveJob(&PersistedJob{JobID: "q1", State: "queued"})

	recovered, err := store.RecoverInterrupted()
	if err != nil {
		t.Fatalf("RecoverInterrupted failed: %v", err)
	}

	for _, j := range recovered {
		if j.JobID == "c1" && j.State != "completed" {
			t.Errorf("completed job c1 unexpectedly modified: %s", j.State)
		}
		if (j.JobID == "d1" || j.JobID == "q1") && j.State != "interrupted" {
			t.Errorf("job %s was not transitioned to interrupted: %s", j.JobID, j.State)
		}
	}
}

// A subprocess gives the OS a real owner to release when the companion is killed.
func TestRecoverOnlyAfterOwnerExits(t *testing.T) {
	const envKey = "BREEBLY_TEST_LIVE_STORE"
	if dir := os.Getenv(envKey); dir != "" {
		store, err := NewStateStore(dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.BeginJob(&PersistedJob{JobID: "running", State: "downloading"}); err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("ready\n")
		var b [1]byte
		os.Stdin.Read(b[:])
		return
	}
	dir := t.TempDir()
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRecoverOnlyAfterOwnerExits$")
	child.Env = append(os.Environ(), envKey+"="+dir)
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("owner startup: %q, %v", line, err)
	}
	observer, err := NewStateStore(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := observer.BeginJob(&PersistedJob{JobID: "running", State: "accepted"}); !errors.Is(err, ErrJobActive) {
		t.Fatalf("duplicate job accepted: %v", err)
	}
	if err := observer.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	check := func(state string) {
		t.Helper()
		jobs, err := observer.RecoverInterrupted()
		if err != nil || len(jobs) != 1 || jobs[0].State != state {
			t.Fatalf("want %s: jobs=%+v, err=%v", state, jobs, err)
		}
	}
	check("downloading")
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	child.Wait()
	check("interrupted")
}

// Recovery turns live entries into finished history. Apply the same cap and ordering as SaveJob.
func TestRecoveryRetention(t *testing.T) {
	for limit := 1; limit <= 4; limit++ {
		s, _ := propStore(t, limit)
		for i := range 8 {
			state := "queued"
			if i%2 == 0 {
				state = "completed"
			}
			if err := s.SaveJob(&PersistedJob{JobID: strconv.Itoa(i), State: state}); err != nil {
				t.Fatal(err)
			}
		}
		live := &PersistedJob{JobID: "owned", State: "downloading"}
		if err := s.BeginJob(live); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			live.State = "completed"
			if err := s.SaveJob(live); err != nil {
				t.Error(err)
			}
		})
		for range 2 {
			jobs, err := s.RecoverInterrupted()
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 1+limit || jobs[0].JobID != "owned" || !jobs[0].Live() {
				t.Fatalf("limit %d: recovered %d jobs", limit, len(jobs))
			}
			for i, job := range jobs[1:] {
				if job.JobID != strconv.Itoa(7-i) || job.Live() {
					t.Fatalf("limit %d, index %d: %+v", limit, i, job)
				}
			}
		}
	}
}

func BenchmarkRecoverFinishedHistory(b *testing.B) {
	s, err := NewStateStore(b.TempDir(), 50)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 50 {
		if err := s.SaveJob(&PersistedJob{JobID: strconv.Itoa(i), State: "completed", Title: "Example video", URL: "https://example.org/video"}); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		if _, err := s.RecoverInterrupted(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRecoverPreviouslyOverLimitHistory(t *testing.T) {
	s, dir := propStore(t, 5)
	for i := range 5 {
		if err := s.SaveJob(&PersistedJob{JobID: strconv.Itoa(i), State: "interrupted"}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewStateStore(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.LoadAll()
	if err != nil || len(jobs) != 2 || jobs[0].JobID != "4" || jobs[1].JobID != "3" {
		t.Fatalf("retained jobs: %+v, err=%v", jobs, err)
	}
}

func TestTerminalSaveSurvivesRetention(t *testing.T) {
	for limit := 1; limit <= 4; limit++ {
		for preceding := 0; preceding <= limit; preceding++ {
			s, dir := propStore(t, limit)
			var want []string
			save := func(id, state string) {
				t.Helper()
				if err := s.SaveJob(&PersistedJob{JobID: id, State: state}); err != nil {
					t.Fatal(err)
				}
			}
			save("finishing", "downloading")
			for i := range preceding {
				id := strconv.Itoa(i)
				save(id, "completed")
				want = append([]string{id}, want...)
			}
			save("still-live", "merging")
			save("finishing", "completed")
			if preceding == limit {
				want = want[:len(want)-1] // displace the lowest-priority finished row
			}
			want = append([]string{"still-live"}, want...)
			want = append(want, "finishing")
			observer, err := NewStateStore(dir, limit)
			if err != nil {
				t.Fatal(err)
			}
			jobs, err := observer.LoadAll()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, j := range jobs {
				got = append(got, j.JobID)
				if j.JobID == "finishing" && j.State != "completed" {
					t.Fatalf("finishing state: %s", j.State)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("limit=%d preceding=%d: got %v, want %v", limit, preceding, got, want)
			}
		}
	}
}

func TestTerminalGuardTimeoutReleasesLeaseWithoutUnlink(t *testing.T) {
	owner, dir := propStore(t, 2)
	observer, err := NewStateStore(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	job := &PersistedJob{JobID: "reuse", State: "downloading"}
	if err := owner.BeginJob(job); err != nil {
		t.Fatal(err)
	}
	guard, err := observer.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	finishErr := owner.SaveJob(&PersistedJob{JobID: job.JobID, State: "completed"})
	guard.Close()
	if finishErr == nil {
		t.Fatal("terminal save succeeded under another guard")
	}
	if _, err := os.Stat(owner.leasePath(job.JobID)); err != nil {
		t.Fatalf("unguarded release removed lease path: %v", err)
	}
	if err := observer.BeginJob(job); err != nil {
		t.Fatalf("new owner could not acquire abandoned lease: %v", err)
	}
	defer func() {
		if err := observer.SaveJob(&PersistedJob{JobID: job.JobID, State: "completed"}); err != nil {
			t.Error(err)
		}
	}()
	if err := owner.BeginJob(job); !errors.Is(err, ErrJobActive) {
		t.Fatalf("duplicate owner after handoff: %v", err)
	}
	jobs, err := owner.RecoverInterrupted()
	if err != nil || len(jobs) != 1 || jobs[0].State != "downloading" {
		t.Fatalf("recovery while new owner active: %+v; %v", jobs, err)
	}
}
