package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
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

// propRun feeds framed requests to a Server (nil JobHandler) and returns every framed reply.
func propRun(t *testing.T, reqs [][]byte) [][]byte {
	t.Helper()
	var in, out bytes.Buffer
	w := protocol.NewWriter(&in, 0)
	for _, r := range reqs {
		if err := w.WriteMessage(r); err != nil {
			t.Fatalf("framing: %v", err)
		}
	}
	srv := NewServer(&in, &out, logging.NewLogger(io.Discard, logging.LevelDebug), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Run(ctx); err != nil {
		t.Fatalf("Run returned %v, want nil at EOF", err)
	}
	var replies [][]byte
	rd := protocol.NewReader(&out, 0)
	for {
		m, err := rd.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return replies
			}
			t.Fatalf("reading replies: %v", err)
		}
		replies = append(replies, m)
	}
}

// propIsolatePATH makes every external launch (xdg-open, zenity, kdialog, ...) fail by pointing PATH at an empty dir.
func propIsolatePATH(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("PATH", d)
	return d
}

// V1 TESTED-ONLY (2000 random + structured requests): every well-framed request gets exactly one reply, and each reply is a JSON object;
// Run returns nil at EOF. JobHandler is nil, so start/cancel/list/... must answer with an error event rather than panic.
func TestPropOneReplyPerRequest(t *testing.T) {
	r := propRand(t)
	propIsolatePATH(t)
	t.Setenv("HOME", t.TempDir())
	actions := []string{"start", "cancel", "list_jobs", "set_concurrency", "forget_history", "pick_folder", "get_default_dirs", "open_folder", "", "nope", "HELLO", "Start", "\x00", strings.Repeat("a", 5000)}
	for round := 0; round < 40; round++ {
		var reqs [][]byte
		for i := 0; i < 50; i++ {
			switch r.Intn(5) {
			case 0:
				b := make([]byte, 1+r.Intn(30))
				r.Read(b)
				reqs = append(reqs, b)
			case 1:
				reqs = append(reqs, []byte([]string{"null", "[]", "123", `"x"`, "{", `{"action":5}`, `{"action":null}`}[r.Intn(7)]))
			default:
				m := map[string]any{"action": actions[r.Intn(len(actions))], "request_id": fmt.Sprint(r.Int63()), "path": []string{"", "/", "~", "-x", "\x00"}[r.Intn(5)], "limit": r.Intn(3) - 1}
				b, _ := json.Marshal(m)
				reqs = append(reqs, b)
			}
		}
		replies := propRun(t, reqs)
		if len(replies) != len(reqs) {
			t.Fatalf("round %d: %d replies for %d requests", round, len(replies), len(reqs))
		}
		for _, rep := range replies {
			var obj map[string]any
			if err := json.Unmarshal(rep, &obj); err != nil || obj["event"] == nil {
				t.Fatalf("bad reply %q: %v", rep, err)
			}
		}
	}
}

