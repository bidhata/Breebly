// Regression / property tests for bugs fixed in the Breebly extension (see /root/audit/history_bugs.md).
// Run: node --test scripts/prop/regressions.prop.test.js      (PROP_SEED=<n> replays; PROP_KNOWN_BUGS=1 runs known-bug tests)
// Functions are loaded from the real extension sources via scripts/prop/load.js.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const path = require('path');
const { load, extract, ROOT } = require('./load');

// ---- helpers ---------------------------------------------------------------------------------
const SEED = process.env.PROP_SEED ? Number(process.env.PROP_SEED) : (Date.now() ^ (process.pid << 8)) >>> 0;
console.log(`# seed=${SEED} (replay with PROP_SEED=${SEED})`);
function rng(seed) { // mulberry32
  let a = seed >>> 0;
  return () => { a = (a + 0x6D2B79F5) >>> 0; let t = a; t = Math.imul(t ^ (t >>> 15), t | 1); t ^= t + Math.imul(t ^ (t >>> 7), t | 61); return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };
}
const R = rng(SEED);
const int = (lo, hi) => lo + Math.floor(R() * (hi - lo + 1));
const pick = (a) => a[int(0, a.length - 1)];
const str = (alpha, lo, hi) => Array.from({ length: int(lo, hi) }, () => alpha[int(0, alpha.length - 1)]).join('');
const label = () => str('abcdefghijklmnopqrstuvwxyz0123456789', 1, 10).replace(/^(\d)/, 'a$1');
const N = 300;

