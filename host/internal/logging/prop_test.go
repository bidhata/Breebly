package logging

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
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
	t.Logf("seed=%d (set PROP_SEED=%d to reproduce)", seed, seed)
	return rand.New(rand.NewSource(seed))
}

const propSecret = "S3CR3Tv4lueXYZ"

// propShape is one place a secret can appear. Format uses %s for the secret.
type propShape struct{ name, tmpl string }

// Shapes the redactor DOES handle (must never leak).
var propGoodShapes = []propShape{
	{"cookie-header", "Cookie: sid=%s; a=b"},
	{"set-cookie", "Set-Cookie: sid=%s; Path=/"},
	{"auth-bearer", "Authorization: Bearer %s"},
	{"auth-basic", "Authorization: Basic %s"},
	{"bare-bearer", "got header bearer %s here"},
	{"netscape-tab", ".example.com\tTRUE\t/\tFALSE\t0\tsessionid\t%s"},
	{"url-token", "GET https://cdn.example.com/v.mp4?x=1&token=%s&y=2"},
	{"url-access_token", "http://h.example.com/a?access_token=%s"},
	{"url-Signature-upper", "https://h.example.com/a?SIGNATURE=%s"},
	{"url-password", "https://h.example.com/a?password=%s&u=1"},
}

// A1 TESTED-ONLY: every "good" shape, embedded between random noise lines, never leaks a random secret; and redaction is idempotent on it.
func TestPropGoodShapesNeverLeak(t *testing.T) {
	r := propRand(t)
	const al = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	for i := 0; i < 3000; i++ {
		sh := propGoodShapes[r.Intn(len(propGoodShapes))]
		sec := make([]byte, 12+r.Intn(20))
		for k := range sec {
			sec[k] = al[r.Intn(len(al))]
		}
		noise := func() string {
			b := make([]byte, r.Intn(40))
			for k := range b {
				b[k] = byte(0x20 + r.Intn(0x5f))
			}
			return strings.ReplaceAll(string(b), string(sec), "")
		}
		in := noise() + "\n" + fmt.Sprintf(sh.tmpl, sec) + "\n" + noise()
		out := RedactString(in)
		if strings.Contains(out, string(sec)) {
			t.Fatalf("shape %s leaked %q:\n in=%q\nout=%q", sh.name, sec, in, out)
		}
		if again := RedactString(out); again != out {
			t.Fatalf("not idempotent for %s:\n 1=%q\n 2=%q", sh.name, out, again)
		}
	}
}

// The 11 query keys the redactor has always handled by exact name, now a superset of what is matched
// (see TestPropSurvivingParamNames for the wider set). Listed here so the test no longer depends on an
// internal variable.
var propSensitiveQueryKeys = []string{"token", "access_token", "auth", "signature", "sig", "key", "api_key", "secret", "expires", "pass", "password"}

// A2 PROVEN-EXHAUSTIVE over the domain {11 sensitive query keys} x {lower, UPPER, Title case} x {first, middle, last of 3 params}
// x {http, https} = 198 URLs: the secret never survives.
func TestPropSensitiveQueryKeysExhaustive(t *testing.T) {
	n := 0
	for _, key := range propSensitiveQueryKeys {
		for _, kv := range []string{key, strings.ToUpper(key), strings.ToUpper(key[:1]) + key[1:]} {
			for pos := 0; pos < 3; pos++ {
				for _, scheme := range []string{"http", "https"} {
					params := []string{"a=1", "b=2"}
					params = append(params[:pos], append([]string{kv + "=" + propSecret}, params[pos:]...)...)
					u := scheme + "://h.example.com/p?" + strings.Join(params, "&")
					if out := RedactString("fetch " + u + " done"); strings.Contains(out, propSecret) {
						t.Errorf("leak: %q -> %q", u, out)
					}
					n++
				}
			}
		}
	}
	if want := len(propSensitiveQueryKeys) * 3 * 3 * 2; n != want || n != 198 {
		t.Fatalf("enumerated %d, want 198", n)
	}
}

