#!/usr/bin/env python3
"""
End-to-end test: login-gated downloads through the real Breebly companion + real yt-dlp.

A local HTTP server plays a members-only site: /private/* only answers when it receives a
valid session cookie. The script then drives the companion over the native-messaging
protocol exactly like the extension does (hello, start, cancel) and checks, for several
rounds: blocked without a login, blocked with a wrong/expired login, success with a valid
login (file byte-identical), no cookie leakage between jobs, cancellation, concurrency,
temp-cookie cleanup, and that the session token never appears in logs or events.

Usage: python3 scripts/e2e_login_gated.py [--rounds 5] [--binary bin/breebly-companion]
Needs: ffmpeg (to generate the test clip), node (to run the extension's cookie code), and network
access for the first yt-dlp bootstrap.
"""
import argparse, hashlib, http.server, json, os, shutil, socketserver, struct
import subprocess, sys, tempfile, threading, time, glob

EXT_ORIGIN = "chrome-extension://fcikncpehfdjglfmemalmcggpdehlfej/"
VALID, EXPIRED, WRONG = "tok_VALID_8f3a9c1d", "tok_EXPIRED_77aa11", "tok_WRONG_00ff00"

# ---------------------------------------------------------------- gated site
class Site:
    def __init__(self, clip_path):
        self.clip = open(clip_path, "rb").read()
        self.sha = hashlib.sha256(self.clip).hexdigest()
        self.log = []          # (path, had_valid_cookie, status)
        self.lock = threading.Lock()
        site = self

        class H(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            def log_message(self, *a): pass
            def _cookie(self):
                for part in (self.headers.get("Cookie") or "").split(";"):
                    k, _, v = part.strip().partition("=")
                    if k == "session": return v
                return None
            def _send(self, code, body=b"", ctype="text/plain", extra=()):
                self.send_response(code)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(body)))
                for k, v in extra: self.send_header(k, v)
                self.end_headers()
                if self.command != "HEAD": self.wfile.write(body)
            def do_HEAD(self): self.do_GET()
            def do_GET(self):
                path = self.path.split("?")[0]
                tok = self._cookie()
                ok = tok == VALID
                if path.startswith("/private/"):
                    with site.lock: site.log.append((path, ok, 200 if ok else 401))
                    if not ok:
                        return self._send(401, b"login required")
                    return self._serve_clip(slow=path.endswith("slow.mp4"))
                if path.startswith("/public/"):
                    with site.lock: site.log.append((path, ok, 200))
                    return self._serve_clip(slow=False)
                self._send(404, b"nope")
            def _serve_clip(self, slow):
                data, total = site.clip, len(site.clip)
                start, end, code = 0, total - 1, 200
                rng = self.headers.get("Range")
                if rng and rng.startswith("bytes="):
                    a, _, b = rng[6:].partition("-")
                    start = int(a or 0); end = int(b) if b else total - 1; code = 206
                chunk = data[start:end + 1]
                extra = [("Accept-Ranges", "bytes")]
                if code == 206: extra.append(("Content-Range", f"bytes {start}-{end}/{total}"))
                self.send_response(code)
                self.send_header("Content-Type", "video/mp4")
                self.send_header("Content-Length", str(len(chunk)))
                for k, v in extra: self.send_header(k, v)
                self.end_headers()
                if self.command == "HEAD": return
                step = 64 * 1024
                try:
                    for i in range(0, len(chunk), step):
                        self.wfile.write(chunk[i:i + step])
                        if slow: time.sleep(0.25)       # ~256 KB/s so a cancel can land mid-download
                except (BrokenPipeError, ConnectionResetError):
                    pass

        class S(socketserver.ThreadingMixIn, http.server.HTTPServer):
            daemon_threads = True
            def handle_error(self, request, client_address):
                pass   # clients that cancel mid-download reset the connection; that is expected
        self.httpd = S(("127.0.0.1", 0), H)
        self.port = self.httpd.server_address[1]
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def url(self, p): return f"http://127.0.0.1:{self.port}{p}"
    def mark(self): return len(self.log)
    def since(self, m): return self.log[m:]