// load.js's extract() is not comment-aware: an apostrophe inside a // comment (e.g. "user's" in popup.js renderHistory)
// makes it report "unterminated function". Drop whole-line comments before extracting.
const stripLineComments = (src) => src.split('\n').filter((l) => !/^\s*\/\//.test(l)).join('\n');

const PUBLIC_SUFFIXES = ['co.uk', 'org.uk', 'ac.uk', 'gov.uk', 'com.au', 'net.au', 'co.in', 'co.jp', 'ac.jp', 'co.nz', 'com.br', 'co.za', 'com.cn'];
const PLAIN_TLDS = ['com', 'org', 'net', 'io', 'tv', 'info', 'video', 'online'];

// ---- Bug 9: formatNetscapeCookies -------------------------------------------------------------
const { formatNetscapeCookies } = load('extension/background.js', ['formatNetscapeCookies']);
function randCookie() {
  const dom = [...Array.from({ length: int(0, 2) }, label), label(), pick(PLAIN_TLDS)].join('.');
  const c = { name: R() < 0.1 ? '' : 'c' + label(), domain: R() < 0.1 ? '' : (R() < 0.5 ? '.' + dom : dom), value: R() < 0.1 ? undefined : str('abcXYZ019_-=', 0, 20) };
  if (R() < 0.7) c.path = '/' + label();
  if (R() < 0.5) c.secure = true;
  if (R() < 0.5) c.hostOnly = R() < 0.5;
  if (R() < 0.6) c.expirationDate = R() < 0.5 ? int(1, 2e9) + R() : undefined;
  return c;
}
test('Bug9: Netscape lines — header, skipping, dot/flag rules, session expiry 0, 7 tab fields', () => {
  for (let i = 0; i < N; i++) {
    const cookies = Array.from({ length: int(0, 12) }, randCookie);
    const out = formatNetscapeCookies(cookies).split('\n');
    assert.equal(out[0], '# Netscape HTTP Cookie File');
    const body = out.filter((l) => l && !l.startsWith('#'));
    const valid = cookies.filter((c) => c.name && c.domain);
    assert.equal(body.length, valid.length, 'nameless/domainless cookies must be skipped, others kept');
    body.forEach((line, k) => {
      const c = valid[k];
      const f = line.split('\t');
      assert.equal(f.length, 7, line);
      const dotted = c.domain.startsWith('.') || !c.hostOnly;
      assert.equal(f[0], c.domain.startsWith('.') ? c.domain : (c.hostOnly ? c.domain : '.' + c.domain));
      assert.equal(f[1], dotted ? 'TRUE' : 'FALSE', 'flag');
      assert.equal(f[0].startsWith('.'), dotted, 'leading dot iff TRUE flag');
      assert.equal(f[2], c.path || '/');
      assert.equal(f[3], c.secure ? 'TRUE' : 'FALSE');
      assert.equal(f[4], String(c.expirationDate ? Math.round(c.expirationDate) : 0), 'session cookies use 0');
      assert.equal(f[5], c.name);
      assert.equal(f[6], c.value || '');
    });
  }
});

// ---- Bugs 2/4, 4a6cbab: background state (history merge, addToHistory, error_code) -----------
function loadBackground(names, extraStubs = '') {
  const src = fs.readFileSync(path.join(ROOT, 'extension/background.js'), 'utf8');
  const code = names.map((n) => extract(src, n)).join('\n');
  const pre = `
    let history = [], activeJobs = {}, queuedJobs = [], bootstrapStatus = null, hostConnected = true, hostEngine = null;
    let snapshotReady = false; const nativePort = {}, manualCookies = new Map();
    function saveQueue() {}
    const calls = { sent: [], getAll: [], stored: [] };
    const navigator = { userAgent: 'UA' };
    const api = { storage: { local: { set: (o) => calls.stored.push(o), get: (k, cb) => cb({}) } },
                  cookies: { getAll: async (q) => { calls.getAll.push(q); return (cookieDb(q) || []); } } };
    let cookieDb = () => [];
    function sendNativeMessage(m) { calls.sent.push(m); return sendOk; }
    let sendOk = true;
    function syncState() {} function broadcastToPopup() {} function checkQueue() {} function generateUUID() { return 'uuid'; }
    ${extraStubs}`;
  const body = `${pre}\n${code}\nreturn { ${names.join(', ')}, calls,
    getHistory: () => history, setHistory: (h) => { history = h; }, activeJobs,
    setCookieDb: (f) => { cookieDb = f; }, setSendOk: (v) => { sendOk = v; } };`;
  return new Function(body)();
}

const CODES = ['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', 'CANCELLED', 'YTDLP_ERROR', 'INTERRUPTED', '', undefined];

test('Bug4: list_jobs_result keeps the extension-side pass_cookies flag the host does not know (+4a6cbab normalisation)', () => {
  const bg = loadBackground(['handleNativeMessage']);
  for (let i = 0; i < N; i++) {
    const ids = Array.from({ length: int(1, 8) }, (_, k) => `job-${k}-${label()}`);
    const known = ids.filter(() => R() < 0.7).map((id) => ({ job_id: id, pass_cookies: R() < 0.5 }));
    bg.setHistory(known.map((k) => ({ ...k })));
    const hostList = ids.map((id) => {
      const j = { job_id: id };
      if (R() < 0.5) j.state = pick(['completed', 'failed', 'interrupted']);
      if (R() < 0.3) j.status = pick(['completed', 'failed']);
      if (R() < 0.5) j.format = 'mp3';
      if (R() < 0.2) j.pass_cookies = R() < 0.5; // host value, when present, wins
      return j;
    });
    bg.handleNativeMessage({ event: 'list_jobs_result', history: hostList });
    const out = bg.getHistory();
    assert.equal(out.length, hostList.length);
    out.forEach((o, k) => {
      const h = hostList[k], prev = known.find((x) => x.job_id === h.job_id);
      const expected = h.pass_cookies !== undefined ? !!h.pass_cookies : !!(prev && prev.pass_cookies);
      assert.equal(o.pass_cookies, expected, `pass_cookies lost for ${h.job_id}`);
      assert.equal(typeof o.pass_cookies, 'boolean');
      assert.equal(o.status, h.status || h.state || 'completed');
      assert.equal(o.format, h.format || 'mp4');
      assert.equal(typeof o.quality, 'string');
    });
  }
});

test('Bug2: addToHistory / job_error keep error_code and pass_cookies; missing fields never undefined (4a6cbab)', () => {
  const bg = loadBackground(['addToHistory', 'handleNativeMessage']);
  for (let i = 0; i < N; i++) {
    bg.setHistory([]);
    const job = { job_id: 'j' + i };
    for (const k of ['title', 'url', 'format', 'quality', 'status', 'state', 'output_dir', 'filename', 'error_message', 'error_code', 'completed_at']) {
      if (R() < 0.5) job[k] = k === 'error_code' ? pick(CODES) : str('abc', 0, 5);
    }
    if (R() < 0.7) job.pass_cookies = R() < 0.5;
    bg.addToHistory(job);
    const h = bg.getHistory()[0];
    assert.equal(h.error_code, job.error_code || '');
    assert.equal(h.pass_cookies, !!job.pass_cookies);
    for (const k of ['title', 'url', 'format', 'quality', 'status', 'output_dir', 'filename', 'error_message', 'error_code', 'completed_at']) {
      assert.equal(typeof h[k], 'string', `${k} must be a string, got ${typeof h[k]}`);
    }
    assert.ok(h.format && h.status && h.title, 'format/status/title never empty (toUpperCase TypeError)');

    // the same through the real job_error handler
    const code = pick(['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', 'YTDLP_ERROR', 'CANCELLED']);
    const pc = R() < 0.5;
    bg.activeJobs['e' + i] = { job_id: 'e' + i, url: 'https://x.com', pass_cookies: pc };
    bg.handleNativeMessage({ event: 'job_error', job_id: 'e' + i, code, message: 'm' });
    const e = bg.getHistory()[0];
    assert.equal(e.error_code, code);
    assert.equal(e.pass_cookies, pc);
    assert.equal(e.status, code === 'CANCELLED' ? 'cancelled' : 'failed');
  }
});

// ---- Bugs 2/3, da80c69/5bb3863: dispatchJob cookie collection --------------------------------
test('Bug2/3: no cookie is read unless pass_cookies; public suffixes and IPs are never queried', async () => {
  for (let i = 0; i < 80; i++) {
    const bg = loadBackground(['dispatchJob', 'cookieLookupUrls', 'formatNetscapeCookies']);
    const suffix = pick(PUBLIC_SUFFIXES), reg = label();
    const host = pick([`www.${reg}.${suffix}`, `${reg}.${suffix}`, `${label()}.${reg}.com`, `${int(1, 254)}.${int(0, 255)}.${int(0, 255)}.${int(1, 254)}`, 'localhost']);
    const url = `https://${host}/watch?v=${label()}`;
    const optIn = R() < 0.5;
    bg.activeJobs['x' + i] = {};
    await bg.dispatchJob({ job_id: 'x' + i, url, pass_cookies: optIn });
    const queried = bg.calls.getAll;
    if (!optIn) {
      assert.equal(queried.length, 0, 'cookies read without opt-in');
      assert.equal(bg.calls.sent[0].cookies, null, 'cookies sent without opt-in');
      continue;
    }
    assert.deepEqual(queried, [{ url }], `cookie lookup widened beyond ${host}`);
  }
});

test('A tenant on an unlisted hosting provider exports only cookies applicable to its media URL', async () => {
  const bg = loadBackground(['dispatchJob', 'cookieLookupUrls', 'formatNetscapeCookies']);
  const page = 'https://alice.unknown-hosting.example/video';
  const own = { domain: 'alice.unknown-hosting.example', hostOnly: true, name: 'session', value: 'own', path: '/' };
  const sibling = { ...own, domain: 'bob.unknown-hosting.example', value: 'sibling' };
  bg.setCookieDb((query) => query.url === page ? [own] : [own, sibling]);
  bg.activeJobs.tenant = {};
  await bg.dispatchJob({ job_id: 'tenant', url: page, pass_cookies: true });
  assert.deepEqual(bg.calls.getAll, [{ url: page }]);
  assert.match(bg.calls.sent[0].cookies, /session\town/);
  assert.doesNotMatch(bg.calls.sent[0].cookies, /sibling/);
});

test('da80c69/5bb3863: Google Accounts URL for HTTPS YouTube pages only; cookies de-duplicated into the start message', async () => {
  for (let i = 0; i < 60; i++) {
    const bg = loadBackground(['dispatchJob', 'cookieLookupUrls', 'formatNetscapeCookies']);
    const sub = pick(['www', 'm', 'music', label()]);
    const isYt = R() < 0.5;
    const host = isYt ? `${sub}.youtube.com` : pick([`${sub}.${label()}.com`, 'youtube.com.example', 'notyoutube.com']);
    const db = [];
    for (let k = 0; k < int(1, 6); k++) db.push({ name: 'n' + k, value: 'v' + k, domain: pick(['.google.com', 'google.com', '.youtube.com', 'youtube.com', '.' + host.split('.').slice(-2).join('.')]), path: '/', hostOnly: false });
    // every query returns everything (forces duplicates)
    bg.setCookieDb(() => db);
    bg.activeJobs['y' + i] = {};
    await bg.dispatchJob({ job_id: 'y' + i, url: `https://${host}/watch?v=1`, pass_cookies: true });
    const expected = [{ url: `https://${host}/watch?v=1` }];
    if (isYt) expected.push({ url: 'https://accounts.google.com/' });
    assert.deepEqual(bg.calls.getAll, expected);
    const sent = bg.calls.sent.find((m) => m.action === 'start');
    const lines = sent.cookies.split('\n').filter((l) => l && !l.startsWith('#'));
    const keys = lines.map((l) => { const f = l.split('\t'); return `${f[0].replace(/^\./, '')}|${f[2]}|${f[5]}`; });
    assert.equal(new Set(lines).size, lines.length, 'duplicate cookie lines');
    assert.ok(lines.length > 0 && keys.length === lines.length);
  }
});

// ---- Popup (DOM-driven): retry opt-in, toUpperCase TypeError, toasts --------------------------
function fakeEl() {
  const el = { children: [], handlers: {}, className: '', textContent: '', style: {}, attrs: {}, title: '', innerHTML: '',
    appendChild(c) { this.children.push(c); return c; }, addEventListener(e, f) { this.handlers[e] = f; },
    setAttribute(k, v) { this.attrs[k] = v; }, querySelector() { return null; },
    classList: { add() {}, remove() {}, contains() { return false; } } };
  return el;
}
function loadPopup(names, over = {}) {
  const sent = [], toasts = [], tabs = [];
  const emptyHistoryMsg = fakeEl(), historyJobList = fakeEl();
  const globals = {
    document: { createElement: fakeEl }, api: { runtime: { sendMessage: (m, cb) => { sent.push(m); if (cb) cb({ ok: true }); } } },
    historyJobList, emptyHistoryMsg, activeProgress: new Map(), switchTab: (t) => tabs.push(t), showToast: (m) => toasts.push(m), loadState: () => {},
    updateHostStatus() {}, updateBootstrapStatus() {}, renderQueue() {}, renderHistory() {}, downloadDirInput: { value: '' },
    ...over,
  };
  const src = stripLineComments(fs.readFileSync(path.join(ROOT, 'extension/popup/popup.js'), 'utf8'));
  const keys = Object.keys(globals);
  const mod = new Function(...keys, `${names.map((n) => extract(src, n)).join('\n')}\nreturn { ${names.join(', ')} };`)(...keys.map((k) => globals[k]));
  return { ...mod, sent, toasts, tabs, historyJobList };
}
const POPUP_FNS = ['servicePage', 'renderHistory', 'createJobCard', 'failureSummary', 'errorToast', 'truncate', 'truncateAtWord', 'handleBackgroundMessage'];
const buttonsOf = (card) => card.children.find((c) => c.className === 'job-card-actions').children.filter((b) => /btn/.test(b.className));

test('Bug2: history Retry never turns on cookie sharing by itself; only "Retry with my sign-in" does', () => {
  for (let i = 0; i < N; i++) {
    const p = loadPopup(POPUP_FNS);
    const job = { job_id: 'j', url: 'https://a.com/v', title: 't', format: pick(['mp4', 'mp3']), quality: pick(['best', '720p', '']), output_dir: '/d',
      status: pick(['failed', 'completed', 'cancelled']), error_code: pick(CODES), error_message: R() < 0.5 ? 'boom' : '' };
    const pc = pick([true, false, undefined]);
    if (pc !== undefined) job.pass_cookies = pc;
    p.renderHistory([job]);
    const retry = buttonsOf(p.historyJobList.children[0]).find((b) => /Retry/.test(b.textContent));
    assert.ok(retry, 'retry button');
    const explicit = job.error_code === 'AUTH_REQUIRED' && !job.pass_cookies;
    assert.equal(retry.textContent, explicit ? 'Retry with my sign-in' : 'Retry');
    retry.handlers.click();
    const msg = p.sent.find((m) => m.type === 'ENQUEUE_JOB');
    assert.equal(msg.job.pass_cookies, explicit ? true : !!job.pass_cookies, `retry of ${JSON.stringify(job)}`);
    if (!job.pass_cookies && !explicit) assert.equal(msg.job.pass_cookies, false, 'silent cookie sharing');
    for (const k of ['url', 'title', 'format', 'quality', 'output_dir']) assert.equal(msg.job[k], job[k]);
    assert.deepEqual(p.tabs, ['queueTab']);
  }
});

test('Bug2: the sign-in checkbox ships unchecked (opt-in)', () => {
  const html = fs.readFileSync(path.join(ROOT, 'extension/popup/popup.html'), 'utf8');
  const tag = /<input[^>]*id="passCookiesCheckbox"[^>]*>/.exec(html);
  assert.ok(tag, 'checkbox present');
  assert.ok(!/\schecked(\s|=|>|\/)/.test(tag[0]), tag[0]);
});

test('4a6cbab: rendering history/queue cards never throws on missing status/state/format/title/url', () => {
  const p = loadPopup(POPUP_FNS);
  for (let i = 0; i < N; i++) {
    const job = {};
    for (const k of ['job_id', 'title', 'url', 'filename', 'format', 'quality', 'status', 'state', 'output_dir', 'error_message', 'error_code', 'percent', 'speed', 'eta']) {
      if (R() < 0.4) job[k] = k === 'percent' ? R() * 100 : (R() < 0.15 ? null : str('abcDEF', 0, 6));
    }
    assert.doesNotThrow(() => p.renderHistory([job, {}]), JSON.stringify(job));
    assert.doesNotThrow(() => p.createJobCard(job, R() < 0.5), JSON.stringify(job));
  }
  // source-level guard: the status badge text is computed from a defaulted value
  const f = extract(stripLineComments(fs.readFileSync(path.join(ROOT, 'extension/popup/popup.js'), 'utf8')), 'renderHistory');
  assert.ok(/job\.status \|\| job\.state \|\| 'completed'/.test(f));
});

// ---- Bug 10: toast / history wording ---------------------------------------------------------
const SENTENCE = /^[A-Z][^]*[.!?]$/;
test('Bug10: errorToast/failureSummary give complete sentences for every known code', () => {
  const p = loadPopup(POPUP_FNS);
  for (let i = 0; i < N; i++) {
    const msg = str('abcdefghij klmnop', 0, 400);
    for (const code of ['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', 'CANCELLED']) {
      const t = p.errorToast(code, msg);
      assert.match(t, SENTENCE, t);
      assert.ok(!t.includes('...') && !t.includes('…'), `${code} toast truncated: ${t}`);
      assert.ok(t.length <= 80);
    }
    for (const code of ['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA']) {
      for (const pc of [true, false, undefined]) {
        const s = p.failureSummary({ error_code: code, pass_cookies: pc, error_message: msg });
        assert.match(s, SENTENCE, s);
        assert.ok(!s.includes('...') && !s.includes('…'), s);
      }
    }
    // the wording depends on whether sharing was on (Bug2 follow-up)
    assert.notEqual(p.failureSummary({ error_code: 'AUTH_REQUIRED', pass_cookies: true }), p.failureSummary({ error_code: 'AUTH_REQUIRED', pass_cookies: false }));
  }
});

test('Bug10: failureSummary for a generic failure carries the full host message, never cut', () => {
  const p = loadPopup(POPUP_FNS);
  for (let i = 0; i < N; i++) {
    const m = str('abcdefghij klmnop', 1, 400);
    const s = p.failureSummary({ error_code: pick(['YTDLP_ERROR', undefined, '']), error_message: m });
    assert.ok(s.endsWith(m), 'message cut');
    assert.match(s, /^Could not finish: /);
  }
});

test('Bug10: errorToast for a generic failure ends on a whole word instead of cutting mid-word', (t) => {
  const p = loadPopup(POPUP_FNS);
  for (let i = 0; i < N; i++) {
    const words = Array.from({ length: int(15, 40) }, () => str('abcdefghij', 3, 12));
    const m = words.join(' ');
    const out = p.errorToast('YTDLP_ERROR', m).replace(/^Could not finish: /, '');
    const body = out.replace(/\.\.\.$/, '');
    assert.ok(body === m || m.startsWith(body + ' ') || m === body, `cut mid-word: "${out}"`);
  }
});

test('da80c69: JOB_ERROR always surfaces exactly one toast built by errorToast, even with no payload', () => {
  for (let i = 0; i < N; i++) {
    const p = loadPopup(POPUP_FNS);
    const data = pick([undefined, {}, { message: str('abc ', 0, 90) }, { code: pick(CODES), message: str('abc ', 0, 90) }]);
    p.handleBackgroundMessage({ type: 'JOB_ERROR', job_id: 'x', data });
    assert.equal(p.toasts.length, 1);
    assert.equal(p.toasts[0], p.errorToast(data && data.code, (data && data.message) ? data.message : 'Something went wrong'));
    assert.ok(p.toasts[0].length > 0);
  }
});