// FuzzPropDispatch: arbitrary payload bytes -> exactly one valid-JSON reply, no panic, no process launched (PATH is empty).
// hello/get_engine_status are skipped because they run engine detection (external binaries / filesystem) outside this package.
func FuzzPropDispatch(f *testing.F) {
	for _, s := range []string{"", "{}", `{"action":"open_folder","path":"/tmp"}`, `{"action":"pick_folder","title":"\"; calc; \""}`, `{"action":"start"}`, "\xff\xfe", `{"action":"set_concurrency","limit":"x"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) == 0 { // the framing layer cannot carry empty messages
			return
		}
		var probe struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(raw, &probe)
		if probe.Action == "hello" || probe.Action == "get_engine_status" {
			return
		}
		t.Setenv("PATH", t.TempDir())
		replies := propRun(t, [][]byte{raw})
		if len(replies) != 1 {
			t.Fatalf("%d replies", len(replies))
		}
		var obj map[string]any
		if err := json.Unmarshal(replies[0], &obj); err != nil {
			t.Fatalf("reply not JSON: %q", replies[0])
		}
	})
}

// V2 open_folder: for hostile paths, either the reply is ok=false with an error and NO process is launched, or ok=true, the reported
// path is absolute and clean, is an existing directory, and the launcher received exactly that one argument (never an option-looking string).
// PROVEN-BY-ARGUMENT: filepath.Abs (server.go:188) always yields a rooted path, so argv[1] cannot start with '-'; exec.Command never uses a shell.
// This test is supporting TESTED-ONLY evidence on a list of 22 hostile inputs plus real directories named like options.
func TestPropOpenFolderHostilePaths(t *testing.T) {
	bin := propIsolatePATH(t)
	rec := filepath.Join(t.TempDir(), "calls.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$#:$1\" >> \"" + rec + "\"\n"
	if err := os.WriteFile(filepath.Join(bin, "xdg-open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	work := t.TempDir()
	t.Chdir(work)
	for _, d := range []string{"-rf", "--help", "dir with space", "x;touch pwned", "$(id)"} {
		_ = os.Mkdir(d, 0o755)
	}
	_ = os.WriteFile("afile", []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, "root"), 0o755)
	paths := []string{"", "   ", "-rf", "--help", "dir with space", "x;touch pwned", "$(id)", "afile", "~", "~/", "~root", "~/../..", ".", "..", "../../../../etc", "/", "a\x00b", " -rf ", "nonexistent", "\n/tmp", strings.Repeat("a/", 3000), "-rf/../--help"}
	want := 0
	for _, p := range paths {
		raw, _ := json.Marshal(map[string]any{"action": "open_folder", "request_id": "r", "path": p})
		reps := propRun(t, [][]byte{raw})
		if len(reps) != 1 {
			t.Fatalf("path %q: %d replies", p, len(reps))
		}
		var ev protocol.OpenFolderResultEvent
		if err := json.Unmarshal(reps[0], &ev); err != nil {
			t.Fatal(err)
		}
		if !ev.OK {
			if ev.Error == nil || *ev.Error == "" {
				t.Errorf("path %q: ok=false without error", p)
			}
			continue
		}
		want++
		if !filepath.IsAbs(ev.Path) || filepath.Clean(ev.Path) != ev.Path {
			t.Errorf("path %q: reported %q not absolute/clean", p, ev.Path)
		}
		if fi, err := os.Stat(ev.Path); err != nil || !fi.IsDir() {
			t.Errorf("path %q: reported %q not a directory", p, ev.Path)
		}
		t.Logf("accepted %q -> %q", p, ev.Path)
	}
	deadline := time.Now().Add(5 * time.Second)
	var lines []string
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(rec)
		lines = strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) >= want {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(lines) != want {
		t.Fatalf("launcher invoked %d times, %d accepted", len(lines), want)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "1:/") {
			t.Errorf("launcher got %q, want exactly one rooted argument", l)
		}
	}
}

// SERVER-1 (low, behaviour pin): "~user" is expanded as "<home>/user" (server.go:181-186): "~root" opens $HOME/root, not root's home.
func TestPropTildeUserExpansion(t *testing.T) {
	bin := propIsolatePATH(t)
	_ = os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = os.MkdirAll(filepath.Join(home, "root"), 0o755)
	raw := []byte(`{"action":"open_folder","path":"~root"}`)
	var ev protocol.OpenFolderResultEvent
	_ = json.Unmarshal(propRun(t, [][]byte{raw})[0], &ev)
	if !ev.OK || ev.Path != filepath.Join(home, "root") {
		t.Fatalf("got %+v", ev)
	}
}

// SERVER-2 (fixed): pickFolderWindows used to splice the extension-supplied title into the PowerShell script
// with Go's %q, which PowerShell does not honour ($(...), backtick and smart quotes still act), so a hostile
// title ran commands. The title now travels in an environment variable and the script text is constant.
// A fake powershell.exe records the script ($4) and BREEBLY_PICK_TITLE. This is not a run on real PowerShell,
// but "the script is byte-identical whatever the title" leaves no room for injection by construction.
func TestPropPickFolderWindowsTitleInjection(t *testing.T) {
	bin := propIsolatePATH(t)
	capture := filepath.Join(t.TempDir(), "script.txt")
	t.Setenv("PROP_CAPTURE", capture)
	fake := "#!/bin/sh\nprintf '%s' \"$4\" > \"$PROP_CAPTURE\"\nprintf '%s' \"$BREEBLY_PICK_TITLE\" > \"$PROP_CAPTURE.title\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "powershell.exe"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(title string) (script, gotTitle string) {
		t.Helper()
		if _, cancelled, err := pickFolderWindows(context.Background(), title, ""); err != nil || !cancelled {
			t.Fatalf("fake powershell run for %q: cancelled=%v err=%v", title, cancelled, err)
		}
		a, _ := os.ReadFile(capture)
		b, _ := os.ReadFile(capture + ".title")
		return string(a), string(b)
	}
	baseline, _ := run("Select Download Folder")
	if !strings.Contains(baseline, "$env:BREEBLY_PICK_TITLE") {
		t.Fatalf("script no longer reads the title from the environment: %q", baseline)
	}
	for _, title := range []string{
		`"; calc; "`, `$(calc)`, `$env:USERNAME`, "`$(calc)", "\u201c; calc; \u201c", "a\"b'c", "tab\there", "日本語タイトル", strings.Repeat("A", 4096),
	} {
		script, got := run(title)
		if script != baseline {
			t.Errorf("script text depends on the title %q:\n%q", title, script)
		}
		if got != title {
			t.Errorf("title not delivered intact: want %q got %q", title, got)
		}
	}
}

// V4: GetStandardDirectories returns only absolute paths below HOME, or an empty map when HOME is unresolvable. TESTED-ONLY (two environments).
func TestPropStandardDirectories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	d := GetStandardDirectories()
	for _, k := range []string{"home", "downloads", "desktop", "videos"} {
		if v := d[k]; v == "" || !filepath.IsAbs(v) || !strings.HasPrefix(v, home) {
			t.Errorf("%s=%q", k, v)
		}
	}
	t.Setenv("HOME", "")
	if d := GetStandardDirectories(); len(d) != 0 {
		t.Errorf("expected empty map without HOME, got %v", d)
	}
}

// V5: unknown action reply echoes request_id and never executes anything; cancelled context stops Run before reading (server.go:53-55).
func TestPropUnknownActionAndCancelledContext(t *testing.T) {
	reps := propRun(t, [][]byte{[]byte(`{"action":"rm -rf /","request_id":"abc"}`)})
	var ev protocol.ProtocolErrorEvent
	if err := json.Unmarshal(reps[0], &ev); err != nil || ev.Event != "protocol_error" || ev.RequestID != "abc" {
		t.Fatalf("%s %v", reps[0], err)
	}
	var in, out bytes.Buffer
	_ = protocol.NewWriter(&in, 0).WriteMessage([]byte(`{"action":"nope"}`))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := NewServer(&in, &out, logging.NewLogger(io.Discard, logging.LevelDebug), nil).Run(ctx); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("err=%v out=%d", err, out.Len())
	}
}
