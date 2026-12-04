package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	t.Logf("seed=%d (set PROP_SEED=%d to reproduce)", seed, seed)
	return rand.New(rand.NewSource(seed))
}

func propStore(t *testing.T, max int) (*StateStore, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := NewStateStore(dir, max)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

var propRunes = []rune("abcXYZ019 \t\n\"'\\<>&/:é世🎬{}[]")

func propStr(r *rand.Rand, n int) string {
	var sb strings.Builder
	for i := r.Intn(n + 1); i > 0; i-- {
		sb.WriteRune(propRunes[r.Intn(len(propRunes))])
	}
	return sb.String()
}

func propJob(r *rand.Rand, id string) *PersistedJob {
	return &PersistedJob{
		JobID: id, URL: propStr(r, 30), Title: propStr(r, 20), Format: propStr(r, 5), Quality: propStr(r, 5),
		OutputDir: propStr(r, 20), State: []string{"completed", "failed", "cancelled", "queued", "downloading", ""}[r.Intn(6)],
		Filename: propStr(r, 10), CreatedAt: time.Unix(r.Int63n(2e9), r.Int63n(1e9)).UTC(),
		UpdatedAt: time.Unix(r.Int63n(2e9), r.Int63n(1e9)).UTC(), CompletedAt: propStr(r, 5),
		ErrorCode: propStr(r, 5), ErrorMessage: propStr(r, 20),
	}
}

func propSame(a, b *PersistedJob) bool {
	return a.JobID == b.JobID && a.URL == b.URL && a.Title == b.Title && a.Format == b.Format && a.Quality == b.Quality &&
		a.OutputDir == b.OutputDir && a.State == b.State && a.Filename == b.Filename && a.CreatedAt.Equal(b.CreatedAt) &&
		a.UpdatedAt.Equal(b.UpdatedAt) && a.CompletedAt == b.CompletedAt && a.ErrorCode == b.ErrorCode && a.ErrorMessage == b.ErrorMessage
}

// S1: SaveJob then LoadAll round-trips every field; new ids are listed newest first. TESTED-ONLY (200 rounds x up to 30 jobs, valid-UTF-8 strings only).
func TestPropSaveLoadRoundTrip(t *testing.T) {
	r := propRand(t)
	for round := 0; round < 200; round++ {
		s, _ := propStore(t, 1000)
		var saved []*PersistedJob
		for i := r.Intn(30) + 1; i > 0; i-- {
			j := propJob(r, "id"+strconv.Itoa(len(saved)))
			if err := s.SaveJob(j); err != nil {
				t.Fatal(err)
			}
			saved = append(saved, j)
		}
		got, err := s.LoadAll()
		if err != nil || len(got) != len(saved) {
			t.Fatalf("round %d: err=%v len=%d want %d", round, err, len(got), len(saved))
		}
		for i := range saved {
			if !propSame(saved[len(saved)-1-i], got[i]) {
				t.Fatalf("round %d idx %d: %+v != %+v", round, i, saved[len(saved)-1-i], got[i])
			}
		}
	}
}

// S2: random upsert sequences keep ids unique, len<=max, and each stored record equals the last version saved for that id. TESTED-ONLY.
func TestPropUpsertInvariants(t *testing.T) {
	r := propRand(t)
	for round := 0; round < 200; round++ {
		max := 1 + r.Intn(6)
		s, _ := propStore(t, max)
		last := map[string]*PersistedJob{}
		for i := 0; i < 40; i++ {
			id := "j" + strconv.Itoa(r.Intn(10))
			j := propJob(r, id)
			if err := s.SaveJob(j); err != nil {
				t.Fatal(err)
			}
			last[id] = j
			got, _ := s.LoadAll()
			finished := 0
			for _, job := range got {
				if !job.Live() {
					finished++
				}
			}
			if finished > max {
				t.Fatalf("finished %d > max %d", finished, max)
			}
			seen := map[string]bool{}
			for _, g := range got {
				if seen[g.JobID] {
					t.Fatalf("duplicate id %s", g.JobID)
				}
				seen[g.JobID] = true
				if !propSame(last[g.JobID], g) {
					t.Fatalf("stale record for %s", g.JobID)
				}
			}
			if !seen[id] && j.Live() { // new -> prepended; existing -> replaced in place
				t.Fatalf("just-saved %s missing", id)
			}
		}
	}
}

// S3: RecoverInterrupted. PROVEN-BY-ARGUMENT for all strings (store.go:153 is equality against 4 literals; only those branches mutate);
// this test additionally enumerates 11 representative states. Also: idempotent (2nd call leaves bytes and UpdatedAt untouched).
func TestPropRecoverInterruptedStates(t *testing.T) {
	states := []string{"accepted", "queued", "downloading", "merging", "completed", "failed", "cancelled", "interrupted", "", "paused", "weird\x00"}
	active := map[string]bool{"accepted": true, "queued": true, "downloading": true, "merging": true}
	s, dir := propStore(t, 100)
	old := time.Unix(1000, 0).UTC()
	for i, st := range states {
		if err := s.SaveJob(&PersistedJob{JobID: "j" + strconv.Itoa(i), State: st, UpdatedAt: old, ErrorCode: "KEEP", ErrorMessage: "keep"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RecoverInterrupted()
	if err != nil || len(got) != len(states) {
		t.Fatalf("%v %d", err, len(got))
	}
	for _, j := range got {
		i, _ := strconv.Atoi(strings.TrimPrefix(j.JobID, "j"))
		st := states[i]
		if active[st] {
			if j.State != "interrupted" || j.ErrorCode != "INTERRUPTED" || j.UpdatedAt.Equal(old) {
				t.Errorf("%q not recovered: %+v", st, j)
			}
		} else if j.State != st || j.ErrorCode != "KEEP" || j.ErrorMessage != "keep" || !j.UpdatedAt.Equal(old) {
			t.Errorf("terminal/unknown %q mutated: %+v", st, j)
		}
	}
	before, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
	again, _ := s.RecoverInterrupted()
	after, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("second RecoverInterrupted changed the file")
	}
	for i := range got {
		if !propSame(got[i], again[i]) {
			t.Fatalf("second call changed job %d", i)
		}
	}
}

// S4: on-disk file is 0600, dir 0700, no .tmp left, and is a valid JSON array. TESTED-ONLY (random).
func TestPropOnDiskShape(t *testing.T) {
	r := propRand(t)
	s, dir := propStore(t, 5)
	for i := 0; i < 50; i++ {
		_ = s.SaveJob(propJob(r, "j"+strconv.Itoa(r.Intn(8))))
		if _, err := os.Stat(filepath.Join(dir, "jobs.json.tmp")); err == nil {
			t.Fatal("tmp file left behind")
		}
		b, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
		var arr []*PersistedJob
		if err := json.Unmarshal(b, &arr); err != nil {
			t.Fatalf("invalid JSON on disk: %v", err)
		}
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, "jobs.json")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Logf("note: dir mode %v (t.TempDir pre-existed; MkdirAll does not chmod)", fi.Mode().Perm())
		}
	}
}

// S5 FuzzPropStoreCorruptFile: for ANY bytes in jobs.json, LoadAll/Recover/SaveJob never panic or error, and a SaveJob afterwards
// always leaves a valid file whose first record is the saved job. Inputs containing a JSON null element are excluded (known bug STORE-1).
func FuzzPropStoreCorruptFile(f *testing.F) {
	for _, s := range []string{"", "null", "{}", "[]", "[{}]", `[{"job_id":"a","state":"queued"}]`, "\x00\xff", "[", `[{"job_id":1}]`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var raw []json.RawMessage
		if json.Unmarshal(data, &raw) == nil {
			for _, e := range raw {
				if strings.TrimSpace(string(e)) == "null" {
					return
				}
			}
		}
		s, dir := propStore(t, 10)
		if err := os.WriteFile(filepath.Join(dir, "jobs.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoadAll(); err != nil {
			t.Fatalf("LoadAll error: %v", err)
		}
		if _, err := s.RecoverInterrupted(); err != nil {
			t.Fatalf("Recover error: %v", err)
		}
		if err := s.SaveJob(&PersistedJob{JobID: "new", State: "queued"}); err != nil {
			t.Fatalf("SaveJob error: %v", err)
		}
		got, err := s.LoadAll()
		if err != nil || len(got) == 0 || len(got) > 10 {
			t.Fatalf("after save: err=%v len=%d", err, len(got))
		}
		found := false
		for _, g := range got {
			found = found || g.JobID == "new"
		}
		if !found {
			t.Fatal("saved job missing")
		}
	})
}

// STORE-1 COUNTEREXAMPLE: jobs.json containing [null] panics (nil *PersistedJob deref) at store.go:99 (SaveJob) and :153 (RecoverInterrupted).
func TestPropNullElementPanics(t *testing.T) {
	s, dir := propStore(t, 10)
	_ = os.WriteFile(filepath.Join(dir, "jobs.json"), []byte("[null]"), 0o600)
	if _, err := s.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
}

// STORE-2 (fixed): saveLocked used to Remove(final) and then Rename(tmp, final), so a crash in between left the data
// only in a temp file nothing read. It now renames over the old file directly. Property: while saves run continuously,
// a reader never finds jobs.json missing, empty or half-written, and no temp file outlives a save.
func TestPropReaderNeverSeesMissingOrPartialFile(t *testing.T) {
	s, dir := propStore(t, 1000)
	if err := s.SaveJob(&PersistedJob{JobID: "seed", State: "completed"}); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(dir, "jobs.json")
	stop := make(chan struct{})
	var bad atomic.Value
	var reads int
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			b, err := os.ReadFile(final)
			reads++
			var jobs []*PersistedJob
			if err != nil || json.Unmarshal(b, &jobs) != nil || len(jobs) == 0 {
				bad.Store(fmt.Sprintf("read %d: err=%v len=%d bytes=%q", reads, err, len(jobs), b))
				return
			}
		}
	}()
	for i := 0; i < 400; i++ {
		if err := s.SaveJob(&PersistedJob{JobID: fmt.Sprintf("j%d", i), State: "completed"}); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	<-done
	if v := bad.Load(); v != nil {
		t.Fatalf("reader saw a broken file: %v", v)
	}
	if es, _ := os.ReadDir(dir); len(es) != 2 || es[1].Name() != "jobs.json.guard" {
		t.Fatalf("leftover files after saves: %v", es)
	}
	t.Logf("%d concurrent reads, all saw a complete file", reads)
}