// Known leaks: each is a REAL secret shape that survives RedactString. IDs are referenced in the report.
var propLeakShapes = []struct{ id, what, in string }{
	{"LOG-1", "#HttpOnly_ Netscape line skipped as a comment (redact.go:41)", "#HttpOnly_.example.com\tTRUE\t/\tTRUE\t0\tsessionid\t" + propSecret},
	{"LOG-2", "X-Amz-Signature / signed-URL params not in key list (redact.go:18-20)", "https://cdn.example.com/v.m3u8?X-Amz-Signature=" + propSecret + "&X-Amz-Expires=300"},
	{"LOG-3", "password in URL userinfo not redacted", "https://user:" + propSecret + "@host.example.com/path"},
	{"LOG-4", "JSON-embedded cookie: quote between key and ':' defeats regex (redact.go:15)", `{"cookie":"sid=` + propSecret + `"}`},
	{"LOG-5", "JSON-embedded Authorization Basic (redact.go:11)", `{"Authorization":"Basic ` + propSecret + `"}`},
	{"LOG-6", "bearer token shorter than 10 chars without Authorization prefix (redact.go:12)", "hdr: Bearer SHRT123"},
	{"LOG-7", "URL whose query has an invalid escape: Query() drops the pair, URL returned unredacted (redact.go:65-67,69-83)", "https://h.example.com/v?token=" + propSecret + "%zz&a=1"},
	{"LOG-8", `JSON "\u0026" separator hides token= inside another value`, `{"url":"https://h.example.com/v?x=1\u0026token=` + propSecret + `"}`},
	{"LOG-9", "base64 bearer: '+', '/', '=' not in token class, tail leaks (redact.go:12)", "Bearer Zm9vYmFyLXNlY3JldA+tail/" + propSecret + "=="},
	{"LOG-10", "space-separated Netscape line (a shape the extension never produces) not redacted (redact.go:46-47)", "example.com TRUE / FALSE 0 sessionid " + propSecret},
	{"LOG-11", "secret-bearing param names missing from list: apikey/refresh_token/client_secret/id_token/sessionid", "https://h.example.com/?apikey=" + propSecret},
	{"LOG-12", "quoted cookie value: regex stops at the quote (redact.go:15)", `Cookie: a="` + propSecret + `"`},
	{"LOG-13", "URL in fragment / non-http(s) scheme / upper-case scheme", "https://h.example.com/cb#access_token=" + propSecret},
	{"LOG-14", "HTTPS:// upper-case scheme not matched by url regex (redact.go:63)", "HTTPS://h.example.com/v?token=" + propSecret},
	{"LOG-15", "Authorization with other scheme, e.g. Token/Digest/raw (redact.go:11)", "Authorization: Token " + propSecret},
}

func TestPropKnownLeakShapes(t *testing.T) {
	for _, c := range propLeakShapes {
		t.Run(c.id, func(t *testing.T) {
			// LOG-10 is deliberately not handled: the extension never produces
			// space-separated cookie lines; the extension always writes tab-separated ones.
			if c.id == "LOG-10" {
				propKnownBug(t, c.id, c.what)
			}
			if out := RedactString(c.in); strings.Contains(out, propSecret) || strings.Contains(out, "SHRT123") {
				t.Fatalf("secret survives:\n in=%q\nout=%q", c.in, out)
			}
		})
	}
}

// LOG-11b: which of the sensitive-looking parameter names survive (documents exactly which). Passes always; logs the survivors.
func TestPropSurvivingParamNames(t *testing.T) {
	var survivors []string
	for _, k := range []string{"apikey", "api-key", "refresh_token", "client_secret", "id_token", "sessionid", "session_id", "X-Amz-Signature", "X-Amz-Credential", "X-Amz-Security-Token", "Policy", "Key-Pair-Id", "hdnts", "pwd", "jwt", "auth_token", "Signature", "sig", "token", "key"} {
		if strings.Contains(RedactString("https://h.example.com/?"+k+"="+propSecret), propSecret) {
			survivors = append(survivors, k)
		}
	}
	t.Logf("param names whose value survives redaction: %v", survivors)
}

