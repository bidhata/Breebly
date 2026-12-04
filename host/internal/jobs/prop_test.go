package jobs

// Property / fuzz tests for the audit (core_go). Every identifier is prefixed with "prop".
// Reproduce a random failure with: PROP_SEED=<seed from the log> go test -run <Name> ./host/internal/jobs/
// Tests that expose real bugs are skipped unless PROP_KNOWN_BUGS=1.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
	"breebly/host/internal/storage"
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

// ---------------------------------------------------------------- helpers

type propBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (p *propBuf) Write(d []byte) (int, error) { p.mu.Lock(); defer p.mu.Unlock(); return p.b.Write(d) }
func (p *propBuf) bytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.b.Bytes()...)
}

func propEvents(t *testing.T, p *propBuf) []map[string]any {
	t.Helper()
	r := protocol.NewReader(bytes.NewReader(p.bytes()), 0)
	var out []map[string]any
	for {
		m, err := r.ReadMessage()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("event stream corrupt: %v", err)
		}
		var ev map[string]any
		if err := json.Unmarshal(m, &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
}

func propLogger() *logging.Logger { return logging.NewLogger(io.Discard, logging.LevelError) }

func propFake(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake yt-dlp")
	}
	p := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// scenario script: URL ends with -<3 digits> = sleep ms; URL containing "fail" fails with stderr.
const propScenarioScript = `
last=""; for a in "$@"; do last="$a"; done
echo "S $last" >> "$PROP_LOG"
case "$last" in
*fail*) exit 1;; # no stderr: stderr use trips the J-12 race under -race
esac
echo "[download] Destination: /x/f.mp4"
echo "[download]  50.0% of 1.00MiB at 1.00MiB/s ETA 00:01"
ms="${last##*-}"
exec sleep "0.${ms}"
`

func propIsTerminalEvent(ev map[string]any) bool {
	e, _ := ev["event"].(string)
	return e == "job_complete" || e == "job_error"
}

// ---------------------------------------------------------------- ClassifyFailure

// J-C1: every marker is lowercase (otherwise it can never match the lowercased input). Exhaustive over all markers.
func TestPropMarkersLowercase(t *testing.T) {
	for _, m := range append(append([]string{}, drmMarkers...), authMarkers...) {
		if m != strings.ToLower(m) || m == "" {
			t.Errorf("marker %q can never match", m)
		}
	}
}

// J-C2: DRM wins over auth. Exhaustive: every DRM marker x every auth marker x both orders x 3 casings x 3 joiners.
func TestPropClassifyDRMWinsExhaustive(t *testing.T) {
	cases := 0
	for _, d := range drmMarkers {
		for _, a := range authMarkers {
			for _, join := range []string{" ", "\n", ": "} {
				for _, fn := range []func(string) string{strings.ToLower, strings.ToUpper, strings.Title} {
					for _, s := range []string{fn(d) + join + fn(a), fn(a) + join + fn(d)} {
						cases++
						if code, _ := ClassifyFailure(s); code != protocol.ErrCodeDRMProtected {
							t.Fatalf("%q classified %s, want DRM", s, code)
						}
					}
				}
			}
		}
	}
	t.Logf("cases: %d", cases)
}

// J-C3: auth markers alone => AUTH (exhaustive over markers x 3 casings).
func TestPropClassifyAuthExhaustive(t *testing.T) {
	for _, a := range authMarkers {
		for _, fn := range []func(string) string{strings.ToLower, strings.ToUpper, strings.Title} {
			if code, _ := ClassifyFailure("ERROR: " + fn(a) + " (x)"); code != protocol.ErrCodeAuthRequired {
				t.Errorf("%q => %s", fn(a), code)
			}
		}
	}
}

func FuzzPropClassifyFailure(f *testing.F) {
	f.Add("")
	f.Add("ERROR: DRM protected sign in to")
	f.Add("ERROR: Unsupported URL: https://example.com/")
	f.Add("ERROR: [CloudflareStream] demo: No video formats found!")
	f.Fuzz(func(t *testing.T, s string) {
		code, msg := ClassifyFailure(s) // total
		low := strings.ToLower(s)
		hasDRM, hasAuth := reportsDRM(low), false
		for _, m := range authMarkers {
			hasAuth = hasAuth || strings.Contains(low, m)
		}
		want := protocol.ErrCodeYtdlpError
		if strings.Contains(low, "error: unsupported url:") || (strings.Contains(low, "[cloudflarestream]") && strings.Contains(low, "no video formats found")) {
			want = protocol.ErrCodeMediaSourceNeeded
		}
		if hasAuth {
			want = protocol.ErrCodeAuthRequired
		}
		for _, m := range ffmpegMarkers {
			if strings.Contains(low, m) {
				want = protocol.ErrCodeEngineMissing
			}
		}
		if hasDRM {
			want = protocol.ErrCodeDRMProtected
		}
		if code != want {
			t.Fatalf("code %s want %s for %q", code, want, s)
		}
		if code == protocol.ErrCodeYtdlpError && msg != s {
			t.Fatalf("unrecognised failure must keep text")
		}
		if code != protocol.ErrCodeYtdlpError && (msg == "" || strings.Contains(msg, s) && s != "") {
			// recognised failures must not echo raw stderr (it can carry URLs/tokens)
			if strings.Contains(msg, s) && len(s) > 3 {
				t.Fatalf("friendly message echoes stderr")
			}
		}
		// monotone: appending text to a DRM string keeps DRM
		if hasDRM {
			if c2, _ := ClassifyFailure(s + " http error 401 sign in to"); c2 != protocol.ErrCodeDRMProtected {
				t.Fatalf("DRM lost after append")
			}
		}
	})
}

// ---------------------------------------------------------------- flags

var propDenied = DeniedFlags

// J-F1: every denylisted flag is rejected in every enumerated spelling. Exhaustive over
// 10 flags x 12 mutations x 4 contexts (prefix/suffix tokens).
func TestPropDenylistExactFormsExhaustive(t *testing.T) {
	n := 0
	for _, d := range propDenied {
		muts := []string{
			d, strings.ToUpper(d), strings.Title(d), d + "=x", d + "=", strings.ToUpper(d) + "=X",
			`"` + d + `"`, `'` + d + `'`, d[:2] + `"` + d[2:] + `"`, d[:1] + `\` + d[1:], "\t" + d, d + "\n",
		}
		for _, m := range muts {
			for _, ctx := range []string{"%s", "--embed-thumbnail %s", "%s val", "--a 'b c' %s --z"} {
				n++
				in := fmt.Sprintf(ctx, m)
				if _, err := ValidateCustomFlags(in); err == nil {
					t.Fatalf("denied flag accepted: %q", in)
				}
				spec := &protocol.CanonicalJobSpec{JobID: "j", URL: "https://h/x", CustomFlags: in}
				if _, err := BuildArgs(spec, "", ""); err == nil {
					t.Fatalf("BuildArgs accepted: %q", in)
				}
			}
		}
	}
	t.Logf("enumerated %d inputs", n)
}

// J-F2 (COUNTEREXAMPLE, verified against real yt-dlp 2026.11.23 option parsing, see report):
// yt-dlp accepts unambiguous long-option prefixes and attached short values; the denylist is exact-match only.
func TestPropDenylistBypass(t *testing.T) {
	bypass := []string{
		"--exec-b 'touch /tmp/x'", "--exec-before-d 'touch /tmp/x'", "--batch-f /etc/hostname", "-a/etc/hostname",
		"--load-info /x", "--postprocessor-a x:y", "--plugin-d /x",
		"--external-downloader /bin/sh", "--downloader /bin/sh", "--netrc-cmd id",
	}
	for _, in := range bypass {
		if _, err := ValidateCustomFlags(in); err == nil {
			t.Errorf("ACCEPTED (dangerous in yt-dlp): %s", in)
		}
	}
}

// J-F3: tokenizer round trip for non-empty tokens (random).
func propEscape(tok string) string {
	var sb strings.Builder
	for _, r := range tok {
		if r == '\\' || r == '"' || r == '\'' || unicode.IsSpace(r) {
			sb.WriteByte('\\')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func TestPropTokenizeRoundTrip(t *testing.T) {
	rng := propRand(t)
	alpha := []rune("ab-= \t\"'\\é\u00a0日")
	for i := 0; i < 30000; i++ {
		var toks []string
		for k, n := 0, rng.Intn(5); k < n; k++ {
			var rs []rune
			for j, m := 0, 1+rng.Intn(6); j < m; j++ {
				rs = append(rs, alpha[rng.Intn(len(alpha))])
			}
			toks = append(toks, string(rs))
		}
		if n := len(toks); n > 0 && unicode.IsSpace([]rune(toks[n-1])[len([]rune(toks[n-1]))-1]) {
			continue // trailing escaped whitespace: known bug J-13, tested separately
		}
		var parts []string
		for _, tk := range toks {
			parts = append(parts, propEscape(tk))
		}
		got, err := TokenizeFlags(strings.Join(parts, " "))
		if err != nil || len(got) != len(toks) {
			t.Fatalf("toks=%q got=%q err=%v", toks, got, err)
		}
		for j := range toks {
			if got[j] != toks[j] {
				t.Fatalf("toks=%q got=%q", toks, got)
			}
		}
	}
}

func FuzzPropTokenize(f *testing.F) {
	f.Add(`--a "b c" 'd' \e`)
	f.Fuzz(func(t *testing.T, s string) {
		toks, err := TokenizeFlags(s)
		if err != nil {
			if err != ErrUnmatchedQuote || !strings.ContainsAny(s, `"'`) {
				t.Fatalf("unexpected error %v", err)
			}
			return
		}
		for _, tk := range toks {
			// An empty argument exists only when it was written as an explicit empty quote ("" or ''):
			// dropping it (the old behaviour, J-2) shifts every following token onto the wrong flag.
			if tk == "" && !strings.ContainsAny(s, `"'`) {
				t.Fatalf("empty token from %q", s)
			}
		}
		// validation never accepts what the denylist names exactly
		if vt, err := ValidateCustomFlags(s); err == nil {
			for _, tk := range vt {
				name := strings.SplitN(strings.ToLower(tk), "=", 2)[0]
				for _, d := range propDenied {
					if name == d {
						t.Fatalf("denied %q accepted from %q", tk, s)
					}
				}
			}
		}
	})
}