// STORE-3 (low, behaviour pin): a corrupt file is silently replaced by a one-job file; the old bytes are not kept (store.go:81,93).
func TestPropCorruptFileIsOverwrittenWithoutBackup(t *testing.T) {
	s, dir := propStore(t, 10)
	_ = os.WriteFile(filepath.Join(dir, "jobs.json"), []byte(`[{"job_id":"old","state":"completed"} TRUNCATED`), 0o600)
	_ = s.SaveJob(&PersistedJob{JobID: "new"})
	es, _ := os.ReadDir(dir)
	if !slices.EqualFunc(es, []string{"jobs.json", "jobs.json.guard"}, func(e os.DirEntry, name string) bool { return e.Name() == name }) {
		t.Fatalf("unexpected dir contents %v", es)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
	if strings.Contains(string(b), "old") {
		t.Fatal("old content unexpectedly preserved")
	}
}

// STORE-4 (low): JSON `null` file makes LoadAll return a nil slice, not an empty one (store.go:80,83) -> serialises as null.
func TestPropLoadAllNullFileIsNilSlice(t *testing.T) {
	s, dir := propStore(t, 10)
	_ = os.WriteFile(filepath.Join(dir, "jobs.json"), []byte("null"), 0o600)
	got, err := s.LoadAll()
	if err != nil || got != nil {
		t.Fatalf("got %#v err=%v; expected nil slice (documents inconsistency with the missing-file path which returns [])", got, err)
	}
	b, _ := json.Marshal(got)
	if string(b) != "null" {
		t.Fatalf("marshals as %s", b)
	}
}

// STORE-5: two StateStore instances (two host processes share one file; mutex is per-instance, store.go:33) lose updates / hit rename races.
func TestPropTwoInstancesLoseUpdates(t *testing.T) {
	dir := t.TempDir()
	a, _ := NewStateStore(dir, 1000)
	b, _ := NewStateStore(dir, 1000)
	var wg sync.WaitGroup
	var errs int
	var mu sync.Mutex
	for n, s := range []*StateStore{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if err := s.SaveJob(&PersistedJob{JobID: fmt.Sprintf("s%d-%d", n, i)}); err != nil {
					mu.Lock()
					errs++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	got, _ := a.LoadAll()
	if len(got) != 200 || errs != 0 {
		t.Fatalf("stored %d of 200, save errors=%d", len(got), errs)
	}
}

// S6: within one instance concurrent SaveJob is linearisable enough: nothing lost. TESTED-ONLY (run with -race for data-race evidence).
func TestPropSingleInstanceConcurrentSaves(t *testing.T) {
	s, _ := propStore(t, 1000)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if err := s.SaveJob(&PersistedJob{JobID: fmt.Sprintf("g%d-%d", g, i)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if got, _ := s.LoadAll(); len(got) != 200 {
		t.Fatalf("len %d != 200", len(got))
	}
}

// S7: ClearHistory empties; always returns nil even when removal fails (store.go:137-138) - pinned by calling twice.
func TestPropClearHistory(t *testing.T) {
	s, _ := propStore(t, 10)
	_ = s.SaveJob(&PersistedJob{JobID: "a"})
	for i := 0; i < 2; i++ {
		if err := s.ClearHistory(); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.LoadAll(); len(got) != 0 {
			t.Fatal("not empty")
		}
	}
}