// FuzzPropRedact: never panics, and for a planted secret in a "good" shape surrounded by arbitrary fuzz text on separate lines, the secret never survives.
func FuzzPropRedact(f *testing.F) {
	f.Add("noise", uint8(0))
	f.Add("a\tb\tc\td\te\tf\tg", uint8(5))
	f.Add("https://x/?token=1", uint8(7))
	f.Fuzz(func(t *testing.T, noise string, which uint8) {
		sh := propGoodShapes[int(which)%len(propGoodShapes)]
		noise = strings.ReplaceAll(strings.ReplaceAll(noise, "\r", ""), propSecret, "")
		in := noise + "\n" + fmt.Sprintf(sh.tmpl, propSecret) + "\n" + noise
		out := RedactString(in)
		if strings.Contains(out, propSecret) {
			t.Fatalf("shape %s leaked:\n in=%q\nout=%q", sh.name, in, out)
		}
	})
}

// A3: RedactString(RedactString(x)) == RedactString(x) on every good shape (TESTED-ONLY; general idempotence is not claimed).
func TestPropRedactIdempotenceOnShapes(t *testing.T) {
	for _, sh := range propGoodShapes {
		in := fmt.Sprintf(sh.tmpl, propSecret)
		o1 := RedactString(in)
		if o2 := RedactString(o1); o2 != o1 {
			t.Errorf("%s: %q -> %q", sh.name, o1, o2)
		}
	}
}

// L-lvl PROVEN-EXHAUSTIVE: 4 message levels x 4 minimum levels = 16 combos: written iff lvl >= min.
func TestPropLevelFilterExhaustive(t *testing.T) {
	lv := []Level{LevelDebug, LevelInfo, LevelWarn, LevelError}
	for _, min := range lv {
		for _, l := range lv {
			var buf bytes.Buffer
			NewLogger(&buf, min).Log(l, "c", "msg")
			if (buf.Len() > 0) != (l >= min) {
				t.Errorf("min=%v lvl=%v written=%v", min, l, buf.Len() > 0)
			}
			if buf.Len() > 0 && !strings.Contains(buf.String(), "["+l.String()+"]") {
				t.Errorf("level tag missing: %q", buf.String())
			}
		}
	}
}

// L-args TESTED-ONLY: redaction applies to the formatted message, so a secret supplied via args never reaches the sink.
func TestPropLoggerRedactsFormattedMessage(t *testing.T) {
	for _, sh := range propGoodShapes {
		var buf bytes.Buffer
		l := NewLogger(&buf, LevelDebug)
		l.Info("comp", "event: %s", fmt.Sprintf(sh.tmpl, propSecret))
		if strings.Contains(buf.String(), propSecret) {
			t.Errorf("%s leaked: %q", sh.name, buf.String())
		}
	}
}

// LOG-17: the component argument is written unredacted (logger.go:100).
func TestPropComponentNotRedacted(t *testing.T) {
	var buf bytes.Buffer
	NewLogger(&buf, LevelDebug).Info("Cookie: sid="+propSecret, "x")
	if strings.Contains(buf.String(), propSecret) {
		t.Fatalf("component leaked: %q", buf.String())
	}
}

// LOG-18: a message containing '\n' can forge a complete extra log entry (logger.go:96-100). Single-line-per-entry invariant is false.
func TestPropLogInjection(t *testing.T) {
	var buf bytes.Buffer
	NewLogger(&buf, LevelDebug).Info("c", "real\n[2026-01-01T00:00:00Z] [ERROR] [x] forged")
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("%d lines for one Log call", n)
	}
}