// KNOWN BUG J-2 (low): a quoted empty argument is silently dropped (flags.go: current.Len() > 0 guard).
func TestPropTokenizeKeepsEmptyArg(t *testing.T) {
	toks, _ := TokenizeFlags(`--x "" --y`)
	if len(toks) != 3 {
		t.Fatalf("got %q", toks)
	}
}

// KNOWN BUG J-3 (low, Windows users): backslash is an escape even outside quotes, so Windows paths are mangled.
func TestPropTokenizeWindowsPath(t *testing.T) {
	propKnownBug(t, "J-3", `C:\Users\me becomes C:Usersme`)
	toks, _ := TokenizeFlags(`--paths C:\Users\me`)
	if len(toks) != 2 || toks[1] != `C:\Users\me` {
		t.Fatalf("got %q", toks)
	}
}

// KNOWN BUG J-13 (low): TokenizeFlags starts with strings.TrimSpace(input), which also strips an ESCAPED trailing space,
// so `--title foo\ ` yields "foo\" (backslash kept) instead of "foo " (flags.go, first statement of TokenizeFlags).
func TestPropTokenizeEscapedTrailingSpace(t *testing.T) {
	propKnownBug(t, "J-13", "escaped trailing whitespace is trimmed before tokenizing")
	toks, _ := TokenizeFlags("a\\ ")
	if len(toks) != 1 || toks[0] != "a " {
		t.Fatalf("got %q", toks)
	}
}

