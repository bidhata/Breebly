package tests

// Regression / property tests for every bug fixed in Breebly's history (see /root/audit/history_bugs.md).
// Run: go test -count=1 -run 'Reg' ./host/tests/        (PROP_SEED=<n> replays a seed)
// Every identifier declared here is prefixed with "reg".

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"breebly/host/internal/appdir"
	"breebly/host/internal/auth"
	"breebly/host/internal/engine"
	"breebly/host/internal/installer"
	"breebly/host/internal/jobs"
	"breebly/host/internal/logging"
	"breebly/host/internal/protocol"
	"breebly/host/internal/storage"
)

// regKnownBug skips a test that documents a real remaining bug unless PROP_KNOWN_BUGS=1.
func regKnownBug(t *testing.T, id, what string) {
	t.Helper()
	if os.Getenv("PROP_KNOWN_BUGS") != "1" {
		t.Skipf("KNOWN BUG %s: %s (set PROP_KNOWN_BUGS=1 to run)", id, what)
	}
}

// regRand returns a seeded RNG and logs the seed (PROP_SEED overrides).
func regRand(t *testing.T) *rand.Rand {
	t.Helper()
	seed := time.Now().UnixNano()
	if s := os.Getenv("PROP_SEED"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			seed = v
		}
	}
	t.Logf("seed=%d (replay with PROP_SEED=%d)", seed, seed)
	return rand.New(rand.NewSource(seed))
}

func regStr(r *rand.Rand, alphabet string, min, max int) string {
	n := min + r.Intn(max-min+1)
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[r.Intn(len(alphabet))]
	}
	return string(b)
}

func regChromeID(r *rand.Rand) string { return regStr(r, "abcdefghijklmnop", 32, 32) }

func regWrite(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

// regRunJob runs jobs.ExecuteJob against a shell-script yt-dlp and returns emitted events, the logger
// output and ExecuteJob's error.
func regRunJob(t *testing.T, script string, spec *protocol.CanonicalJobSpec) ([]map[string]any, string, error) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-yt-dlp.sh")
	regWrite(t, bin, []byte("#!/bin/sh\n"+script), 0o755)
	if spec.OutputDir == "" {
		spec.OutputDir = filepath.Join(dir, "out")
	}
	var out, logBuf bytes.Buffer
	w := protocol.NewWriter(&out, 0)
	logger := logging.NewLogger(&logBuf, logging.LevelDebug)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := jobs.ExecuteJob(ctx, bin, "", spec, w, logger)
	rd := protocol.NewReader(&out, 0)
	var evs []map[string]any
	for {
		msg, e := rd.ReadMessage()
		if e != nil {
			break
		}
		var m map[string]any
		_ = json.Unmarshal(msg, &m)
		evs = append(evs, m)
	}
	return evs, logBuf.String(), err
}

