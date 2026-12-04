#!/usr/bin/env node
/**
 * Real-browser end-to-end test for login-gated downloads.
 *
 * Chromium loads the actual Breebly extension, the real companion is registered as its native-messaging
 * host, and a local "members-only" site hands out a real HttpOnly session cookie through a login form.
 * Each cycle checks, through the extension's own message API and popup UI:
 *   1  logged out, sign-in sharing on        -> blocked (AUTH_REQUIRED)
 *   2  logged in but sign-in sharing OFF     -> blocked, and the browser cookie was NOT sent (consent respected)
 *   3  logged in, sign-in sharing on         -> downloaded, byte-identical, cookie read from the browser's jar
 *   4  popup History "Retry with my sign-in" -> downloaded
 *   5  server expires the session, stale cookie still in the browser -> blocked
 *   6  logout, and the next cycle logs in again with a NEW token
 *
 * Usage: node scripts/e2e_browser_login.js [--cycles 3] [--home /tmp/breebly-e2e-home] [--shots DIR]
 * Needs: ffmpeg, Playwright's Chromium, bin/breebly-companion built, and the extension's pinned key.
 */
const http = require('http');
const fs = require('fs');
const os = require('os');
const path = require('path');
const crypto = require('crypto');
const { execFileSync, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const PINNED_ID = 'fcikncpehfdjglfmemalmcggpdehlfej';
const args = process.argv.slice(2);
const opt = (k, d) => { const i = args.indexOf(`--${k}`); return i >= 0 ? args[i + 1] : d; };
const CYCLES = parseInt(opt('cycles', '3'), 10);
const requestedHome = opt('home', '');
const SHOTS = opt('shots', '');
const BINARY = path.resolve(opt('binary', path.join(ROOT, 'bin', 'breebly-companion')));

let PW;
try { PW = require(process.env.PLAYWRIGHT_CORE || path.join(execSync('npm root -g').toString().trim(), '@playwright/cli/node_modules/playwright-core')); }
catch (e) { console.error('playwright-core not found; set PLAYWRIGHT_CORE to its path'); process.exit(2); }

let failed = 0, total = 0;
function check(name, ok, detail = '') {
  total++; if (!ok) failed++;
  console.log(`  [${ok ? 'PASS' : 'FAIL'}] ${name}${detail ? '  -- ' + detail : ''}`);
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const sha = (b) => crypto.createHash('sha256').update(b).digest('hex');

// ---------------------------------------------------------------- the members-only site
function startSite(clip, segments) {
  const sessions = new Set(), issued = [], log = [];
  const cookieOf = (req) => (/(?:^|;\s*)session=([^;]+)/.exec(req.headers.cookie || '') || [])[1];
  const server = http.createServer((req, res) => {
    const url = req.url.split('?')[0], tok = cookieOf(req), authed = !!tok && sessions.has(tok);
    const send = (code, body, type = 'text/html', extra = {}) => { res.writeHead(code, { 'Content-Type': type, 'Content-Length': Buffer.byteLength(body), ...extra }); res.end(body); };
    if (url === '/login' && req.method === 'GET')
      return send(200, '<h1>Members login</h1><form method="post" action="/login"><input id="u" name="u"><input id="p" name="p" type="password"><button id="go">Sign in</button></form>');
    if (url === '/login' && req.method === 'POST') {
      let body = ''; req.on('data', (c) => body += c);
      return req.on('end', () => {
        const f = new URLSearchParams(body);
        if (f.get('u') === 'krish' && f.get('p') === 'hunter2') {
          const t = 'sess_' + crypto.randomBytes(12).toString('hex'); sessions.add(t); issued.push(t);
          return send(302, '', 'text/plain', { Location: '/watch', 'Set-Cookie': `session=${t}; HttpOnly; Path=/` });
        }
        send(401, 'bad login');
      });
    }
    if (url === '/lesson') return send(200, '<title>Demo workshop</title><iframe src="/lesson/player"></iframe>');
    if (url === '/lesson/player') return send(200, `<script>
      (async () => {
        await fetch('/stream/playlist?demo=1').then(r => r.text());
        await Promise.all(Array.from({length: 25}, (_, i) => fetch('/hls/chunk-' + i)));
        document.title = 'ready';
      })();</script>`);
    if (url.startsWith('/hls/chunk-')) return send(200, 'fragment', 'application/octet-stream');
    if (url === '/stream/playlist') return send(200, '#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=200000\nmedia.m3u8\n', 'application/vnd.apple.mpegurl');
    if (url === '/stream/media.m3u8') return send(200, '#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6,\n/clip.ts\n#EXT-X-ENDLIST\n', 'application/vnd.apple.mpegurl');
    if (url === '/clip.ts') return send(200, segments, 'video/mp2t');
    if (url === '/watch') return authed ? send(200, '<title>Members video</title><a id="v" href="/private/clip.mp4">Watch the members video</a>') : send(302, '', 'text/plain', { Location: '/login' });
    if (url === '/expire') { sessions.clear(); return send(200, 'server-side sessions cleared'); }
    if (url === '/logout') { sessions.clear(); return send(200, 'bye', 'text/plain', { 'Set-Cookie': 'session=; Max-Age=0; Path=/' }); }
    if (url === '/private/clip.mp4') {
      log.push({ path: url, cookie: !!tok, authed, ua: req.headers['user-agent'] || '' });
      if (!authed) return send(401, 'login required', 'text/plain');
      const m = /bytes=(\d+)-(\d*)/.exec(req.headers.range || '');
      const s = m ? +m[1] : 0, e = m && m[2] ? +m[2] : clip.length - 1, part = clip.subarray(s, e + 1);
      res.writeHead(m ? 206 : 200, { 'Content-Type': 'video/mp4', 'Accept-Ranges': 'bytes', 'Content-Length': part.length, ...(m ? { 'Content-Range': `bytes ${s}-${e}/${clip.length}` } : {}) });
      return res.end(part);
    }
    send(404, 'nope', 'text/plain');
  });
  return new Promise((r) => server.listen(0, '127.0.0.1', () => r({ server, port: server.address().port, issued, log, sessions })));
}

(async () => {
  if (!fs.existsSync(BINARY)) { console.error(`companion not built: ${BINARY} (go build -o bin/breebly-companion ./host/cmd/breebly-companion)`); process.exit(2); }
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'breebly-browser-e2e-'));
  const HOME = requestedHome ? path.resolve(requestedHome) : path.join(work, 'home');
  fs.mkdirSync(HOME, { recursive: true });
  const jobTemp = path.join(work, 'job-temp');
  fs.mkdirSync(jobTemp);
  const clipPath = path.join(work, 'clip.mp4');
  execFileSync('ffmpeg', ['-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc=duration=6:size=640x360:rate=25', '-f', 'lavfi', '-i', 'sine=frequency=440:duration=6',
    '-c:v', 'libx264', '-pix_fmt', 'yuv420p', '-c:a', 'aac', '-shortest', '-movflags', '+faststart', clipPath]);
  const clip = fs.readFileSync(clipPath), clipSha = sha(clip);
  const segments = execFileSync('ffmpeg', ['-loglevel','error','-i',clipPath,'-c','copy','-f','mpegts','pipe:1']);
  const site = await startSite(clip, segments), base = `http://127.0.0.1:${site.port}`;

  // The extension exactly as the Chrome package ships it (pinned key included).
  const ext = path.join(work, 'ext'); fs.cpSync(path.join(ROOT, 'extension'), ext, { recursive: true });
  fs.copyFileSync(path.join(ext, 'manifest_chrome.json'), path.join(ext, 'manifest.json'));
  fs.rmSync(path.join(ext, 'manifest_chrome.json')); fs.rmSync(path.join(ext, 'manifest_firefox.json'));

  // Register the real companion for this browser profile only.
  const profile = path.join(work, 'profile'), nm = path.join(profile, 'NativeMessagingHosts');
  fs.mkdirSync(nm, { recursive: true });
  fs.writeFileSync(path.join(nm, 'com.breebly.host.json'), JSON.stringify({ name: 'com.breebly.host', description: 'Breebly desktop companion', path: BINARY, type: 'stdio', allowed_origins: [`chrome-extension://${PINNED_ID}/`] }));

  console.log(`site ${base} | clip ${(clip.length / 1024) | 0} KiB | HOME ${HOME}`);
  const ctx = await PW.chromium.launchPersistentContext(profile, {
    headless: false, viewport: { width: 380, height: 700 },
    args: ['--headless=new', '--no-sandbox', `--disable-extensions-except=${ext}`, `--load-extension=${ext}`],
    env: { ...process.env, HOME, TMPDIR: jobTemp, XDG_CONFIG_HOME: path.join(HOME, '.config'), XDG_DATA_HOME: path.join(HOME, '.local/share') },
  });
  const pageErrors = [];
  try {
    let sw = ctx.serviceWorkers()[0] || await ctx.waitForEvent('serviceworker', { timeout: 20000 });
    const extId = new URL(sw.url()).host;
    check('extension ID is the pinned one (key in manifest works)', extId === PINNED_ID, extId);

    const popup = await ctx.newPage();
    popup.on('pageerror', (e) => pageErrors.push(String(e)));
    await popup.goto(`chrome-extension://${extId}/popup/popup.html`);
    const send = (msg) => popup.evaluate((m) => new Promise((r) => chrome.runtime.sendMessage(m, r)), msg);

    let connected = false;
    for (let i = 0; i < 40 && !connected; i++) { connected = (await send({ type: 'RECONNECT_HOST' }))?.hostConnected || (await send({ type: 'GET_STATE' }))?.hostConnected; if (!connected) await sleep(500); }
    check('extension connected to the real companion over native messaging', !!connected);
    if (!connected) throw new Error('host not connected; cannot continue');

    let n = 0;
    const enqueue = async (passCookies, label) => {
      const out = path.join(work, 'out', `${++n}-${label}`); fs.mkdirSync(out, { recursive: true });
      const r = await send({ type: 'ENQUEUE_JOB', job: { url: `${base}/private/clip.mp4`, title: label, format: 'mp4', quality: 'best', output_dir: out, playlist: false, playlist_subfolder: true, pass_cookies: passCookies, custom_flags: '' } });
      return { id: r.job_id, out };
    };
    const outcome = async (jobId, timeout = 120000) => {
      const end = Date.now() + timeout;
      while (Date.now() < end) { const h = ((await send({ type: 'GET_STATE' }))?.history || []).find((x) => x.job_id === jobId); if (h) return h; await sleep(300); }
      return null;
    };
    const mp4s = (d) => fs.readdirSync(d, { recursive: true }).filter((f) => String(f).endsWith('.mp4')).map((f) => path.join(d, String(f)));
    const sawAfter = (idx) => site.log.slice(idx);

    // Drive the default Download button on an HTML lesson containing a separate player frame.
    const lesson = await ctx.newPage();
    await lesson.goto(base + '/lesson');
    await lesson.frames()[1].waitForFunction(() => document.title === 'ready');
    await lesson.bringToFront();
    await popup.reload();
    await popup.waitForFunction(() => document.querySelector('#mediaTitle').textContent === 'Demo workshop');
    const autoOut = path.join(work, 'out', 'auto');
    await popup.locator('.more-options > summary').click();
    await popup.locator('#downloadDirInput').fill(autoOut);
    await popup.locator('#startDownloadBtn').click();
    await popup.waitForFunction(() => document.querySelector('#queueTab').classList.contains('active'));
    const autoState = await send({ type: 'GET_STATE' });
    const auto = [...autoState.activeJobs, ...autoState.queuedJobs, ...autoState.history].find(j => j.title === 'Demo workshop');
    check('Download automatically selects the observed iframe playlist with its query intact', auto?.url === base + '/stream/playlist?demo=1');
    const autoDone = auto && await outcome(auto.job_id);
    check('embedded lesson downloads without source selection, sign-in, or expert flags', autoDone?.status === 'completed' && !autoDone.pass_cookies && !autoDone.custom_flags && mp4s(autoOut).length === 1);
    // Reproduce a v1.0.1 history entry for a page yt-dlp could not read. Retry must rescan that tab.
    const retryOut = path.join(work, 'out', 'rescan');
    const failedPage = await send({ type: 'ENQUEUE_JOB', job: { url: base + '/lesson', title: 'Original lesson page', output_dir: retryOut, pass_headers: false } });
    const failure = await outcome(failedPage.job_id);
    check('plain lesson URL is classified as needing a player source', failure?.error_code === 'MEDIA_SOURCE_NEEDED');
    await popup.click('[data-tab=historyTab]');
    const card = popup.locator('#historyJobList .job-card', { hasText: 'Original lesson page' }).first();
    await card.getByRole('button', { name: 'Retry', exact: true }).click();
    await popup.waitForFunction(() => document.querySelector('#queueTab').classList.contains('active'));
    const retriedState = await send({ type: 'GET_STATE' });
    const retriedJob = [...retriedState.activeJobs, ...retriedState.queuedJobs, ...retriedState.history].find(j => j.output_dir === retryOut && j.job_id !== failedPage.job_id);
    const result = retriedJob && await outcome(retriedJob.job_id);
    check('Retry recovers the current playlist without enabling cookies or headers', result?.status === 'completed' && result.url === auto.url && result.pass_headers === false && !result.pass_cookies && mp4s(retryOut).length === 1);
    await lesson.close();

    for (let c = 1; c <= CYCLES; c++) {
      console.log(`\n=== cycle ${c}/${CYCLES} ===`);
      let mark = site.log.length;

      // 1. logged out
      let j = await enqueue(true, `c${c}-loggedout`); let h = await outcome(j.id);
      check(`c${c}.1 logged out -> blocked as AUTH_REQUIRED`, h?.status === 'failed' && h.error_code === 'AUTH_REQUIRED' && !mp4s(j.out).length, `${h?.status} ${h?.error_code}`);
      const toast = await popup.evaluate(() => document.getElementById('toast').textContent);
      check(`c${c}.1 toast is a complete sentence, not cut off`, toast === 'This video needs your sign-in. Open History to retry.', JSON.stringify(toast));
      check(`c${c}.1 message is plain language`, /signed in/i.test(h?.error_message || ''), (h?.error_message || '').slice(0, 70));

      // real login through the real form
      const page = await ctx.newPage(); await page.goto(`${base}/login`);
      await page.fill('#u', 'krish'); await page.fill('#p', 'hunter2'); await page.click('#go'); await page.waitForURL('**/watch');
      const ck = (await ctx.cookies(base)).find((x) => x.name === 'session');
      check(`c${c} real login set an HttpOnly session cookie`, !!ck && ck.httpOnly, ck ? `httpOnly=${ck.httpOnly}` : 'none');
      check(`c${c} new login issued a new token`, site.issued.length === c, `${site.issued.length} tokens issued`);

      // 2. logged in, sharing OFF
      mark = site.log.length; j = await enqueue(false, `c${c}-noconsent`); const noConsent = j; h = await outcome(j.id);
      check(`c${c}.2 logged in but sharing OFF -> blocked`, h?.status === 'failed' && h.error_code === 'AUTH_REQUIRED' && !mp4s(j.out).length, `${h?.status} ${h?.error_code}`);
      check(`c${c}.2 browser cookie was NOT sent to the companion`, sawAfter(mark).length > 0 && sawAfter(mark).every((x) => !x.cookie), JSON.stringify(sawAfter(mark).map((x) => x.cookie)));

      // 3. logged in, sharing ON
      mark = site.log.length; j = await enqueue(true, `c${c}-consent`); h = await outcome(j.id);
      const files = mp4s(j.out);
      check(`c${c}.3 sharing ON -> downloaded`, h?.status === 'completed' && files.length === 1, `${h?.status} ${h?.error_code || ''}`);
      check(`c${c}.3 file is byte-identical`, files.length === 1 && sha(fs.readFileSync(files[0])) === clipSha);
      check(`c${c}.3 server saw the browser's cookie`, sawAfter(mark).some((x) => x.authed));

      // 4. the popup's own History button
      await popup.reload(); await popup.click('[data-tab=historyTab]');
      await popup.waitForTimeout(400);   // let the tab colour transition finish before asserting and screenshotting
      const tabs = await popup.evaluate(() => [...document.querySelectorAll('.tab-btn')].map((b) => `${b.dataset.tab}=${b.getAttribute('aria-selected')}`).join(','));
      check(`c${c}.4 History tab is the selected tab when its panel is shown`, tabs === 'downloadTab=false,queueTab=false,historyTab=true', tabs);
      const summary = await popup.locator('#historyJobList .job-card', { hasText: 'noconsent' }).first().locator('.job-progress-info').textContent();
      check(`c${c}.4 failed item shows a one-line reason`, summary === 'Needs your sign-in to save this.', JSON.stringify(summary));
      const btn = popup.locator('button', { hasText: 'Retry with my sign-in' }).first();
      const label = noConsent.id ? await btn.count() : 0;
      check(`c${c}.4 History offers "Retry with my sign-in" for the sign-in failure`, label > 0, `${label} button(s)`);
      if (SHOTS && c === 1) { fs.mkdirSync(SHOTS, { recursive: true }); await popup.screenshot({ path: path.join(SHOTS, '10-real-history-retry.png') }); }
      const seen = new Set(((await send({ type: 'GET_STATE' }))?.history || []).map((x) => x.job_id));
      if (label) await btn.click();
      let retried = null;
      for (let i = 0; i < 400 && !retried; i++) { retried = ((await send({ type: 'GET_STATE' }))?.history || []).find((x) => !seen.has(x.job_id)) || null; if (!retried) await sleep(300); }
      check(`c${c}.4 retry-with-sign-in completed`, retried?.status === 'completed', `${retried?.status} ${retried?.error_code || ''}`);
      check(`c${c}.4 the retry carried the sign-in, because the user chose it`, retried?.pass_cookies === true);

      // 5. stale cookie: server forgets the session, browser still holds the cookie
      await page.goto(`${base}/expire`); mark = site.log.length;
      j = await enqueue(true, `c${c}-stale`); h = await outcome(j.id);
      check(`c${c}.5 expired session with stale cookie -> blocked`, h?.status === 'failed' && h.error_code === 'AUTH_REQUIRED' && !mp4s(j.out).length, `${h?.status} ${h?.error_code}`);
      check(`c${c}.5 stale cookie WAS sent and rejected by the server`, sawAfter(mark).some((x) => x.cookie && !x.authed));

      // The stale-cookie failure had sign-in sharing ON, so the advice must be "sign in again", with a plain Retry.
      await popup.reload(); await popup.click('[data-tab=historyTab]'); await popup.waitForTimeout(400);
      const stale = popup.locator('#historyJobList .job-card', { hasText: `c${c}-stale` }).first();
      check(`c${c}.5 stale-cookie failure says to sign in again`, /sign in again/i.test(await stale.locator('.job-progress-info').textContent()));
      check(`c${c}.5 stale-cookie failure offers a plain Retry (sharing was already on)`, (await stale.locator('button').allTextContents()).join('|') === 'Retry', (await stale.locator('button').allTextContents()).join('|'));

      // 6. logout clears the browser cookie
      await page.goto(`${base}/logout`);
      check(`c${c}.6 logout removed the cookie from the browser`, !(await ctx.cookies(base)).some((x) => x.name === 'session'));
      await page.close();
      if (SHOTS && c === CYCLES) { await popup.waitForTimeout(400); await popup.screenshot({ path: path.join(SHOTS, '11-real-after-cycles.png') }); }
    }

    console.log('\n=== global checks ===');
    const state = JSON.stringify(await send({ type: 'GET_STATE' }));
    const stored = JSON.stringify(await sw.evaluate(() => new Promise((r) => chrome.storage.local.get(null, r))));
    check('no session token in the extension state or storage', site.issued.every((t) => !state.includes(t) && !stored.includes(t)));
    const leaks = [];
    (function walk(d) { for (const f of fs.readdirSync(d, { withFileTypes: true })) { const p = path.join(d, f.name);
      if (f.isDirectory()) walk(p); else if (fs.statSync(p).size < 5e6 && !/yt-dlp|ffmpeg|ffprobe/.test(f.name)) { const t = fs.readFileSync(p, 'latin1'); for (const tok of site.issued) if (t.includes(tok)) leaks.push(path.relative(HOME, p)); } } })(HOME);
    check('no session token in any file the companion wrote (logs, state)', !leaks.length, leaks.join(', '));
    const tmpLeft = fs.readdirSync(jobTemp).filter((f) => f.startsWith('ytdlp-cookies-'));
    check('no temp cookie files left behind', !tmpLeft.length, tmpLeft.join(', '));
    check('popup had no uncaught JavaScript errors', !pageErrors.length, pageErrors.join(' | ').slice(0, 200));
  } catch (e) {
    check('test run completed without crashing', false, String(e && e.stack || e).split('\n').slice(0, 3).join(' | '));
  } finally {
    await ctx.close().catch(() => {}); site.server.close();
  }
  console.log(`\n${total - failed}/${total} checks passed, ${failed} failed. Workdir: ${work}`);
  if (!failed) fs.rmSync(work, { recursive: true, force: true });
  process.exit(failed ? 1 : 0);
})();