// ---------------------------------------------------------------- BuildArgs

var propNoArg = map[string]bool{"--newline": true, "--progress": true, "--no-warnings": true, "--yes-playlist": true, "--no-playlist": true, "-x": true}
var propOneArg = map[string]bool{"--js-runtimes": true, "--remote-components": true, "--ffmpeg-location": true, "--cookies": true,
	"--user-agent": true, "--referer": true, "--add-header": true, "--playlist-items": true, "-o": true, "--audio-format": true,
	"--audio-quality": true, "-f": true, "--merge-output-format": true}

// propParseArgs checks args fit the grammar produced by BuildArgs (no custom flags): returns "" if OK.
func propParseArgs(args []string, url string) string {
	if len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != url {
		return "does not end with -- URL"
	}
	body := args[:len(args)-2]
	for i := 0; i < len(body); i++ {
		switch {
		case propNoArg[body[i]]:
		case propOneArg[body[i]]:
			i++
			if i >= len(body) {
				return "flag without value " + body[i-1]
			}
		default:
			return fmt.Sprintf("unexpected argv element %q at %d", body[i], i)
		}
	}
	return ""
}

// J-B1: for any spec field contents (no custom flags) every argv element is a known flag, a value of a one-arg flag, or the final URL.
// Hence BuildArgs introduces no shell, no unknown option, and a hostile UA/Referer/Origin/items/URL cannot add an option.
func TestPropBuildArgsGrammarRandom(t *testing.T) {
	rng := propRand(t)
	junk := []string{"", "--exec", "-a", "x y", "--", "-o", "; rm -rf /", "$(id)", "`id`", "\n--exec\n", "~", "~root", "%(title)s", "a/../b", "é"}
	pick := func() string { return junk[rng.Intn(len(junk))] }
	for i := 0; i < 20000; i++ {
		spec := &protocol.CanonicalJobSpec{JobID: "j", URL: "https://h/" + pick(), Format: []string{"mp4", "mp3", pick()}[rng.Intn(3)],
			Quality: []string{"best", "1080p", "720p", "320", "192", "128", pick()}[rng.Intn(7)], OutputDir: pick(), Playlist: rng.Intn(2) == 0,
			PlaylistItems: pick(), Subfolder: rng.Intn(2) == 0, UserAgent: pick(), Referer: pick(), Origin: pick()}
		args, err := BuildArgs(spec, pick(), pick())
		if err != nil {
			t.Fatalf("%+v: %v", *spec, err)
		}
		if bad := propParseArgs(args, spec.URL); bad != "" {
			t.Fatalf("%s: spec=%+v args=%q", bad, *spec, args)
		}
	}
}

func FuzzPropBuildArgsGrammar(f *testing.F) {
	f.Add("https://h/x", "ua", "ref", "org", "1-3", "/tmp/o", "mp4", "1080p", true, true)
	f.Fuzz(func(t *testing.T, u, ua, ref, org, items, out, format, quality string, pl, sub bool) {
		spec := &protocol.CanonicalJobSpec{JobID: "j", URL: u, Format: format, Quality: quality, OutputDir: out,
			Playlist: pl, PlaylistItems: items, Subfolder: sub, UserAgent: ua, Referer: ref, Origin: org}
		args, err := BuildArgs(spec, "", "")
		if err != nil {
			return
		}
		if bad := propParseArgs(args, u); bad != "" {
			t.Fatalf("%s: args=%q", bad, args)
		}
	})
}

// J-B2: with arbitrary custom flags, success implies the custom tokens are exactly Tokenize(flags) and none is denylisted (exact),
// and the argv still ends with "-- URL".
func FuzzPropBuildArgsCustom(f *testing.F) {
	f.Add("--embed-thumbnail --sub-langs en")
	f.Add(`--exec "id"`)
	f.Fuzz(func(t *testing.T, flags string) {
		spec := &protocol.CanonicalJobSpec{JobID: "j", URL: "https://h/x", CustomFlags: flags}
		args, err := BuildArgs(spec, "", "")
		toks, terr := TokenizeFlags(flags)
		if terr != nil {
			if err == nil {
				t.Fatal("tokenizer error swallowed")
			}
			return
		}
		if err != nil {
			return
		}
		if args[len(args)-2] != "--" || args[len(args)-1] != "https://h/x" {
			t.Fatalf("tail wrong: %q", args)
		}
		body := args[:len(args)-2]
		if len(body) < len(toks) {
			t.Fatal("custom tokens missing")
		}
		tail := body[len(body)-len(toks):]
		for i, tk := range toks {
			if tail[i] != tk {
				t.Fatalf("custom token %d altered: %q vs %q", i, tail[i], tk)
			}
			name := strings.SplitN(strings.ToLower(tk), "=", 2)[0]
			for _, d := range propDenied {
				if name == d {
					t.Fatalf("denylisted %q emitted", tk)
				}
			}
		}
	})
}