def extension_cookies(token, kind):
    """Cookie text produced by the extension's real formatNetscapeCookies() (via node), in the shape
    chrome.cookies.getAll() returns: host-only, HttpOnly, and either a session or a persistent cookie."""
    tool = os.path.join(os.path.dirname(os.path.abspath(__file__)), "extension_cookie_tools.js")
    return subprocess.run(["node", tool, "netscape", "127.0.0.1", f"session={token}", kind],
                          capture_output=True, text=True, check=True).stdout

def cookie_file(token, port):
    # Netscape format: domain, include-subdomains, path, secure, expiry, name, value
    return ("# Netscape HTTP Cookie File\n"
            f"127.0.0.1\tFALSE\t/\tFALSE\t4102444800\tsession\t{token}\n")

# ---------------------------------------------------------------- companion driver
class Host:
    def __init__(self, binary, home, **overrides):
        env = dict(os.environ, HOME=home, XDG_CONFIG_HOME=os.path.join(home, ".config"),
                   XDG_DATA_HOME=os.path.join(home, ".local/share"))
        env.update(overrides)
        self.p = subprocess.Popen([binary, EXT_ORIGIN], stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, env=env)
        self.events = []  # preserve events received before a waiter starts
        self.changed = threading.Condition()
        self.closed = False
        threading.Thread(target=self._read, daemon=True).start()

    @property
    def all(self):
        with self.changed:
            return [event for _, event in self.events]

    def _read(self):
        try:
            while True:
                h = self.p.stdout.read(4)
                if len(h) < 4: return
                body = self.p.stdout.read(struct.unpack("<I", h)[0])
                event = json.loads(body)
                with self.changed:
                    self.events.append((time.monotonic(), event))
                    self.changed.notify_all()
        finally:
            with self.changed:
                self.closed = True
                self.changed.notify_all()

    def send(self, obj):
        raw = json.dumps(dict(obj, protocol_version=1)).encode()
        self.p.stdin.write(struct.pack("<I", len(raw)) + raw); self.p.stdin.flush()

    def hello(self):
        self.send({"request_id": "h", "action": "hello",
                   "extension": {"name": "e2e", "version": "1.0.0", "browser": "chrome"}})
        return self.wait(lambda e: e.get("event") == "hello_result", 30)

    def wait(self, pred, timeout):
        return self.wait_timed(pred, timeout)[1]

    def wait_timed(self, pred, timeout):
        deadline = time.monotonic() + timeout
        index = 0
        with self.changed:
            while True:
                while index < len(self.events):
                    stamp, event = self.events[index]
                    index += 1
                    if pred(event):
                        return stamp, event
                remaining = deadline - time.monotonic()
                if self.closed or remaining <= 0:
                    return None, None
                self.changed.wait(remaining)

    def start(self, job_id, url, outdir, cookies=None, fmt="mp4", extra=None):
        req = {"action": "start", "request_id": job_id, "job_id": job_id, "url": url,
               "format": fmt, "quality": "best", "output_dir": outdir, "playlist_subfolder": True}
        if cookies: req["cookies"] = cookies
        req.update(extra or {})
        self.send(req)

    def finish(self, job_id, timeout=120):
        """Wait for the terminal event of one job -> ('ok'|'error'|'cancelled', event)."""
        def term(e):
            return e.get("job_id") == job_id and e.get("event") in ("job_complete", "complete", "job_error", "error")
        ev = self.wait(term, timeout)
        if ev is None: return "timeout", None
        if ev["event"] in ("job_complete", "complete"): return "ok", ev
        return ("cancelled" if ev.get("state") == "cancelled" or ev.get("code") == "CANCELLED" else "error"), ev

    def close(self):
        try: self.p.stdin.close(); self.p.wait(timeout=10)
        except subprocess.TimeoutExpired:
            self.p.kill()
            self.p.wait()

# ---------------------------------------------------------------- test plumbing
class Report:
    def __init__(self): self.rows, self.fail = [], 0
    def check(self, rnd, name, ok, detail=""):
        self.rows.append((rnd, name, ok, detail))
        if not ok: self.fail += 1
        print(f"  [{'PASS' if ok else 'FAIL'}] r{rnd} {name}" + (f"  -- {detail}" if detail else ""), flush=True)