func regErrEvent(evs []map[string]any) map[string]any {
	for _, e := range evs {
		if e["event"] == "job_error" {
			return e
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Bug 1: login-blocked downloads were reported as generic YTDLP_ERROR (uncommitted tree)
// ---------------------------------------------------------------------------------------------

var regAuthTexts = []string{
	"ERROR: unable to download video data: HTTP Error 401: Unauthorized",
	"ERROR: [youtube] abc: Sign in to confirm you're not a bot",
	"ERROR: [youtube] abc: Private video. Sign in if you've been granted access to this video",
	"ERROR: [youtube] abc: This video is private",
	"ERROR: [youtube] abc: Join this channel to get access to members-only content like this video",
	"ERROR: [vimeo] 1: This video requires authentication",
	"ERROR: [site] Login required",
	"ERROR: [site] This is a members only video",
	"ERROR: [generic] Use --cookies-from-browser or --cookies for the authentication",
}

var regDRMTexts = []string{
	"ERROR: [youtube] abc: This video is DRM protected",
	"ERROR: [site] The site is DRM-protected",
	"ERROR: [site] This video has DRM",
	"ERROR: [site] Widevine license required",
}

var regOtherTexts = []string{
	"WARNING: Widevine may be present\nERROR: No playable formats found",
	"ERROR: [site] DRM is not supported",
	"ERROR: unable to download video data: HTTP Error 403: Forbidden",
	"ERROR: HTTP Error 403: Forbidden",
	"ERROR: HTTP Error 404: Not Found",
	"ERROR: HTTP Error 429: Too Many Requests",
	"ERROR: [youtube] abc: Requested format is not available",
	"ERROR: [generic] Unsupported video codec",
	"ERROR: [generic] Unable to extract video title",
}

func regNoise(r *rand.Rand) string { return regStr(r, "xyz 012\n.", 0, 30) } // no 'd': cannot form "drm"

func regCase(r *rand.Rand, s string) string {
	switch r.Intn(3) {
	case 0:
		return strings.ToUpper(s)
	case 1:
		return strings.ToLower(s)
	}
	return s
}

func TestRegClassifyFailure(t *testing.T) {
	r := regRand(t)
	for i := 0; i < 600; i++ {
		noiseA, noiseB := regNoise(r), regNoise(r)
		auth := regCase(r, regAuthTexts[r.Intn(len(regAuthTexts))])
		drm := regCase(r, regDRMTexts[r.Intn(len(regDRMTexts))])
		other := regOtherTexts[r.Intn(len(regOtherTexts))]

		if code, msg := jobs.ClassifyFailure(noiseA + auth + noiseB); code != protocol.ErrCodeAuthRequired || msg == "" {
			t.Fatalf("auth text %q => %q", auth, code)
		}
		if code, _ := jobs.ClassifyFailure(noiseA + drm + noiseB); code != protocol.ErrCodeDRMProtected {
			t.Fatalf("drm text %q => %q", drm, code)
		}
		// DRM wins whatever the order
		mix := noiseA + auth + "\n" + drm
		if r.Intn(2) == 0 {
			mix = drm + "\n" + auth + noiseB
		}
		if code, _ := jobs.ClassifyFailure(mix); code != protocol.ErrCodeDRMProtected {
			t.Fatalf("DRM must win over sign-in, got %q for %q", code, mix)
		}
		// 403 and other failures are NOT a login: generic code, original text kept
		in := noiseA + other + noiseB
		if code, msg := jobs.ClassifyFailure(in); code != protocol.ErrCodeYtdlpError || msg != in {
			t.Fatalf("%q must stay YTDLP_ERROR with original text, got %q / %q", other, code, msg)
		}
	}
}

func TestRegErrorCodeHelper(t *testing.T) {
	for _, c := range []string{protocol.ErrCodeAuthRequired, protocol.ErrCodeDRMProtected, protocol.ErrCodeYtdlpError, "X"} {
		if got := jobs.ErrorCode(fmt.Errorf("wrap: %w", &jobs.JobError{Code: c})); got != c {
			t.Fatalf("ErrorCode lost %q -> %q", c, got)
		}
	}
	if jobs.ErrorCode(fmt.Errorf("plain")) != protocol.ErrCodeYtdlpError {
		t.Fatal("plain error must map to YTDLP_ERROR")
	}
}

// End to end: yt-dlp stderr -> job_error event code and the error ExecuteJob returns.
func TestRegExecuteJobReportsAuthRequired(t *testing.T) {
	r := regRand(t)
	cases := []struct {
		texts []string
		want  string
	}{
		{regAuthTexts, protocol.ErrCodeAuthRequired},
		{regDRMTexts, protocol.ErrCodeDRMProtected},
		{regOtherTexts, protocol.ErrCodeYtdlpError},
	}
	for _, c := range cases {
		for i := 0; i < 4; i++ {
			text := c.texts[r.Intn(len(c.texts))]
			// the sleep gives runner.go's stderr goroutine time to drain (see TestRegExecuteJobStderrNotLostKnownBug)
			script := fmt.Sprintf("echo '%s' >&2\nsleep 0.2\nexit 1\n", strings.ReplaceAll(text, "'", "'\\''"))
			evs, _, err := regRunJob(t, script, &protocol.CanonicalJobSpec{JobID: "j" + strconv.Itoa(i), URL: "https://example.com/v"})
			ev := regErrEvent(evs)
			if ev == nil || ev["code"] != c.want {
				t.Fatalf("stderr %q: want job_error code %s, got %v", text, c.want, ev)
			}
			if got := jobs.ErrorCode(err); got != c.want {
				t.Fatalf("stderr %q: returned error code %q, want %s", text, got, c.want)
			}
		}
	}
}

// Fixed bug: runner.go used to read stderr in a goroutine and call cmd.Wait() without waiting for it, so
// the last stderr lines could be lost (and stderrLines was read while still being appended to). A
// fast-failing yt-dlp then yielded "Download failed"/YTDLP_ERROR instead of AUTH_REQUIRED.
func TestRegExecuteJobStderrNotLost(t *testing.T) {
	for i := 0; i < 100; i++ {
		evs, _, _ := regRunJob(t, "echo 'ERROR: HTTP Error 401: Unauthorized' >&2\nexit 1\n", &protocol.CanonicalJobSpec{JobID: "k", URL: "https://example.com/v"})
		if ev := regErrEvent(evs); ev == nil || ev["code"] != protocol.ErrCodeAuthRequired {
			t.Fatalf("run %d: stderr lost, got %v", i, ev)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Historical da80c69 / 5bb3863: format ladder, JS runtimes
// ---------------------------------------------------------------------------------------------

func regArgAfter(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func TestRegFormatLadderNotRestrictedToMP4(t *testing.T) {
	r := regRand(t)
	t.Setenv("PATH", t.TempDir())
	for i := 0; i < 200; i++ {
		q := []string{"best", "1080p", "720p", "", regStr(r, "abc0123", 0, 6)}[r.Intn(5)]
		spec := &protocol.CanonicalJobSpec{URL: "https://e.com/" + regStr(r, "abc", 1, 5), Format: "mp4", Quality: q, OutputDir: t.TempDir()}
		args, err := jobs.BuildArgs(spec, "", "")
		if err != nil {
			t.Fatal(err)
		}
		f, ok := regArgAfter(args, "-f")
		if !ok {
			t.Fatalf("no -f for quality %q", q)
		}
		if strings.Contains(f, "ext=") || strings.Contains(f, "[vcodec") {
			t.Fatalf("quality %q: ladder %q is restricted by container/codec (modern streams are VP9/AV1)", q, f)
		}
		if !strings.HasSuffix(f, "bv*+ba/b") {
			t.Fatalf("quality %q: ladder %q must end in the unrestricted fallback bv*+ba/b", q, f)
		}
		wantCap := map[string]string{"1080p": "height<=1080", "720p": "height<=720"}[q]
		if wantCap != "" && !strings.Contains(f, wantCap) {
			t.Fatalf("quality %q: ladder %q lost its height cap", q, f)
		}
		if wantCap == "" && strings.Contains(f, "height") {
			t.Fatalf("quality %q must not be height capped: %q", q, f)
		}
		if m, _ := regArgAfter(args, "--merge-output-format"); m != "mp4" {
			t.Fatalf("merge format %q", m)
		}
	}
}

func TestRegJSRuntimeFlags(t *testing.T) {
	r := regRand(t)
	names := []string{"deno", "node", "bun", "quickjs"} // documented priority order
	for i := 0; i < 40; i++ {
		binDir := t.TempDir()
		var present []string
		for _, n := range names {
			if r.Intn(2) == 0 {
				regWrite(t, filepath.Join(binDir, n), []byte("#!/bin/sh\n"), 0o755)
				present = append(present, n)
			}
		}
		t.Setenv("PATH", binDir)
		args, err := jobs.BuildArgs(&protocol.CanonicalJobSpec{URL: "https://e.com/v", Format: "mp4", Quality: "best", OutputDir: t.TempDir()}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := regArgAfter(args, "--remote-components"); !ok || v != "ejs:github" {
			t.Fatalf("--remote-components ejs:github missing: %v", args)
		}
		rt, ok := regArgAfter(args, "--js-runtimes")
		if len(present) == 0 {
			if ok {
				t.Fatalf("no runtime installed but --js-runtimes %q passed", rt)
			}
			continue
		}
		if !ok || rt != present[0] {
			t.Fatalf("installed %v: want --js-runtimes %s, got %q (%v)", present, present[0], rt, ok)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Historical 976b969: temp cookie files 0600 + deleted; zero credential leakage in logs
// ---------------------------------------------------------------------------------------------

func TestRegTempCookieFilePermsAndCleanup(t *testing.T) {
	r := regRand(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	m := auth.NewTempCookieManager(nil)
	for i := 0; i < 60; i++ {
		content := "# Netscape\n.a.com\tTRUE\t/\tFALSE\t0\tsid\t" + regStr(r, "abcdef0123456789", 4, 40) + "\n"
		path, cleanup, err := m.WriteTempCookieFile("job"+regStr(r, "xyz", 1, 4), content)
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("cookie file mode %v, want 0600", fi.Mode().Perm())
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Fatal("content mismatch")
		}
		if filepath.Dir(path) != tmp {
			t.Fatalf("cookie file outside TMPDIR: %s", path)
		}
		cleanup()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cookie file still exists after cleanup: %v", err)
		}
	}
	if p, _, _ := m.WriteTempCookieFile("j", " \n\t"); p != "" {
		t.Fatal("blank cookies must not create a file")
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("leftover files: %v", left)
	}
}

func TestRegExecuteJobCookieFileLifecycleAndLogRedaction(t *testing.T) {
	r := regRand(t)
	for _, exit := range []int{0, 1} {
		for i := 0; i < 5; i++ {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			secret := "S3CR3T" + regStr(r, "abcdef0123456789", 12, 24)
			rec := filepath.Join(t.TempDir(), "rec")
			script := fmt.Sprintf(`f=""; while [ $# -gt 0 ]; do if [ "$1" = "--cookies" ]; then f="$2"; fi; shift; done
[ -n "$f" ] || { echo NOCOOKIEFLAG > %[1]s; exit 9; }
stat -c %%a "$f" > %[1]s
echo "Cookie: sid=%[2]s" >&2
printf '.a.com\tTRUE\t/\tFALSE\t0\tsid\t%[2]s\n' >&2
sleep 0.2
exit %[3]d
`, rec, secret, exit)
			spec := &protocol.CanonicalJobSpec{
				JobID: "jc" + strconv.Itoa(i), URL: "https://a.com/v?token=" + secret,
				Cookies: "# Netscape HTTP Cookie File\n.a.com\tTRUE\t/\tFALSE\t0\tsid\t" + secret + "\n",
			}
			_, logs, _ := regRunJob(t, script, spec)
			got, _ := os.ReadFile(rec)
			if strings.TrimSpace(string(got)) != "600" {
				t.Fatalf("yt-dlp saw cookie file mode %q, want 600", got)
			}
			left, _ := os.ReadDir(tmp)
			if len(left) != 0 {
				t.Fatalf("temp cookie file left behind (exit=%d): %v", exit, left)
			}
			if strings.Contains(logs, secret) {
				t.Fatalf("secret leaked in log output:\n%s", logs)
			}
		}
	}
}

func TestRegLogRedactionProperty(t *testing.T) {
	r := regRand(t)
	keys := []string{"token", "access_token", "auth", "signature", "sig", "key", "api_key", "secret", "expires", "pass", "password"}
	for i := 0; i < 400; i++ {
		s := "S3CR3T" + regStr(r, "abcdefghijklmnopqrstuvwxyz0123456789", 10, 30)
		var line string
		switch r.Intn(6) {
		case 0:
			line = "Authorization: Bearer " + s
		case 1:
			line = "authorization: basic " + s
		case 2:
			line = "Cookie: a=1; sid=" + s
		case 3:
			line = "Set-Cookie: sid=" + s + "; Path=/"
		case 4:
			line = ".example.com\tTRUE\t/\tTRUE\t0\tsid\t" + s
		default:
			k := keys[r.Intn(len(keys))]
			if r.Intn(2) == 0 {
				k = strings.ToUpper(k)
			}
			line = "GET https://cdn.example.com/v.m3u8?a=1&" + k + "=" + s + "&b=2 HTTP/1.1"
		}
		line = regNoise(r) + line + regNoise(r)
		var buf bytes.Buffer
		logging.NewLogger(&buf, logging.LevelDebug).Log(logging.LevelInfo, "t", "%s", line)
		if strings.Contains(buf.String(), s) {
			t.Fatalf("secret leaked:\nin:  %q\nout: %q", line, buf.String())
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Historical 9cd4e59: crash recovery -> "interrupted"
// ---------------------------------------------------------------------------------------------

func TestRegCrashRecoveryMarksActiveJobsInterrupted(t *testing.T) {
	r := regRand(t)
	active := map[string]bool{"accepted": true, "queued": true, "downloading": true, "merging": true}
	states := []string{"accepted", "queued", "downloading", "merging", "completed", "failed", "cancelled", "interrupted"}
	for round := 0; round < 25; round++ {
		store, err := storage.NewStateStore(t.TempDir(), 100)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{}
		n := 1 + r.Intn(12)
		for i := 0; i < n; i++ {
			st := states[r.Intn(len(states))]
			id := fmt.Sprintf("job-%d", i)
			want[id] = st
			if err := store.SaveJob(&storage.PersistedJob{JobID: id, State: st, ErrorCode: "KEEP", CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		check := func(label string, got []*storage.PersistedJob) {
			if len(got) != n {
				t.Fatalf("%s: %d jobs, want %d", label, len(got), n)
			}
			for _, j := range got {
				if active[want[j.JobID]] {
					if j.State != "interrupted" || j.ErrorCode != protocol.ErrCodeInterrupted {
						t.Fatalf("%s: job %s was %s, now %s/%s", label, j.JobID, want[j.JobID], j.State, j.ErrorCode)
					}
				} else if j.State != want[j.JobID] || j.ErrorCode != "KEEP" {
					t.Fatalf("%s: finished job %s altered: %s/%s", label, j.JobID, j.State, j.ErrorCode)
				}
			}
		}
		rec, err := store.RecoverInterrupted()
		if err != nil {
			t.Fatal(err)
		}
		check("returned", rec)
		all, _ := store.LoadAll()
		check("persisted", all)
	}
}

func TestRegManagerStartupRecoversInterrupted(t *testing.T) {
	store, _ := storage.NewStateStore(t.TempDir(), 10)
	_ = store.SaveJob(&storage.PersistedJob{JobID: "x", State: "downloading", CreatedAt: time.Now()})
	_ = jobs.NewManager(store)
	all, _ := store.LoadAll()
	if len(all) != 1 || all[0].State != "interrupted" {
		t.Fatalf("NewManager did not recover: %+v", all)
	}
}

// ---------------------------------------------------------------------------------------------
// Bug 5 / Historical 51c55b5: Chrome extension ID pinned by manifest key; allowed_origins
// ---------------------------------------------------------------------------------------------

// regIDFromKey: sha256 of the DER public key, first 16 bytes, each nibble mapped to 'a'..'p'.
func regIDFromKey(b64 string) (string, error) {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	out := make([]byte, 0, 32)
	for _, b := range sum[:16] {
		out = append(out, 'a'+(b>>4), 'a'+(b&0xf))
	}
	return string(out), nil
}

func TestRegDefaultChromeIDMatchesManifestKey(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "extension", "manifest_chrome.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Key == "" {
		t.Fatalf("manifest key missing: %v", err)
	}
	id, err := regIDFromKey(m.Key)
	if err != nil {
		t.Fatal(err)
	}
	if installer.DefaultChromeID != id {
		t.Fatalf("installer.DefaultChromeID=%s but manifest key derives %s", installer.DefaultChromeID, id)
	}
	// derivation sanity over generated keys: always 32 chars in a-p
	r := regRand(t)
	for i := 0; i < 50; i++ {
		k := make([]byte, 20+r.Intn(200))
		r.Read(k)
		got, _ := regIDFromKey(base64.StdEncoding.EncodeToString(k))
		if len(got) != 32 || strings.Trim(got, "abcdefghijklmnop") != "" {
			t.Fatalf("bad derived id %q", got)
		}
	}
}

func regChromeManifestPath(home string) string {
	return filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", installer.HostName+".json")
}

func regReadOrigins(t *testing.T, home string) []string {
	t.Helper()
	data, err := os.ReadFile(regChromeManifestPath(home))
	if err != nil {
		t.Fatal(err)
	}
	var m installer.ChromeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m.AllowedOrigins
}

func TestRegInstallAllowedOrigins(t *testing.T) {
	r := regRand(t)
	for round := 0; round < 40; round++ {
		home := t.TempDir()
		t.Setenv("HOME", home)
		host := filepath.Join(home, "host-bin")
		regWrite(t, host, []byte("x"), 0o755)

		want := map[string]bool{installer.DefaultChromeID: true}

		// comma-separated user IDs, with spaces, empty segments and duplicates
		var given []string
		for i, n := 0, r.Intn(5); i < n; i++ {
			id := regChromeID(r)
			given = append(given, id)
			if r.Intn(3) == 0 {
				given = append(given, id) // duplicate
			}
			want[id] = true
		}
		if r.Intn(3) == 0 {
			given = append(given, installer.DefaultChromeID) // duplicate of the pinned id
		}
		arg := ""
		for _, g := range given {
			arg += []string{"", " ", "  "}[r.Intn(3)] + g + []string{",", " ,", ",,"}[r.Intn(3)]
		}

		// previously registered origins must survive (51c55b5)
		var prev []string
		for i, n := 0, r.Intn(4); i < n; i++ {
			id := regChromeID(r)
			prev = append(prev, "chrome-extension://"+id+"/")
			want[id] = true
		}
		if len(prev) > 0 {
			data, _ := json.Marshal(installer.ChromeManifest{Name: installer.HostName, Type: "stdio", AllowedOrigins: prev})
			regWrite(t, regChromeManifestPath(home), data, 0o644)
		}

		// Browser profiles are never scanned for extensions to whitelist (51c55b5 added that auto-detection; it was
		// removed because the Chrome ID is now pinned and the heuristic could adopt a look-alike extension). Whatever
		// a profile says, neither a Breebly-looking nor a foreign ID may appear in allowed_origins.
		detected, foreign := regChromeID(r), regChromeID(r)
		if r.Intn(2) == 0 {
			prefs := fmt.Sprintf(`{"extensions":{"settings":{"%s":{"name":"Breebly","path":"/x/breebly"},"%s":{"name":"Other"}}}}`, detected, foreign)
			regWrite(t, filepath.Join(home, ".config", "google-chrome", "Default", "Preferences"), []byte(prefs), 0o600)
		}

		if err := installer.Install(installer.InstallOptions{ChromeID: arg, HostBinary: host, TargetOS: "linux"}); err != nil {
			t.Fatal(err)
		}
		origins := regReadOrigins(t, home)
		seen := map[string]bool{}
		for _, o := range origins {
			if !strings.HasPrefix(o, "chrome-extension://") || !strings.HasSuffix(o, "/") {
				t.Fatalf("malformed origin %q", o)
			}
			if seen[o] {
				t.Fatalf("duplicate origin %q in %v", o, origins)
			}
			seen[o] = true
			if !want[strings.TrimSuffix(strings.TrimPrefix(o, "chrome-extension://"), "/")] {
				t.Fatalf("unexpected origin %q", o)
			}
		}
		for _, id := range []string{foreign, detected} {
			if seen["chrome-extension://"+id+"/"] && !want[id] {
				t.Fatalf("extension %s found in the browser profile was allowed", id)
			}
		}
		for id := range want {
			if !seen["chrome-extension://"+id+"/"] {
				t.Fatalf("origin for %s missing from %v (arg=%q)", id, origins, arg)
			}
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Bug 6: legacy data folder migration
// ---------------------------------------------------------------------------------------------

func regTree(t *testing.T, r *rand.Rand, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for i, n := 0, 1+r.Intn(6); i < n; i++ {
		rel := filepath.Join(regStr(r, "abc", 1, 3), regStr(r, "defg", 1, 4)+".dat")
		content := regStr(r, "0123456789abcdef", 0, 50)
		regWrite(t, filepath.Join(root, rel), []byte(content), 0o644)
		files[rel] = content
	}
	return files
}

func regCheckTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, c := range files {
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || string(got) != c {
			t.Fatalf("%s: %q, %v (want %q)", rel, got, err, c)
		}
	}
}

// Legacy data (the pre-rename folder) is merged into the Breebly folder entry by entry, whatever state the Breebly
// folder is in. Properties: (1) nothing already in the Breebly folder is ever changed or removed, (2) no legacy file
// is lost: it ends up at the same path in the Breebly folder, or, if its top-level name collided with something
// already there, it stays untouched in the legacy folder, (3) calling Dir again changes nothing.
func TestRegAppdirMigratesLegacyOnceAndNeverOverwrites(t *testing.T) {
	r := regRand(t)
	top := func(rel string) string { return strings.SplitN(filepath.ToSlash(rel), "/", 2)[0] }
	for round := 0; round < 60; round++ {
		cfg := t.TempDir()
		legacy := filepath.Join(cfg, "universal-video-downloader")
		newDir := filepath.Join(cfg, "Breebly")
		legacyFiles := regTree(t, r, legacy)

		var mine map[string]string
		switch r.Intn(4) {
		case 0: // only legacy exists
		case 1: // Breebly exists with its own data (names may collide with legacy ones)
			mine = regTree(t, r, newDir)
		case 2: // Breebly exists but is empty
			if err := os.MkdirAll(newDir, 0o755); err != nil {
				t.Fatal(err)
			}
		case 3: // migrated once, then the legacy folder reappears with new files
			appdir.Dir(cfg)
			regWrite(t, filepath.Join(newDir, "later.txt"), []byte("new"), 0o644)
			mine = map[string]string{"later.txt": "new"}
			legacyFiles = regTree(t, r, legacy)
		}
		topsBefore := map[string]bool{}
		if ents, err := os.ReadDir(newDir); err == nil {
			for _, e := range ents {
				topsBefore[e.Name()] = true
			}
		}

		if got := appdir.Dir(cfg); got != newDir {
			t.Fatalf("Dir=%s", got)
		}

		regCheckTree(t, newDir, mine)     // (1)
		for rel, c := range legacyFiles { // (2)
			if topsBefore[top(rel)] {
				regCheckTree(t, legacy, map[string]string{rel: c}) // collided: stays put
			} else {
				regCheckTree(t, newDir, map[string]string{rel: c}) // moved
			}
		}
		snap := regSnapshot(t, cfg) // (3)
		appdir.Dir(cfg)
		if again := regSnapshot(t, cfg); again != snap {
			t.Fatalf("a second call changed the tree:\n%s\nvs\n%s", snap, again)
		}
	}
	// fresh install and a plain legacy *file* never create/convert anything
	cfg := t.TempDir()
	regWrite(t, filepath.Join(cfg, "universal-video-downloader"), []byte("file"), 0o644)
	if got := appdir.Dir(cfg); got != filepath.Join(cfg, "Breebly") {
		t.Fatal(got)
	}
	if fi, err := os.Stat(filepath.Join(cfg, "universal-video-downloader")); err != nil || fi.IsDir() {
		t.Fatal("legacy plain file must be left alone")
	}
}

// ---------------------------------------------------------------------------------------------
func regSnapshot(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if info.IsDir() {
			lines = append(lines, rel+"/")
		} else {
			b, _ := os.ReadFile(p)
			lines = append(lines, rel+"="+string(b))
		}
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// Bug 7: engine version cache (exercised through the public DetectEngineStatus)
// ---------------------------------------------------------------------------------------------

func regFakeYtdlp(version string) []byte {
	return []byte("#!/bin/sh\necho p >> \"$REG_PROBE_LOG\"\n" + func() string {
		if version == "" {
			return ":\n"
		}
		return "echo " + version + "\n"
	}())
}

func regProbes(t *testing.T, log string) int {
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "p\n")
}

func TestRegVersionCacheProperty(t *testing.T) {
	r := regRand(t)
	for round := 0; round < 12; round++ {
		cfg, binDir := t.TempDir(), t.TempDir()
		probeLog := filepath.Join(t.TempDir(), "probes")
		t.Setenv("XDG_CONFIG_HOME", cfg)
		t.Setenv("PATH", binDir)
		t.Setenv("REG_PROBE_LOG", probeLog)
		bin := filepath.Join(binDir, "yt-dlp")

		ver := "2024.01." + regStr(r, "0123456789", 2, 2)
		regWrite(t, bin, regFakeYtdlp(ver), 0o755)
		base := time.Now().Add(-time.Hour).Truncate(time.Second)
		_ = os.Chtimes(bin, base, base)

		modelProbes, dirty := 0, true
		for step := 0; step < 14; step++ {
			switch r.Intn(4) {
			case 0: // replace with different size, SAME mtime
				fi, _ := os.Stat(bin)
				nl := len(ver) - 8 // current suffix length
				for nl == len(ver)-8 {
					nl = 3 + r.Intn(3)
				}
				ver = "2025.02." + regStr(r, "0123456789", nl, nl)
				regWrite(t, bin, regFakeYtdlp(ver), 0o755)
				_ = os.Chtimes(bin, fi.ModTime(), fi.ModTime())
				dirty = true
			case 1: // replace with SAME size, different mtime
				nv := []byte(ver)
				for i := len(nv) - 1; i >= len(nv)-2; i-- {
					nv[i] = byte('0' + (int(nv[i]-'0')+1+r.Intn(8))%10)
				}
				if string(nv) == ver {
					continue
				}
				ver = string(nv)
				regWrite(t, bin, regFakeYtdlp(ver), 0o755)
				mt := base.Add(time.Duration(step+1) * time.Minute)
				_ = os.Chtimes(bin, mt, mt)
				dirty = true
			default: // just ask
			}
			st := engine.DetectEngineStatus(context.Background())
			if dirty {
				modelProbes++
				dirty = false
			}
			if st.Ytdlp.Version != ver {
				t.Fatalf("step %d: reported stale version %q, binary says %q", step, st.Ytdlp.Version, ver)
			}
			if got := regProbes(t, probeLog); got != modelProbes {
				t.Fatalf("step %d: %d probes, want %d (cache must hit when unchanged, miss when size or mtime changed)", step, got, modelProbes)
			}
		}
	}
}

func TestRegVersionCacheCorruptIsRebuiltAndEmptyNeverCached(t *testing.T) {
	r := regRand(t)
	cfg, binDir := t.TempDir(), t.TempDir()
	probeLog := filepath.Join(t.TempDir(), "probes")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("PATH", binDir)
	t.Setenv("REG_PROBE_LOG", probeLog)
	bin := filepath.Join(binDir, "yt-dlp")
	cache := filepath.Join(cfg, "Breebly", "engine-versions.json")

	// corrupt caches of many shapes
	for i := 0; i < 15; i++ {
		_ = os.Remove(probeLog)
		regWrite(t, bin, regFakeYtdlp("2024.05.0"+strconv.Itoa(i%10)), 0o755)
		junk := []byte(regStr(r, "{}[]\":,abc \x00\n", 0, 60))
		regWrite(t, cache, junk, 0o644)
		if st := engine.DetectEngineStatus(context.Background()); st.Ytdlp.Version != "2024.05.0"+strconv.Itoa(i%10) {
			t.Fatalf("corrupt cache %q broke detection: %q", junk, st.Ytdlp.Version)
		}
		data, _ := os.ReadFile(cache)
		var v map[string]any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatalf("corrupt cache not rebuilt: %v: %q", err, data)
		}
		engine.DetectEngineStatus(context.Background())
		if regProbes(t, probeLog) != 1 {
			t.Fatalf("rebuilt cache not used: %d probes", regProbes(t, probeLog))
		}
	}

	// empty probe output is never cached: every call probes again, and a later real version shows up
	_ = os.Remove(probeLog)
	_ = os.Remove(cache)
	regWrite(t, bin, regFakeYtdlp(""), 0o755)
	n := 2 + r.Intn(4)
	for i := 0; i < n; i++ {
		if v := engine.DetectEngineStatus(context.Background()).Ytdlp.Version; v != "" {
			t.Fatalf("version %q from an empty probe", v)
		}
	}
	if got := regProbes(t, probeLog); got != n {
		t.Fatalf("empty probe was cached: %d probes for %d calls", got, n)
	}
}

// ---------------------------------------------------------------------------------------------
// Bug 8: setup copies to a stable dir idempotently, no temp files, never self-overwrites
// ---------------------------------------------------------------------------------------------

func regDirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var n []string
	for _, e := range ents {
		n = append(n, e.Name())
	}
	sort.Strings(n)
	return n
}

func TestRegCopyToStableDirProperty(t *testing.T) {
	r := regRand(t)
	for round := 0; round < 40; round++ {
		srcDir, dir := t.TempDir(), filepath.Join(t.TempDir(), "stable")
		name := "breebly-" + regStr(r, "abcxyz", 2, 6)
		content := make([]byte, r.Intn(200000))
		r.Read(content)
		src := filepath.Join(srcDir, name)
		regWrite(t, src, content, 0o644)

		dest, err := installer.CopyToStableDir(src, dir)
		if err != nil {
			t.Fatal(err)
		}
		if dest != filepath.Join(dir, name) {
			t.Fatalf("dest %s", dest)
		}
		if got, _ := os.ReadFile(dest); !bytes.Equal(got, content) {
			t.Fatal("copy differs")
		}
		if fi, _ := os.Stat(dest); fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("copied binary not executable: %v", fi.Mode())
		}
		if names := regDirNames(t, dir); len(names) != 1 || names[0] != name {
			t.Fatalf("temp files left / extra files: %v", names)
		}

		// idempotent from the original source
		for i := 0; i < 1+r.Intn(3); i++ {
			if d2, err := installer.CopyToStableDir(src, dir); err != nil || d2 != dest {
				t.Fatalf("repeat copy: %s %v", d2, err)
			}
		}
		if names := regDirNames(t, dir); len(names) != 1 {
			t.Fatalf("repeat copies left files: %v", names)
		}

		// running from the stable dir itself (plain, non-clean path, symlink): the file is never rewritten
		before, _ := os.Stat(dest)
		link := filepath.Join(t.TempDir(), name)
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{dest, filepath.Join(dir, "..", filepath.Base(dir), name), link} {
			d3, err := installer.CopyToStableDir(s, dir)
			if err != nil || d3 != dest {
				t.Fatalf("self copy from %s: %s %v", s, d3, err)
			}
			after, _ := os.Stat(dest)
			if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("binary was rewritten when copying onto itself (from %s)", s)
			}
			if got, _ := os.ReadFile(dest); !bytes.Equal(got, content) {
				t.Fatal("self copy corrupted binary")
			}
		}
		if names := regDirNames(t, dir); len(names) != 1 {
			t.Fatalf("self copies left files: %v", names)
		}
	}
	// failing copy leaves nothing behind
	dir := filepath.Join(t.TempDir(), "stable")
	if _, err := installer.CopyToStableDir(filepath.Join(t.TempDir(), "missing"), dir); err == nil {
		t.Fatal("expected error for missing source")
	}
	if _, err := os.Stat(dir); err == nil {
		if names := regDirNames(t, dir); len(names) != 0 {
			t.Fatalf("failed copy left %v", names)
		}
	}
}

func TestRegSetupIdempotent(t *testing.T) {
	r := regRand(t)
	for round := 0; round < 15; round++ {
		home, xdg := t.TempDir(), t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", xdg)
		content := make([]byte, 1+r.Intn(50000))
		r.Read(content)
		src := filepath.Join(t.TempDir(), "breebly-companion")
		regWrite(t, src, content, 0o755)
		stable := filepath.Join(xdg, "breebly")

		res, err := installer.Setup(installer.InstallOptions{HostBinary: src, TargetOS: "linux"})
		if err != nil {
			t.Fatal(err)
		}
		if res.InstalledPath != filepath.Join(stable, "breebly-companion") || res.ChromeID != installer.DefaultChromeID || res.FirefoxID != installer.DefaultFirefoxID {
			t.Fatalf("unexpected result %+v", res)
		}
		regManifestPath := func() string {
			data, _ := os.ReadFile(regChromeManifestPath(home))
			var m installer.ChromeManifest
			_ = json.Unmarshal(data, &m)
			return m.Path
		}
		// registered manifest points at the stable copy, not the download location
		if got := regManifestPath(); got != res.InstalledPath {
			t.Fatalf("manifest path %q, want %q", got, res.InstalledPath)
		}
		// second run from the original and a third from the installed copy (double-click after install)
		for _, from := range []string{src, res.InstalledPath} {
			res2, err := installer.Setup(installer.InstallOptions{HostBinary: from, TargetOS: "linux"})
			if err != nil || res2.InstalledPath != res.InstalledPath {
				t.Fatalf("setup again: %+v %v", res2, err)
			}
			if got := regManifestPath(); got != res.InstalledPath {
				t.Fatalf("after setup from %s manifest path %q, want %q", from, got, res.InstalledPath)
			}
		}
		if names := regDirNames(t, stable); len(names) != 1 || names[0] != "breebly-companion" {
			t.Fatalf("temp/extra files in stable dir: %v", names)
		}
		if got, _ := os.ReadFile(res.InstalledPath); !bytes.Equal(got, content) {
			t.Fatal("installed binary corrupted")
		}
	}
}

// ---------------------------------------------------------------------------------------------
// Historical 41a7bdf: mock test output must be created inside the temp dir
// ---------------------------------------------------------------------------------------------

func TestRegMockYtdlpWritesOnlyInsideItsTempDir(t *testing.T) {
	r := regRand(t)
	for i := 0; i < 5; i++ {
		dir, cwd := t.TempDir(), t.TempDir()
		if r.Intn(2) == 0 {
			dir = filepath.Join(dir, regStr(r, "ab cd", 1, 6)) // paths with spaces
			_ = os.MkdirAll(dir, 0o755)
		}
		script := createMockYtdlp(t, dir)
		cmd := exec.Command(script)
		cmd.Dir = cwd
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mock failed: %v %s", err, out)
		}
		if names := regDirNames(t, cwd); len(names) != 0 {
			t.Fatalf("mock yt-dlp polluted its working directory: %v", names)
		}
		if _, err := os.Stat(filepath.Join(dir, "mock_sample_video.mp4")); err != nil {
			t.Fatalf("mock output not inside its temp dir: %v", err)
		}
	}
}