// KNOWN (design) J-4: output dir "containment" does not exist: a custom -o / --paths overrides the template that BuildArgs built.
func TestPropOutputContainment(t *testing.T) {
	spec := &protocol.CanonicalJobSpec{JobID: "j", URL: "https://h/x", OutputDir: "/tmp/prop-out", CustomFlags: "-o /etc/cron.d/%(title)s"}
	args, err := BuildArgs(spec, "", "")
	if err != nil {
		return
	}
	for i, a := range args {
		if a == "-o" && !strings.HasPrefix(args[i+1], "/tmp/prop-out") {
			t.Fatalf("output template escapes the output dir: %q", args[i+1])
		}
	}
}

// Characterisation: `~name` expands to $HOME/name (not to name's home).
func TestPropTildeUserExpansion(t *testing.T) {
	t.Setenv("HOME", "/home/prop")
	args, _ := BuildArgs(&protocol.CanonicalJobSpec{JobID: "j", URL: "https://h/x", OutputDir: "~root/v"}, "", "")
	for i, a := range args {
		if a == "-o" {
			if args[i+1] != "/home/prop/root/v/%(title)s.%(ext)s" {
				t.Fatalf("got %q", args[i+1])
			}
			return
		}
	}
	t.Fatal("no -o")
}

// ---------------------------------------------------------------- progress parser

func FuzzPropParseProgress(f *testing.F) {
	for _, s := range []string{"[download]  42.5% of ~  25.00MiB at    4.20MiB/s ETA 00:18", "[download] Downloading item 3 of 12",
		`[Merger] Merging formats into "a.mp4"`, "[download] Destination: x", "[download] a has already been downloaded", "[download] 1e400% of 1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		p := ParseProgressLine(line)
		if math.IsNaN(p.Percent) || math.IsInf(p.Percent, 0) || p.Percent < 0 {
			t.Fatalf("bad percent %v for %q", p.Percent, line)
		}
		if p.ItemIndex < 0 || p.ItemTotal < 0 {
			t.Fatalf("negative item for %q", line)
		}
		if p.HasFilename && p.Filename == "" {
			t.Fatalf("empty filename for %q", line)
		}
		if p.HasProgress && p.Status == "" && p.Percent != 100 {
			t.Fatalf("progress without status for %q: %+v", line, p)
		}
		if _, err := json.Marshal(p); err != nil {
			t.Fatalf("not JSON-encodable: %v", err)
		}
	})
}

// KNOWN BUG J-5 (low): percent is not clamped; "[download] 500.0% of 1MiB" yields 500 which is forwarded to the UI.
func TestPropProgressPercentClamped(t *testing.T) {
	if p := ParseProgressLine("[download] 500.0% of 1.00MiB at 1MiB/s ETA 00:01"); p.Percent > 100 {
		t.Fatalf("percent %v", p.Percent)
	}
}

// Exhaustive over percents 0.0..100.0 step 0.1: parsed exactly (numeric round trip).
func TestPropProgressPercentExhaustive(t *testing.T) {
	for i := 0; i <= 1000; i++ {
		s := strconv.FormatFloat(float64(i)/10, 'f', 1, 64)
		p := ParseProgressLine("[download]  " + s + "% of 10.00MiB at 1.00MiB/s ETA 00:01")
		want, _ := strconv.ParseFloat(s, 64)
		if !p.HasProgress || p.Percent != want || p.Speed != "1.00MiB/s" || p.ETA != "00:01" {
			t.Fatalf("%s => %+v", s, p)
		}
	}
}

// ---------------------------------------------------------------- Manager

type propMgr struct {
	m    *Manager
	w    *protocol.Writer
	buf  *propBuf
	log  string
	dir  string
	hi   int // highest concurrency ever configured
	subm []string
}

func propNewMgr(t *testing.T, withStore bool) *propMgr {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "starts.log")
	t.Setenv("PROP_LOG", logPath)
	var store *storage.StateStore
	if withStore {
		var err error
		if store, err = storage.NewStateStore(t.TempDir(), 50); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(store)
	m.ytdlpPath = propFake(t, propScenarioScript) // pre-set => EnsureEngines (network) is never called
	buf := &propBuf{}
	return &propMgr{m: m, w: protocol.NewWriter(buf, 0), buf: buf, log: logPath, dir: t.TempDir(), hi: 1}
}

func (p *propMgr) start(t *testing.T, id, url string) {
	t.Helper()
	req := &protocol.StartRequest{JobID: id, URL: url, OutputDir: p.dir}
	if err := p.m.HandleStart(context.Background(), req, p.w, propLogger()); err != nil {
		t.Fatalf("start %s: %v", id, err)
	}
	p.subm = append(p.subm, id)
}

func (p *propMgr) setConc(t *testing.T, n int) {
	t.Helper()
	if err := p.m.HandleSetConcurrency(context.Background(), n, p.w, propLogger()); err != nil {
		t.Fatal(err)
	}
	c := n
	if c < 1 {
		c = 1
	} else if c > 3 {
		c = 3
	}
	if c > p.hi {
		p.hi = c
	}
}

func (p *propMgr) idle() bool {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	return len(p.m.queue) == 0 && len(p.m.activeCancels) == 0 && len(p.m.pending) == 0
}