def files_in(d): return [f for f in glob.glob(os.path.join(d, "**", "*"), recursive=True) if os.path.isfile(f)]
def media_files(d): return [f for f in files_in(d) if f.endswith((".mp4", ".mkv", ".webm", ".mp3"))]
def leftover_cookie_files(directory): return glob.glob(os.path.join(directory, "ytdlp-cookies-*.txt"))

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rounds", type=int, default=5)
    ap.add_argument("--binary", default="bin/breebly-companion")
    ap.add_argument("--home", default="", help="reuse this sandbox HOME (keeps the downloaded yt-dlp between runs)")
    a = ap.parse_args()
    if not shutil.which("ffmpeg"): sys.exit("ffmpeg is required to build the test clip")
    work = tempfile.mkdtemp(prefix="breebly-e2e-")
    job_temp = os.path.join(work, "job-temp"); os.mkdir(job_temp)
    home = a.home or os.path.join(work, "home"); os.makedirs(home, exist_ok=True)
    clip = os.path.join(work, "clip.mp4")
    subprocess.run(["ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=duration=8:size=640x360:rate=25",
                    "-f", "lavfi", "-i", "sine=frequency=440:duration=8", "-c:v", "libx264", "-pix_fmt", "yuv420p",
                    "-b:v", "1500k", "-c:a", "aac", "-shortest", "-movflags", "+faststart", clip], check=True)
    # Make the slow clip big enough to cancel mid-way: same file, throttled by the server.
    site = Site(clip)
    print(f"clip: {len(site.clip)//1024} KiB sha256={site.sha[:12]}…  site: {site.url('')}")
    host = Host(os.path.abspath(a.binary), home, TMPDIR=job_temp, TMP=job_temp, TEMP=job_temp)
    hello = host.hello()
    if not hello: sys.exit("no hello_result from companion")
    print("companion:", hello.get("host_version"), "engine:", json.dumps(hello.get("engine"))[:120])
    rep = Report()

    # Warm-up: let the host bootstrap yt-dlp once with a public URL (not part of the assertions).
    print("warm-up (first run downloads yt-dlp)…", flush=True)
    out = os.path.join(work, "warm"); os.makedirs(out)
    host.start("warm", site.url("/public/clip.mp4"), out)
    st, ev = host.finish("warm", timeout=300)
    print("warm-up result:", st, (ev or {}).get("code", ""), flush=True)
    if st != "ok": sys.exit(f"warm-up failed ({st}): {ev}")

    for r in range(1, a.rounds + 1):
        print(f"\n=== round {r}/{a.rounds} ===", flush=True)
        d = os.path.join(work, f"out{r}"); os.makedirs(d)
        priv = site.url("/private/clip.mp4")

        # A. no login at all -> must be blocked, nothing saved
        m = site.mark(); host.start(f"A{r}", priv, os.path.join(d, "A"))
        st, ev = host.finish(f"A{r}")
        rep.check(r, "A no login -> blocked", st == "error" and not media_files(os.path.join(d, "A")),
                  f"{st} code={ (ev or {}).get('code')}")
        rep.check(r, "A server saw 401, no cookie", any(not ok and c == 401 for _, ok, c in site.since(m)))
        rep.check(r, "A error is reported as AUTH_REQUIRED", (ev or {}).get("code") == "AUTH_REQUIRED",
                  f"code={(ev or {}).get('code')} msg={((ev or {}).get('message') or '')[:90]!r}")

        # B. wrong login, C. expired login -> blocked
        for tag, tok in (("B wrong login", WRONG), ("C expired login", EXPIRED)):
            jid = f"{tag[0]}{r}"; host.start(jid, priv, os.path.join(d, tag[0]), cookies=cookie_file(tok, site.port))
            st, ev = host.finish(jid)
            rep.check(r, f"{tag} -> blocked", st == "error" and not media_files(os.path.join(d, tag[0])),
                      f"{st} code={(ev or {}).get('code')}")

        # D. valid login -> downloaded, byte-identical
        m = site.mark(); host.start(f"D{r}", priv, os.path.join(d, "D"), cookies=cookie_file(VALID, site.port))
        st, ev = host.finish(f"D{r}")
        got = media_files(os.path.join(d, "D"))
        same = bool(got) and hashlib.sha256(open(got[0], "rb").read()).hexdigest() == site.sha
        rep.check(r, "D valid login -> downloaded", st == "ok" and len(got) == 1, f"{st} files={len(got)}")
        rep.check(r, "D file is byte-identical to the original", same)
        if got:
            pr = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", got[0]],
                                capture_output=True, text=True)
            rep.check(r, "D file plays (ffprobe duration ~8s)", pr.stdout.strip() not in ("",) and abs(float(pr.stdout.strip() or 0) - 8) < 1.0, pr.stdout.strip())
        rep.check(r, "D server saw the valid cookie", any(ok and c == 200 for _, ok, c in site.since(m)))

        # D2. cookies exactly as the extension would build them from the browser's cookie jar
        for kind in ("session", "persistent"):
            jid = f"H{kind[0]}{r}"
            host.start(jid, priv, os.path.join(d, jid), cookies=extension_cookies(VALID, kind))
            st, ev = host.finish(jid)
            got = media_files(os.path.join(d, jid))
            rep.check(r, f"H extension-built {kind} cookie -> downloaded", st == "ok" and len(got) == 1, f"{st} code={(ev or {}).get('code')}")

        # E. immediately after a valid login, a job WITHOUT cookies must still be blocked (no leakage)
        host.start(f"E{r}", priv, os.path.join(d, "E"))
        st, ev = host.finish(f"E{r}")
        rep.check(r, "E no cookie after a valid job -> still blocked (no leak)", st == "error" and not media_files(os.path.join(d, "E")), f"{st}")

        # F. cancel mid-download of the throttled private file
        slow = site.url("/private/slow.mp4")
        host.start(f"F{r}", slow, os.path.join(d, "F"), cookies=cookie_file(VALID, site.port))
        host.wait(lambda e: e.get("job_id") == f"F{r}" and e.get("event") in ("job_update", "progress") and e.get("percent", 0) > 1, 60)
        host.send({"action": "cancel", "job_id": f"F{r}"})
        st, ev = host.finish(f"F{r}", timeout=30)
        rep.check(r, "F cancel mid-download -> cancelled", st == "cancelled", f"{st} code={(ev or {}).get('code')}")

        # G. mixed concurrency: 2 valid + 2 blocked at once
        host.send({"action": "set_concurrency", "limit": 3})
        plan = {f"G1_{r}": VALID, f"G2_{r}": None, f"G3_{r}": VALID, f"G4_{r}": WRONG}
        for jid, tok in plan.items():
            host.start(jid, priv, os.path.join(d, jid), cookies=cookie_file(tok, site.port) if tok else None)
        results = {jid: host.finish(jid, timeout=180)[0] for jid in plan}
        want = {f"G1_{r}": "ok", f"G2_{r}": "error", f"G3_{r}": "ok", f"G4_{r}": "error"}
        rep.check(r, "G concurrent mixed jobs each get the right outcome", results == want, str(results))
        host.send({"action": "set_concurrency", "limit": 1})

        time.sleep(1.0)
        rep.check(r, "no temp cookie files left behind", not leftover_cookie_files(job_temp), str(leftover_cookie_files(job_temp)))

    # ---- global checks
    print("\n=== global checks ===")
    blob = json.dumps(host.all)
    for name, tok in (("valid", VALID), ("wrong", WRONG), ("expired", EXPIRED)):
        rep.check(0, f"{name} token never appears in any event sent to the browser", tok not in blob)
    log_hits = []
    for f in glob.glob(os.path.join(home, "**", "*"), recursive=True):
        if os.path.isfile(f) and not f.endswith(("yt-dlp", "ffmpeg", "ffprobe", "yt-dlp.exe")) and os.path.getsize(f) < 50_000_000:
            try:
                txt = open(f, "r", errors="ignore").read()
            except Exception: continue
            for tok in (VALID, WRONG, EXPIRED):
                if tok in txt: log_hits.append((os.path.relpath(f, home), tok))
    rep.check(0, "no session token in any log/state file the host wrote", not log_hits, str(log_hits))
    host.close()
    print(f"\n{len(rep.rows) - rep.fail}/{len(rep.rows)} checks passed, {rep.fail} failed. Workdir: {work}")
    if not rep.fail: shutil.rmtree(work, ignore_errors=True)
    sys.exit(1 if rep.fail else 0)

if __name__ == "__main__":
    main()
