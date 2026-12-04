#!/usr/bin/env python3
"""
End-to-end test for a brand-new computer: no yt-dlp, no ffmpeg anywhere on PATH.

The first download makes the companion install both (real downloads from GitHub, ~100 MB, each checked against its
published SHA-256) and then run the job. While that happens the companion must stay responsive: a `hello` sent in the
middle of the install must be answered immediately, and a `cancel` for a job still waiting for the install must work.

Usage: python3 scripts/e2e_fresh_machine.py [--binary bin/breebly-companion]      (Linux; needs network, tar and xz)
"""
import argparse, hashlib, json, os, shutil, subprocess, sys, tempfile, time

import e2e_login_gated as e2e

fails = 0
def check(name, ok, detail=""):
    global fails
    fails += (not ok)
    print(f"  [{'PASS' if ok else 'FAIL'}] {name}" + (f"  -- {detail}" if detail else ""), flush=True)

def main():
    global fails
    ap = argparse.ArgumentParser(); ap.add_argument("--binary", default="bin/breebly-companion"); a = ap.parse_args()
    for tool in ("tar", "xz", "ffmpeg"):
        if not shutil.which(tool): sys.exit(f"{tool} is needed to run this test (ffmpeg only to build the test clip)")
    work = tempfile.mkdtemp(prefix="breebly-fresh-")
    home = os.path.join(work, "home"); os.makedirs(home)
    clip = os.path.join(work, "clip.mp4")
    subprocess.run(["ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=duration=4:size=320x180:rate=25", "-f", "lavfi", "-i", "sine=frequency=440:duration=4",
                    "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-movflags", "+faststart", clip], check=True)
    site = e2e.Site(clip)

    # A PATH with only tar and xz: no yt-dlp, no ffmpeg, no node.
    bare = os.path.join(work, "bare-path"); os.makedirs(bare)
    for tool in ("tar", "xz"): os.symlink(shutil.which(tool), os.path.join(bare, tool))
    binpath = os.path.abspath(a.binary)
    job_temp = os.path.join(work, "job-temp"); os.mkdir(job_temp)
    host = e2e.Host(binpath, home, PATH=bare, TMPDIR=job_temp)
    send, wait = host.send, host.wait_timed

    print(f"fresh HOME {home}\n  bare PATH {os.listdir(bare)}")
    send({"request_id": "h0", "action": "hello", "extension": {"name": "e2e", "version": "1", "browser": "chrome"}})
    _, hello = wait(lambda e: e.get("event") == "hello_result", 10)
    eng = (hello or {}).get("engine", {})
    check("fresh machine: nothing is installed yet", not eng.get("ytdlp", {}).get("installed") and not eng.get("ffmpeg", {}).get("installed"), json.dumps(eng)[:120])

    # job 1 will be cancelled while the install runs; job 2 must complete.
    out1, out2 = os.path.join(work, "o1"), os.path.join(work, "o2")
    send({"action": "start", "request_id": "s1", "job_id": "cancelme", "url": site.url("/public/clip.mp4"), "format": "mp4", "quality": "best", "output_dir": out1})
    t_start = time.monotonic()
    send({"action": "start", "request_id": "s2", "job_id": "real", "url": site.url("/public/clip.mp4"), "format": "mp4", "quality": "best", "output_dir": out2})

    t_prog, prog = wait(lambda e: e.get("event") == "bootstrap_progress", 60)
    check("install progress is reported to the browser while it runs", prog is not None, (prog or {}).get("component", ""))

    # the message loop must be free during the install
    t0 = time.monotonic(); send({"request_id": "h1", "action": "hello", "extension": {"name": "e2e", "version": "1", "browser": "chrome"}})
    t_h, _ = wait(lambda e: e.get("request_id") == "h1", 20)
    check("hello is answered immediately in the middle of the install", t_h is not None and (t_h - t0) < 1.0, f"{(t_h - t0) * 1000:.0f} ms" if t_h else "no answer")
    check("the install was still running when hello was answered", not any(e.get("job_id") == "real" and e.get("event") in ("job_complete", "complete") for e in host.all))

    send({"action": "cancel", "job_id": "cancelme"})
    t_c, canc = wait(lambda e: e.get("job_id") == "cancelme" and e.get("event") in ("job_error", "error", "job_complete", "complete"), 20)
    check("a job cancelled while waiting for the install is cancelled at once", canc is not None and canc.get("state") == "cancelled" and (t_c - t0) < 2.0, f"{canc and canc.get('state')} in {(t_c - t0) * 1000:.0f} ms" if t_c else "no reply")

    t_done, done = wait(lambda e: e.get("job_id") == "real" and e.get("event") in ("job_complete", "complete", "job_error", "error"), 600)
    check("the job runs and completes once the tools are installed", done is not None and done.get("event") in ("job_complete", "complete"), f"{(done or {}).get('event')} {(done or {}).get('code', '')} {str((done or {}).get('message', ''))[:90]}")
    if done: print(f"        first download on a fresh machine took {t_done - t_start:.1f} s (includes ~100 MB of downloads)")

    files = [os.path.join(r, f) for r, _, fs in os.walk(out2) for f in fs if f.endswith(".mp4")]
    check("the downloaded file is byte-identical to the original", len(files) == 1 and hashlib.sha256(open(files[0], "rb").read()).hexdigest() == site.sha)
    check("the cancelled job downloaded nothing", not os.path.exists(out1) or not any(fs for _, _, fs in os.walk(out1)))

    bindir = os.path.join(home, ".config", "Breebly", "bin")
    installed = sorted(os.listdir(bindir)) if os.path.isdir(bindir) else []
    check("yt-dlp, ffmpeg and ffprobe are installed in Breebly's own folder", all(n in installed for n in ("yt-dlp", "ffmpeg", "ffprobe")), str(installed))
    check("no temporary setup folders or partial downloads left behind", not [n for n in installed if n.startswith(".") or n.endswith(".downloading")], str(installed))
    ff = subprocess.run([os.path.join(bindir, "ffmpeg"), "-version"], capture_output=True, text=True)
    check("the installed ffmpeg runs", ff.returncode == 0 and "ffmpeg version" in ff.stdout, ff.stdout.split("\n")[0][:70])
    vcache = os.path.join(home, ".config", "Breebly", "engine-versions.json")
    for _ in range(100):                      # the cache is filled in the background right after the install
        if os.path.exists(vcache): break
        time.sleep(0.1)
    check("engine versions were cached for the next start", os.path.exists(vcache))

    # second start: everything is installed, the handshake knows the versions, and a job starts without any download
    host.close()
    host2 = e2e.Host(binpath, home, PATH=bare, TMPDIR=job_temp)
    t1 = time.monotonic(); h2 = host2.hello() or {}; dt = time.monotonic() - t1
    eng2 = h2.get("engine", {})
    check("second start: hello reports both tools with versions", eng2.get("ytdlp", {}).get("version") and eng2.get("ffmpeg", {}).get("version"), json.dumps({k: v.get("version") for k, v in eng2.items()}))
    check("second start: hello answers in well under 100 ms (version cache)", dt < 0.1, f"{dt * 1000:.1f} ms")
    host2.close()

    print(f"\n{'ALL PASSED' if not fails else str(fails) + ' FAILED'}. Workdir: {work}")
    if not fails: shutil.rmtree(work, ignore_errors=True)
    sys.exit(1 if fails else 0)

if __name__ == "__main__":
    main()