func (p *propMgr) waitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !p.idle() {
		if time.Now().After(deadline) {
			t.Fatal("manager never became idle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// sampler checks manager-internal invariants under the lock until stop is closed; returns violations.
func (p *propMgr) sample(stop <-chan struct{}, fixed int, viol chan<- string) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		p.m.mu.Lock()
		run, q, conc := len(p.m.activeCancels), len(p.m.queue), p.m.concurrency
		p.m.mu.Unlock()
		switch {
		case conc < 1 || conc > 3:
			viol <- fmt.Sprintf("concurrency out of 1..3: %d", conc)
		case fixed > 0 && run > fixed:
			viol <- fmt.Sprintf("running %d > fixed concurrency %d", run, fixed)
		case q > 0 && run < conc && fixed > 0:
			viol <- fmt.Sprintf("not work-conserving: queue=%d running=%d concurrency=%d", q, run, conc)
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// J-M1..M6 randomized scenarios. mode "fixed": concurrency never changes; mode "dynamic": changes (incl. out-of-range) and cancels.
func propScenario(t *testing.T, rng *rand.Rand, dynamic bool) {
	p := propNewMgr(t, true)
	c := 1 + rng.Intn(3)
	p.setConc(t, c)
	fixed := c
	if dynamic {
		fixed = 0
	}
	stop := make(chan struct{})
	viol := make(chan string, 1000)
	var swg sync.WaitGroup
	swg.Add(1)
	go func() { defer swg.Done(); p.sample(stop, fixed, viol) }()

	n := 5 + rng.Intn(10)
	cancelledWhileQueued := map[string]bool{}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("job%d", i)
		kind := "ok"
		if rng.Intn(5) == 0 {
			kind = "fail"
		}
		p.start(t, id, fmt.Sprintf("http://h/%s-%s-%03d", id, kind, 5+rng.Intn(120)))
		if dynamic {
			switch rng.Intn(4) {
			case 0:
				p.setConc(t, rng.Intn(9)-3)
			case 1:
				victim := p.subm[rng.Intn(len(p.subm))]
				p.m.mu.Lock()
				for _, q := range p.m.queue {
					if q.spec.JobID == victim {
						cancelledWhileQueued[victim] = true
					}
				}
				p.m.mu.Unlock()
				_ = p.m.HandleCancel(context.Background(), victim, p.w, propLogger())
			}
		}
	}
	p.waitIdle(t)
	close(stop)
	swg.Wait()
	close(viol)
	for v := range viol {
		t.Errorf("invariant violated: %s", v)
	}

	// exactly one terminal event per accepted job
	term := map[string][]map[string]any{}
	for _, ev := range propEvents(t, p.buf) {
		if propIsTerminalEvent(ev) {
			id, _ := ev["job_id"].(string)
			term[id] = append(term[id], ev)
		}
	}
	started := map[string]int{}
	if data, err := os.ReadFile(p.log); err == nil {
		for _, ln := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if f := strings.Fields(ln); len(f) == 2 {
				started[f[1][strings.LastIndex(f[1], "/")+1:]]++
			}
		}
	}
	for _, id := range p.subm {
		if len(term[id]) != 1 {
			t.Errorf("job %s has %d terminal events: %v", id, len(term[id]), term[id])
		}
	}
	for url, k := range started {
		if k != 1 {
			t.Errorf("%s was started %d times", url, k)
		}
	}
	for id := range cancelledWhileQueued {
		for url := range started {
			if strings.HasPrefix(url, id+"-") {
				t.Errorf("job %s was cancelled while queued but still started", id)
			}
		}
		if ev := term[id]; len(ev) == 1 && ev[0]["state"] != "cancelled" {
			t.Errorf("job %s cancelled while queued but terminal event is %v", id, ev[0])
		}
	}
	// persisted state is terminal for every job, in memory and on disk
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	disk, err := p.m.store.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	for name, recs := range map[string][]*storage.PersistedJob{"memory": p.m.history, "disk": disk} {
		seen := map[string]bool{}
		for _, h := range recs {
			seen[h.JobID] = true
			switch h.State {
			case "completed", "failed", "cancelled":
			default:
				t.Errorf("%s: job %s left in non-terminal state %q", name, h.JobID, h.State)
			}
		}
		for _, id := range p.subm {
			if !seen[id] {
				t.Errorf("%s: job %s missing from history", name, id)
			}
		}
	}
	// A cancel racing with completion must not change an outcome already sent to the browser.
	for _, h := range p.m.history {
		if evs := term[h.JobID]; len(evs) == 1 {
			st, _ := evs[0]["state"].(string)
			isDone := evs[0]["event"] == "job_complete"
			if (isDone && h.State != "completed") || (!isDone && st != h.State) {
				t.Errorf("MISMATCH job %s: event=%v persisted=%s", h.JobID, evs[0], h.State)
			}
		}
	}
}

func TestPropManagerFixedConcurrency(t *testing.T) {
	rng := propRand(t)
	for i := 0; i < 8; i++ {
		propScenario(t, rng, false)
	}
}

func TestPropManagerDynamicConcurrencyAndCancel(t *testing.T) {
	rng := propRand(t)
	for i := 0; i < 8; i++ {
		propScenario(t, rng, true)
	}
}

// J-M7: set_concurrency clamp. Exhaustive over -50..50 plus MinInt/MaxInt; the reported value equals the clamp.
func TestPropSetConcurrencyClampExhaustive(t *testing.T) {
	vals := []int{math.MinInt, math.MaxInt}
	for i := -50; i <= 50; i++ {
		vals = append(vals, i)
	}
	m := NewManager(nil)
	buf := &propBuf{}
	w := protocol.NewWriter(buf, 0)
	for _, v := range vals {
		if err := m.HandleSetConcurrency(context.Background(), v, w, propLogger()); err != nil {
			t.Fatal(err)
		}
		want := v
		if want < 1 {
			want = 1
		}
		if want > 3 {
			want = 3
		}
		if m.concurrency != want {
			t.Fatalf("limit %d => %d want %d", v, m.concurrency, want)
		}
	}
	evs := propEvents(t, buf)
	if len(evs) != len(vals) {
		t.Fatalf("expected one result per call, got %d", len(evs))
	}
}

// J-M8: raising the limit starts waiting jobs immediately; lowering never kills running jobs.
func TestPropRaiseConcurrencyDispatches(t *testing.T) {
	p := propNewMgr(t, false)
	for i := 0; i < 4; i++ {
		p.start(t, fmt.Sprintf("r%d", i), fmt.Sprintf("http://h/r%d-ok-300", i))
	}
	p.m.mu.Lock()
	if len(p.m.activeCancels) != 1 || len(p.m.queue) != 3 {
		t.Fatalf("running=%d queue=%d", len(p.m.activeCancels), len(p.m.queue))
	}
	p.m.mu.Unlock()
	p.setConc(t, 3)
	p.m.mu.Lock()
	if len(p.m.activeCancels) != 3 || len(p.m.queue) != 1 {
		t.Fatalf("after raise: running=%d queue=%d", len(p.m.activeCancels), len(p.m.queue))
	}
	p.m.mu.Unlock()
	p.setConc(t, 1) // lowering: running stays 3 until they finish
	p.m.mu.Lock()
	if len(p.m.activeCancels) != 3 {
		t.Fatalf("lowering killed jobs: running=%d", len(p.m.activeCancels))
	}
	p.m.mu.Unlock()
	p.waitIdle(t)
}

// J-6 (fixed): a second start with a live job_id used to be accepted, overwriting the cancel handle (the first run could
// no longer be cancelled) and producing two terminal events for one id. It is now refused with a protocol_error that
// does NOT carry the job_id as a job event, so the browser never marks the original, still-running job as failed.
func TestPropDuplicateJobID(t *testing.T) {
	p := propNewMgr(t, false)
	p.setConc(t, 2)
	p.start(t, "dup", "http://h/dup-ok-400")

	// duplicate while running
	req := &protocol.StartRequest{RequestID: "req-dup", JobID: "dup", URL: "http://h/dup-ok-400", OutputDir: p.dir}
	if err := p.m.HandleStart(context.Background(), req, p.w, propLogger()); err == nil {
		t.Fatal("duplicate job id was accepted")
	}
	p.m.mu.Lock()
	run := len(p.m.activeCancels)
	p.m.mu.Unlock()
	if run != 1 {
		t.Errorf("a refused duplicate changed the books: running=%d, want 1", run)
	}

	// duplicate while the original waits in the queue
	p.setConc(t, 1)
	p.start(t, "wait-a", "http://h/a-ok-300")
	p.start(t, "queued", "http://h/b-ok-100")
	req = &protocol.StartRequest{RequestID: "req-dup2", JobID: "queued", URL: "http://h/b-ok-100", OutputDir: p.dir}
	if err := p.m.HandleStart(context.Background(), req, p.w, propLogger()); err == nil {
		t.Error("duplicate of a queued job was accepted")
	}

	p.waitIdle(t)
	terminal := map[string]int{}
	sawProtoErr := 0
	for _, ev := range propEvents(t, p.buf) {
		if propIsTerminalEvent(ev) {
			terminal[fmt.Sprint(ev["job_id"])]++
		}
		if ev["event"] == "protocol_error" && (ev["request_id"] == "req-dup" || ev["request_id"] == "req-dup2") {
			sawProtoErr++
		}
	}
	for id, n := range terminal {
		if n != 1 {
			t.Errorf("job %q got %d terminal events, want exactly 1", id, n)
		}
	}
	if sawProtoErr != 2 {
		t.Errorf("expected 2 protocol_error replies for the refused duplicates, saw %d", sawProtoErr)
	}
}

// KNOWN (low) J-7: history is capped at 50 by saveJobLocked; the oldest records are the first RUNNING/queued jobs, so a live job drops out of history.
func TestPropLiveJobEvictedFromHistory(t *testing.T) {
	p := propNewMgr(t, false)
	p.start(t, "first", "http://h/first-ok-900")
	for i := 0; i < 52; i++ {
		p.start(t, fmt.Sprintf("q%d", i), fmt.Sprintf("http://h/q%d-ok-005", i))
	}
	p.m.mu.Lock()
	_, running := p.m.activeCancels["first"]
	found := false
	for _, h := range p.m.history {
		found = found || h.JobID == "first"
	}
	p.m.mu.Unlock()
	if running && !found {
		t.Errorf("job 'first' is running but absent from history")
	}
	p.waitIdle(t)
}

// ---------------------------------------------------------------- ExecuteJob

func propExec(t *testing.T, ctx context.Context, script string, spec *protocol.CanonicalJobSpec) (error, []map[string]any) {
	t.Helper()
	bin := propFake(t, script)
	buf := &propBuf{}
	if spec.OutputDir == "" {
		spec.OutputDir = t.TempDir()
	}
	err := ExecuteJob(ctx, bin, "", spec, protocol.NewWriter(buf, 0), propLogger())
	return err, propEvents(t, buf)
}

// KNOWN BUG J-8: an already-cancelled context is reported as YTDLP_ERROR/failed ("Failed to start yt-dlp: context canceled")
// instead of CANCELLED, because the ctx check happens only after cmd.Wait (runner.go cmd.Start error branch).
func TestPropExecuteJobCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, evs := propExec(t, ctx, "exit 0\n", &protocol.CanonicalJobSpec{JobID: "c", URL: "https://h/x"})
	if len(evs) != 1 || evs[0]["state"] != "cancelled" || evs[0]["code"] != protocol.ErrCodeCancelled {
		t.Fatalf("events: %v", evs)
	}
}

// J-E1: success => exactly one job_complete, no job_error; failure => exactly one job_error with classified code and no complete.
func TestPropExecuteJobTerminalEventsExactlyOne(t *testing.T) {
	err, evs := propExec(t, context.Background(), "echo '[download] Destination: /a/b/c.mp4'\nexit 0\n", &protocol.CanonicalJobSpec{JobID: "s", URL: "https://h/x"})
	if err != nil || len(evs) != 1 || evs[0]["event"] != "job_complete" || evs[0]["filename"] != "c.mp4" {
		t.Fatalf("success: err=%v events=%v", err, evs)
	}
	// failure without stderr: generic message, YTDLP_ERROR, exactly one job_error
	err, evs = propExec(t, context.Background(), "exit 1\n", &protocol.CanonicalJobSpec{JobID: "f", URL: "https://h/x"})
	if err == nil || ErrorCode(err) != protocol.ErrCodeYtdlpError || len(evs) != 1 || evs[0]["event"] != "job_error" {
		t.Fatalf("failure: err=%v events=%v", err, evs)
	}
}

// J-E1b: stderr text drives the classified code end-to-end. Gated because ANY stderr output trips the J-12 data race under -race.
func TestPropExecuteJobClassifiedStderr(t *testing.T) {
	if os.Getenv("PROP_STDERR") != "1" {
		t.Skip("set PROP_STDERR=1 (not under -race: stderr use trips known race J-12)")
	}
	for _, c := range []struct{ stderr, code string }{
		{"HTTP Error 401: Unauthorized", protocol.ErrCodeAuthRequired},
		{"This video is DRM protected", protocol.ErrCodeDRMProtected},
		{"boom", protocol.ErrCodeYtdlpError},
	} {
		err, evs := propExec(t, context.Background(), "echo '"+c.stderr+"' >&2\nexit 1\n", &protocol.CanonicalJobSpec{JobID: "f", URL: "https://h/x"})
		time.Sleep(50 * time.Millisecond)
		if err == nil || ErrorCode(err) != c.code || len(evs) != 1 || evs[0]["event"] != "job_error" || evs[0]["code"] != c.code {
			t.Fatalf("%q: err=%v events=%v", c.stderr, err, evs)
		}
	}
}

// J-E2: BuildArgs' -o directory and the output_dir reported in job_complete agree for every OutputDir in this list (HOME isolated).
func TestPropOutputDirConsistent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, od := range []string{"~", "~/a/b", "~root", "rel/dir", "./x/../y", filepath.Join(t.TempDir(), "abs")} {
		argvFile := filepath.Join(t.TempDir(), "argv")
		script := fmt.Sprintf("printf '%%s\\n' \"$@\" > %q\necho '[download] Destination: f.mp4'\n", argvFile)
		err, evs := propExec(t, context.Background(), script, &protocol.CanonicalJobSpec{JobID: "o", URL: "https://h/x", OutputDir: od})
		if err != nil || len(evs) != 1 {
			t.Fatalf("%q: %v %v", od, err, evs)
		}
		argv, _ := os.ReadFile(argvFile)
		lines := strings.Split(string(argv), "\n")
		tmpl := ""
		for i, l := range lines {
			if l == "-o" {
				tmpl = lines[i+1]
			}
		}
		if got, want := filepath.Dir(tmpl), evs[0]["output_dir"]; got != want {
			t.Errorf("OutputDir %q: yt-dlp writes to %q, event reports %q", od, got, want)
		}
	}
}

