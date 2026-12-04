package storage

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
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