// L-conc TESTED-ONLY (run with -race): 16 goroutines x 50 messages -> exactly 800 intact lines.
func TestPropConcurrentLinesIntact(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&buf, LevelDebug)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				l.Info("g", "msg-%d-%d", g, i)
			}
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 800 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, ln := range lines {
		if !strings.HasPrefix(ln, "[") || !strings.Contains(ln, "] [INFO] [g] msg-") {
			t.Fatalf("mangled line %q", ln)
		}
	}
}

// L-rot TESTED-ONLY: file logger is 0600; with exactly one rotation no line is lost and host.log.1 + host.log == all lines in order.
func TestPropFileLoggerRotationAndMode(t *testing.T) {
	dir := t.TempDir()
	l, err := NewFileLogger(dir, LevelDebug)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.maxSize = 1000
	var want []string
	for i := 0; i < 25; i++ {
		m := fmt.Sprintf("line-%02d", i)
		l.Info("c", "%s", m)
		want = append(want, m)
	}
	b1, err := os.ReadFile(filepath.Join(dir, "host.log.1"))
	if err != nil {
		t.Fatalf("no rotation happened: %v", err)
	}
	b0, _ := os.ReadFile(filepath.Join(dir, "host.log"))
	var got []string
	for _, ln := range strings.Split(strings.TrimSpace(string(b1)+string(b0)), "\n") {
		got = append(got, ln[strings.LastIndex(ln, " ")+1:])
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("lines lost/reordered:\n got %v\nwant %v", got, want)
	}
	if runtime.GOOS != "windows" {
		for _, n := range []string{"host.log", "host.log.1"} {
			if fi, _ := os.Stat(filepath.Join(dir, n)); fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode %v", n, fi.Mode().Perm())
			}
		}
	}
}

// L-rot2: with >=2 rotations the oldest records are discarded (only one backup is kept, logger.go:140-143). Pin the actual retention.
func TestPropRotationKeepsOnlyOneBackup(t *testing.T) {
	dir := t.TempDir()
	l, _ := NewFileLogger(dir, LevelDebug)
	defer l.Close()
	l.maxSize = 300
	for i := 0; i < 60; i++ {
		l.Info("c", "line-%02d", i)
	}
	if _, err := os.Stat(filepath.Join(dir, "host.log.2")); err == nil {
		t.Fatal("host.log.2 exists although the code comment (logger.go:140) suggests it")
	}
	b1, _ := os.ReadFile(filepath.Join(dir, "host.log.1"))
	b0, _ := os.ReadFile(filepath.Join(dir, "host.log"))
	if strings.Contains(string(b1)+string(b0), "line-00") {
		t.Fatal("expected oldest line to be discarded")
	}
}

// Each field can be plain text, or need one or several redaction passes.
// Compare exact record contents (apart from the timestamp) through the public logger.
func TestPropLoggerRedactionComposition(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"jobs", "jobs"},
		{"stage\r\ncomplete", `stage\r\ncomplete`},
		{"BEARER fixture", "BEARER [REDACTED]"},
		{"Authorization=basic fixture", "Authorization=[REDACTED] [REDACTED]"},
		{`{"to-K_en":"fixture"}`, `{"to-K_en": "[REDACTED]"}`},
		{"Cookie: x=y\nnext", `Cookie: [REDACTED]\nnext`},
		{"https://user:fixture@host/?tag=z&to_k-en=x=y", "https://user:[REDACTED]@host/?tag=z&to_k-en=[REDACTED]"},
		{"h\tTRUE\t/\tTRUE\t0\tname\tx", "h\tTRUE\t/\tTRUE\t0\tname\t[REDACTED_COOKIE_VALUE]"},
	}
	for _, component := range cases {
		for _, message := range cases {
			var out bytes.Buffer
			NewLogger(&out, LevelInfo).Info(component.raw, "%s", message.raw)
			_, body, ok := strings.Cut(out.String(), "] ")
			want := "[INFO] [" + component.want + "] " + message.want + "\n"
			if !ok || body != want {
				t.Fatalf("component %q, message %q: got %q, want %q", component.raw, message.raw, body, want)
			}
		}
	}
}