// J-E3: cookies are passed by file path only, file is 0600 during the run and removed afterwards; no cookie text in argv.
func TestPropCookieFileLifecycle(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	rec := filepath.Join(t.TempDir(), "rec")
	script := fmt.Sprintf(`prev=""; for a in "$@"; do if [ "$prev" = "--cookies" ]; then stat -c %%a "$a" > %q; cat "$a" >> %q; fi; echo "$a" >> %q.argv; prev="$a"; done
echo '[download] Destination: f.mp4'
`, rec, rec, rec)
	secret := "SECRETVALUE123"
	err, _ := propExec(t, context.Background(), script, &protocol.CanonicalJobSpec{JobID: "ck", URL: "https://h/x", Cookies: ".h\tTRUE\t/\tFALSE\t0\tsid\t" + secret + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(rec)
	if !strings.HasPrefix(string(data), "600\n") || !strings.Contains(string(data), secret) {
		t.Fatalf("cookie file not 0600 or not readable during run: %q", data)
	}
	argv, _ := os.ReadFile(rec + ".argv")
	if strings.Contains(string(argv), secret) {
		t.Fatal("cookie value leaked into argv")
	}
	left, _ := filepath.Glob(filepath.Join(tmp, "*"))
	for _, l := range left {
		if strings.Contains(l, "cookie") {
			t.Errorf("cookie temp file left behind: %s", l)
		}
	}
}

// KNOWN BUG J-9: a job_id containing a path separator makes CreateTemp fail; runner.go logs the error and runs WITHOUT --cookies
// (silent loss of the user's sign-in; the download then fails/degrades as an anonymous request).
func TestPropCookieJobIDWithSlash(t *testing.T) {
	argvFile := filepath.Join(t.TempDir(), "argv")
	script := fmt.Sprintf("printf '%%s\\n' \"$@\" > %q\n", argvFile)
	_, _ = propExec(t, context.Background(), script, &protocol.CanonicalJobSpec{JobID: "a/b", URL: "https://h/x", Cookies: ".h\tTRUE\t/\tFALSE\t0\tsid\tv\n"})
	argv, _ := os.ReadFile(argvFile)
	if !strings.Contains(string(argv), "--cookies") {
		t.Fatalf("started without --cookies; argv=%q", argv)
	}
}

// KNOWN BUG J-10: cancelling while a grandchild of yt-dlp (e.g. ffmpeg) still holds stdout leaves ExecuteJob blocked in scanner.Scan
// until that grandchild exits. Fake: sh spawns `sleep 3`; cancel after 300ms; expected return < 1.5s.
func TestPropCancelLatencyWithGrandchild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan time.Duration, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		t0 := time.Now()
		cancel()
		_ = t0
	}()
	start := time.Now()
	go func() {
		_, _ = propExec(t, ctx, "sleep 3 &\nwait\n", &protocol.CanonicalJobSpec{JobID: "g", URL: "https://h/x"})
		done <- time.Since(start)
	}()
	if d := <-done; d > 1500*time.Millisecond {
		t.Fatalf("ExecuteJob returned %v after start; cancel was requested at 300ms", d)
	}
}

// KNOWN BUG J-11 (low): a single stdout line > 64 KiB (bufio.Scanner default) ends the read loop; yt-dlp then blocks on a full pipe
// and ExecuteJob waits until ctx is cancelled instead of completing.
func TestPropLongStdoutLine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	script := "head -c 70000 /dev/zero | tr '\\0' a; echo\nhead -c 300000 /dev/zero | tr '\\0' b; echo\nexit 0\n"
	err, evs := propExec(t, ctx, script, &protocol.CanonicalJobSpec{JobID: "l", URL: "https://h/x"})
	if err != nil {
		t.Fatalf("job did not complete: %v events=%d", err, len(evs))
	}
}

// Both pipes must keep draining past an oversized record and preserve the next ordinary line.
func TestExecuteJobSkipsOversizedOutputLine(t *testing.T) {
	for _, stream := range []string{"stdout", "stderr"} {
		t.Run(stream, func(t *testing.T) {
			script := fmt.Sprintf("head -c %d /dev/zero; echo\necho '[download] Destination: done.mp4'\n", maxOutputLine+128*1024)
			if stream == "stderr" {
				script = fmt.Sprintf("head -c %d /dev/zero >&2; echo >&2\necho 'ERROR: Login required' >&2; exit 1\n", maxOutputLine+128*1024)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			err, events := propExec(t, ctx, script, &protocol.CanonicalJobSpec{JobID: "lines", URL: "https://h/test"})
			if len(events) != 1 {
				t.Fatalf("events: %v", events)
			}
			if stream == "stdout" {
				if err != nil || events[0]["filename"] != "done.mp4" {
					t.Fatalf("err=%v event=%v", err, events[0])
				}
			} else if err == nil || events[0]["code"] != protocol.ErrCodeAuthRequired {
				t.Fatalf("err=%v event=%v", err, events[0])
			}
		})
	}
}

// KNOWN BUG J-12: stderrLines is appended by a goroutine and read after cmd.Wait with no synchronisation (runner.go). Needs `-race`.
func TestPropStderrDataRace(t *testing.T) {
	for i := 0; i < 50; i++ {
		_, _ = propExec(t, context.Background(), "for i in 1 2 3 4 5 6 7 8; do echo \"ERROR: line $i\" >&2; done\nexit 1\n", &protocol.CanonicalJobSpec{JobID: "r", URL: "https://h/x"})
	}
}

// J-E4 (TESTED-ONLY): progress events are ordered, percent in [0,100] for well-formed yt-dlp output, one terminal event last.
func TestPropProgressEventsWellFormed(t *testing.T) {
	script := `for p in 1.0 20.5 55.5 99.9 100.0; do echo "[download]  $p% of 10.00MiB at 1.00MiB/s ETA 00:01"; done
echo '[download] Destination: z.mp4'
`
	err, evs := propExec(t, context.Background(), script, &protocol.CanonicalJobSpec{JobID: "p", URL: "https://h/x"})
	if err != nil {
		t.Fatal(err)
	}
	if last := evs[len(evs)-1]; last["event"] != "job_complete" {
		t.Fatalf("last event %v", last)
	}
	prev := -1.0
	for _, ev := range evs[:len(evs)-1] {
		pc, _ := ev["percent"].(float64)
		if pc < prev || pc < 0 || pc > 100 {
			t.Fatalf("percent sequence broken: %v after %v", pc, prev)
		}
		prev = pc
	}
}

// A cancel stops yt-dlp's whole process tree, not just its first process. The fake yt-dlp starts a child that
// would, if it outlived the cancel, write a file after we have returned (what the real yt-dlp does with the user's
// cookie jar when its launcher alone is killed). Verified on Linux; Windows uses its own supervision.
func TestPropCancelStopsTheWholeProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are a Unix mechanism")
	}
	marker := filepath.Join(t.TempDir(), "written-after-cancel")
	script := fmt.Sprintf("( trap '' INT; sleep 2; echo leaked > %q ) &\necho '[download]   1.0%% of 1.00MiB at 1.00KiB/s ETA 10:00'\nwait\n", marker)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	_, _ = propExec(t, ctx, script, &protocol.CanonicalJobSpec{JobID: "tree", URL: "https://h/x"})
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("cancel took %v", d)
	}
	time.Sleep(2500 * time.Millisecond) // longer than the child would have needed
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a child of yt-dlp survived the cancel and wrote to disk afterwards")
	}
}
