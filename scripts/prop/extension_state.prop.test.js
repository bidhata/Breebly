// Stateful property tests: the REAL background.js / popup.js are executed in node:vm with stubbed chrome.*
// and a fake DOM (see gen.js). Event sequences are replayed through the real onMessage / native-message handlers.
// Run: node --test scripts/prop/extension_state.prop.test.js   (PROP_SEED=n replays; PROP_KNOWN_BUGS=1 runs known-bug tests)
const test = require('node:test');
const assert = require('node:assert/strict');
const G = require('./gen');

const SEED = G.seedFromEnv();
console.log(`[extension_state] seed=${SEED}  (replay: PROP_SEED=${SEED})`);

// ---------------------------------------------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------------------------------------------
const R = G.rng(SEED);

// Buttons rendered for one history item by the real popup code.
function histButtons(p, job) {
  p.call(`renderHistory(${JSON.stringify([job])})`);
  return p.walk(p.els.historyJobList).filter((el) => el.listeners && el.listeners.click);
}

// Connect the stubbed background to a "companion" that has said hello.
function connected(opts) {
  const h = G.loadBackground(opts);
  h.msg({ type: 'GET_STATE' });                 // first use opens the native port
  h.host({ event: 'hello_result', engine: {} });
  h.host({ event: 'list_jobs_result', history: [], active_jobs: [], queued_jobs: [] });
  return h;
}
const ids = (h, expr) => h.peek(expr);
const startsFor = (h, id) => h.log.sent.filter((m) => m.job_id === id).map((m) => m.action);

// ---------------------------------------------------------------------------------------------------------------
// queue / concurrency invariants
// ---------------------------------------------------------------------------------------------------------------
test('ST-01 random replay: active <= limit, ids unique, history <= 50 and unique, queue drains (seeded, 40 runs x 150 steps)', async () => {
  for (let run = 0; run < 40; run++) {
    const h = connected({ store: { maxConcurrent: 1 } });
    let limit = 1, cap = 1;   // cap: lowering the limit keeps running jobs, so active may briefly exceed it
    const trace = [];
    for (let step = 0; step < 150; step++) {
      const active = ids(h, 'Object.keys(activeJobs)');
      const roll = R.int(0, 9);
      if (roll <= 3) { trace.push('enqueue'); h.msg({ type: 'ENQUEUE_JOB', job: { url: `https://e.com/${step}` } }); }
      else if (roll <= 6 && active.length) { const id = R.pick(active); trace.push('finish ' + id); h.host(R.bool() ? { event: 'job_complete', job_id: id } : { event: 'job_error', job_id: id, code: 'YTDLP_ERROR', message: 'x' }); }
      else if (roll === 7) { limit = R.int(1, 3); trace.push('limit ' + limit); h.store.maxConcurrent = limit; h.msg({ type: 'SET_CONCURRENCY', limit }); cap = Math.max(limit, active.length); }
      else if (roll === 8 && active.length) { const id = R.pick(active); trace.push('ghost ' + id); h.host({ event: 'job_complete', job_id: id }); h.host({ event: 'job_complete', job_id: id }); } // duplicate delivery
      else { const q = ids(h, 'queuedJobs'); if (q.length) { trace.push('cancel queued'); h.msg({ type: 'CANCEL_JOB', job_id: R.pick(q).job_id }); } }
      await h.tick();
      const act = ids(h, 'Object.keys(activeJobs)'), que = ids(h, 'queuedJobs').map((j) => j.job_id), hist = ids(h, 'history').map((j) => j.job_id);
      const why = `run ${run} step ${step} seed ${SEED}: ${trace.slice(-6).join(' | ')}`;
      if (act.length <= limit) cap = limit;
      assert.ok(act.length <= cap, `active ${act.length} > allowed ${cap} (limit ${limit}): a job started while the limit was reached (${why})`);
      assert.equal(new Set([...act, ...que]).size, act.length + que.length, `an id is both active and queued, or repeated (${why})`);
      assert.ok(hist.length <= 50 && new Set(hist).size === hist.length, `history ${hist.length}, unique ${new Set(hist).size} (${why})`);
      if (que.length) assert.ok(act.length >= limit, `work not conserved: ${que.length} queued but only ${act.length}/${limit} active (${why})`);
    }
  }
});

test('ST-02 connection lifecycle: one connect, hello then get_default_dirs then list_jobs, unique request ids, GET_STATE never reconnects', () => {
  const h = G.loadBackground();
  h.msg({ type: 'GET_STATE' }); h.msg({ type: 'GET_STATE' }); h.msg({ type: 'GET_STATE' });
  assert.equal(h.log.connects, 1);
  assert.deepEqual(h.log.sent.slice(0, 4).map((m) => m.action), ['hello', 'get_default_dirs', 'set_concurrency', 'list_jobs']);
  const reqs = h.log.sent.map((m) => m.request_id);
  assert.equal(new Set(reqs).size, reqs.length, 'request ids must be unique');
  h.msg({ type: 'RECONNECT_HOST' });
  assert.equal(h.log.connects, 2);
  assert.ok(h.log.ports[0].disconnected, 'the old port must be closed before reconnecting');
});

test('ST-03 connection state is truthful: false until hello, RECONNECT waits for hello, a dead host is broadcast to the popup', async () => {
  const h = G.loadBackground();
  assert.equal(h.msg({ type: 'GET_STATE' }).hostConnected, false, 'connectNative returning is not "connected"');
  let answer; h.chrome.runtime.onMessage.listeners[0]({ type: 'RECONNECT_HOST' }, {}, (x) => { answer = x; });
  await h.tick();
  assert.equal(answer, undefined, 'RECONNECT_HOST answered before the companion said hello');
  h.host({ event: 'hello_result', engine: {} }); await h.tick();
  assert.deepEqual(JSON.parse(JSON.stringify(answer)), { hostConnected: true });
  assert.equal(h.msg({ type: 'GET_STATE' }).hostConnected, true);

  const before = h.log.broadcasts.length;
  h.disconnectLast(); await h.tick();
  const after = h.log.broadcasts.slice(before);
  assert.ok(after.some((m) => m.type === 'HOST_STATUS' && m.connected === false), 'popup never told the companion is gone');
  assert.equal(h.peek('hostConnected'), false);

  // a missing companion: the reconnect attempt is answered "false" as soon as the disconnect is seen
  let missing; h.chrome.runtime.onMessage.listeners[0]({ type: 'RECONNECT_HOST' }, {}, (x) => { missing = x; });
  h.disconnectLast(); await h.tick();
  assert.deepEqual(JSON.parse(JSON.stringify(missing)), { hostConnected: false });
});

test('ST-04 a companion that dies mid-download: running jobs fail visibly, the queue is not lost, and resumes when the companion is back', async () => {
  const h = connected({ store: { maxConcurrent: 1 } });
  const a = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/a' } }).job_id;
  const b = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/b' } }).job_id; await h.tick();
  assert.deepEqual([ids(h, 'Object.keys(activeJobs)'), ids(h, 'queuedJobs').length], [[a], 1]);

  h.disconnectLast(); await h.tick();
  const hist = ids(h, 'history');
  assert.equal(hist[0].job_id, a); assert.equal(hist[0].status, 'interrupted'); assert.equal(hist[0].error_code, 'INTERRUPTED');
  assert.deepEqual(ids(h, 'Object.keys(activeJobs)'), [], 'a job nobody is running must not stay "active"');
  assert.equal(ids(h, 'queuedJobs').length, 1, 'waiting jobs must survive the outage');
  assert.deepEqual(startsFor(h, b), [], 'must not start jobs against a dead companion');

  h.msg({ type: 'GET_STATE' }); h.host({ event: 'hello_result', engine: {} }); h.host({ event: 'list_jobs_result', history: [] }); await h.tick();   // the companion is back
  assert.deepEqual(ids(h, 'Object.keys(activeJobs)'), [b], 'queued job should start once the companion answers hello');
});

test('ST-05 raising "Downloads at once" starts waiting jobs immediately', async () => {
  const h = connected({ store: { maxConcurrent: 1 } });
  h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/a' } }); h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/b' } }); await h.tick();
  assert.equal(ids(h, 'queuedJobs').length, 1);
  h.msg({ type: 'SET_CONCURRENCY', limit: 2 }); await h.tick();
  assert.equal(ids(h, 'queuedJobs').length, 0, 'B still waiting although the limit is now 2');
  assert.equal(ids(h, 'Object.keys(activeJobs)').length, 2);
  assert.equal(h.store.maxConcurrent, 2, 'the background stores the limit itself, not only the popup');
});

test('ST-06 cancelling while cookies are being collected never reaches the companion and ends as cancelled', async () => {
  let release; const gate = new Promise((r) => { release = r; });
  const h = connected({ cookieGate: () => gate });
  const { job_id } = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/a', pass_cookies: true } }); await h.tick();
  h.msg({ type: 'CANCEL_JOB', job_id });
  release(); await h.tick(10);
  assert.deepEqual(startsFor(h, job_id), [], 'neither start nor cancel should be sent for a job that never started');
  assert.equal(ids(h, 'history')[0].status, 'cancelled');
  assert.deepEqual(ids(h, 'Object.keys(activeJobs)'), []);
});

test('ST-07 the companion\'s job list is capped at 50 and unique by job_id', () => {
  const h = connected();
  h.host({ event: 'list_jobs_result', history: Array.from({ length: 60 }, (_, i) => ({ job_id: 'j' + (i % 55), status: 'completed' })) });
  const hist = ids(h, 'history').map((j) => j.job_id);
  assert.ok(hist.length <= 50 && new Set(hist).size === hist.length, `len=${hist.length} unique=${new Set(hist).size}`);
});

test('ST-08 startup waits for saved retry settings before requesting the authoritative job list', () => {
  const h = G.loadBackground({ store: { history: [{ job_id: 'old' }, { job_id: 'fresh', pass_headers: false, playlist: true }] }, deferStorage: true });
  h.msg({ type: 'GET_STATE' });
  assert.ok(!h.log.sent.some((m) => m.action === 'list_jobs'));
  h.flushStorage();
  assert.equal(h.log.sent.filter((m) => m.action === 'list_jobs').length, 1);
  h.host({ event: 'list_jobs_result', history: [{ job_id: 'fresh', state: 'interrupted' }] });
  const history = ids(h, 'history');
  assert.deepEqual(history.map((job) => job.job_id), ['fresh']);
  assert.equal(history[0].status, 'interrupted');
  assert.equal(history[0].pass_headers, false);
  assert.equal(history[0].playlist, true);
});

test('Clearing history during startup does not bring back saved retry settings', () => {
  const h = G.loadBackground({ store: { history: [{ job_id: 'old', pass_cookies: true }] }, deferStorage: true });
  h.msg({ type: 'CLEAR_HISTORY' });
  h.flushStorage();
  assert.deepEqual(h.peek('history'), []);
  assert.equal(h.log.sent.filter((m) => m.action === 'list_jobs').length, 1);
});

test('Retry of an older record with no header preference keeps header sharing off', () => {
  const h = connected();
  h.host({ event: 'list_jobs_result', history: [{ job_id: 'legacy', state: 'failed', url: 'https://e.com/clip' }] });
  const p = G.loadPopup();
  histButtons(p, h.peek('history')[0]).find((b) => b.textContent === 'Retry').listeners.click[0]();
  const retry = p.sent.find((m) => m.type === 'ENQUEUE_JOB');
  assert.equal(retry.job.pass_headers, false);
  assert.equal(retry.job.pass_cookies, false);
});

test('ST-09 restart reconciles dispatched jobs and resumes waiting jobs in FIFO order', async () => {
  const h = connected();
  const queued = ['a', 'b', 'c'].map((name) => h.msg({ type: 'ENQUEUE_JOB', job: { url: `https://e.com/${name}`, title: name, pass_headers: false } }).job_id);
  const [a, b, c] = queued;
  const next = G.loadBackground({ store: h.store });
  next.host({ event: 'hello_result', engine: {} });
  assert.deepEqual(next.log.sent.filter((msg) => msg.action === 'start'), []);
  next.host({ event: 'list_jobs_result', history: [{ job_id: a, state: 'interrupted' }] });
  assert.deepEqual(ids(next, 'history').map((job) => [job.job_id, job.status]), [[a, 'interrupted']]);
  assert.deepEqual(ids(next, 'queuedJobs').map((job) => job.job_id), [c]);
  next.host({ event: 'job_complete', job_id: b });
  assert.deepEqual(next.log.sent.filter((m) => m.action === 'start').map((m) => m.job_id), [b, c]);
  assert.deepEqual(next.store.downloadQueue.waiting, []);
});

test('Reconnect configures the host before releasing three restored downloads', () => {
  const waiting = ['a', 'b', 'c', 'd'].map((id) => ({ job_id: id, url: `https://e.com/${id}` }));
  const h = G.loadBackground({ store: { maxConcurrent: 3, downloadQueue: { waiting } } });
  h.host({ event: 'hello_result', engine: {} });
  assert.equal(h.log.sent.find((m) => m.action === 'set_concurrency').limit, 3);
  assert.equal(h.log.sent.filter((m) => m.action === 'start').length, 0);
  h.host({ event: 'list_jobs_result', history: [] });
  assert.deepEqual(h.log.sent.filter((m) => m.action === 'start').map((m) => m.job_id), ['a', 'b', 'c']);
  h.disconnectLast();
  h.msg({ type: 'GET_STATE' });
  h.host({ event: 'hello_result', engine: {} });
  h.host({ event: 'list_jobs_result', history: [] });
  assert.deepEqual(h.log.sent.filter((m) => m.action === 'set_concurrency').map((m) => m.limit), [3, 3]);
  assert.deepEqual(h.log.sent.filter((m) => m.action === 'start').map((m) => m.job_id), ['a','b','c','d']);
});

test('Recovered jobs already owned or completed are not replayed; stale port events are ignored', () => {
  const local = (id) => ({ job_id: id, url: `https://e.com/${id}` });
  const h = G.loadBackground({ store: { downloadQueue: { dispatched: [local('live')], waiting: [local('done'), local('next')] } } });
  const old = h.log.ports[0];
  h.msg({ type: 'RECONNECT_HOST' });
  old.onMessage.listeners[0]({ event: 'list_jobs_result', history: [] });
  h.host({ event: 'hello_result', engine: {} });
  h.host({ event: 'list_jobs_result', active_jobs: ['live'], history: [{ job_id: 'live', state: 'downloading' }, { job_id: 'done', state: 'completed' }] });
  assert.deepEqual(ids(h, 'history').map((j) => j.job_id), ['done']);
  assert.deepEqual(ids(h, 'Object.keys(activeJobs)'), ['live']);
  assert.ok(!h.log.sent.some((m) => m.action === 'start'));
  h.host({ event: 'job_complete', job_id: 'live' });
  assert.deepEqual(h.log.sent.filter((m) => m.action === 'start').map((m) => m.job_id), ['next']);
});

test('Waiting cookie-file jobs never store the file or silently resume without it', () => {
  const h = connected();
  h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/a' } });
  const id = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/b', cookies: 'PRIVATE_COOKIE_FILE' } }).job_id;
  assert.ok(!JSON.stringify([h.store, h.log.broadcasts]).includes('PRIVATE_COOKIE_FILE'));
  const next = G.loadBackground({ store: h.store });
  next.host({ event: 'hello_result', engine: {} });
  next.host({ event: 'list_jobs_result', history: [] });
  const job = ids(next, 'history').find((j) => j.job_id === id);
  assert.equal(job.status, 'interrupted');
  assert.equal(histButtons(G.loadPopup(), job).some((b) => b.textContent === 'Retry with cookie file…'), true);
  assert.deepEqual(startsFor(next, id), []);
});

// ---------------------------------------------------------------------------------------------------------------
// cookies and headers
// ---------------------------------------------------------------------------------------------------------------
function spyCookies(map = {}) {
  const calls = [];
  return { calls, cookies: new Proxy(map, { get(t, k) { if (typeof k === 'string') calls.push(k); return t[k] || []; } }) };
}

test('ST-10 cookies are read only for pass_cookies jobs without a manual file, and the secret never reaches storage or history', async () => {
  const secret = 'SeCrEtSeSsIoN';
  const url = 'https://www.site.example/v';
  const { calls, cookies } = spyCookies({ [url]: [{ name: 'sid', value: secret, domain: '.site.example', path: '/', secure: true }] });
  const h = connected({ cookies, store: { maxConcurrent: 3 } });
  h.msg({ type: 'ENQUEUE_JOB', job: { url } }); await h.tick();
  assert.deepEqual(calls, [], 'cookies were read for a job that did not ask for them');
  h.msg({ type: 'ENQUEUE_JOB', job: { url, pass_cookies: true, cookies: '# Netscape HTTP Cookie File\n' } }); await h.tick();
  assert.deepEqual(calls, [], 'cookies were read although the user supplied a cookie file');
  const { job_id } = h.msg({ type: 'ENQUEUE_JOB', job: { url, pass_cookies: true } }); await h.tick(10);
  assert.ok(calls.includes(url), 'the page URL must be queried for a pass_cookies job');
  const start = h.log.sent.find((m) => m.action === 'start' && m.job_id === job_id);
  assert.ok(start && start.cookies && start.cookies.includes(secret), 'cookies must be sent to the companion in the start message');
  h.host({ event: 'job_complete', job_id }); await h.tick();
  const persisted = JSON.stringify([h.store, h.peek('history'), h.peek('activeJobs')]);
  assert.ok(!persisted.includes(secret), 'cookie text leaked into storage or history');
});

test('ST-11 odd URLs (IPv6, port, localhost, IDN) never break dispatch and never widen to a made-up domain', async () => {
  for (const url of ['http://[::1]:8080/v', 'http://127.0.0.1:99/v', 'http://localhost:3000/v', 'https://xn--mnchen-3ya.de/v', 'https://alice.github.io/v', 'https://www.gouv.fr/v']) {
    const { calls, cookies } = spyCookies();
    const h = connected({ cookies });
    const { job_id } = h.msg({ type: 'ENQUEUE_JOB', job: { url, pass_cookies: true } }); await h.tick(10);
    assert.ok(startsFor(h, job_id).includes('start'), `start not sent for ${url}`);
    const widened = calls.filter((c) => /^\.?(github\.io|gouv\.fr|0\.1|1|localhost)$/.test(c));
    assert.deepEqual(widened, [], `cookies queried for a shared or bogus domain for ${url}: ${calls}`);
  }
});

test('ST-18 "Help sites recognise this download" off: no user agent, referer or origin is sent; on: they are', async () => {
  const h = connected();
  const off = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/v', referer: 'https://e.com/', origin: 'https://e.com', pass_headers: false } }).job_id;
  const on = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://e.com/v2', referer: 'https://e.com/', origin: 'https://e.com', pass_headers: true } }).job_id; await h.tick();
  h.host({ event: 'job_complete', job_id: off }); await h.tick();
  const a = h.log.sent.find((m) => m.action === 'start' && m.job_id === off), b = h.log.sent.find((m) => m.action === 'start' && m.job_id === on);
  assert.deepEqual([a.user_agent, a.referer, a.origin], [null, null, null]);
  assert.deepEqual([b.user_agent, b.referer, b.origin], ['UA', 'https://e.com/', 'https://e.com']);
});

// ---------------------------------------------------------------------------------------------------------------
// stream sniffer
// ---------------------------------------------------------------------------------------------------------------
const sniff = (h, tabId, url, headers = []) => h.web({ tabId, url, requestHeaders: headers });

test('ST-12 sniffer: <=20 per tab, unique URLs, ignores tab<0 and segments, clears on tab close/reload, parses referer and origin', () => {
  const h = G.loadBackground();
  for (let i = 0; i < 4000; i++) {
    const tab = R.int(-1, 3);
    const kind = R.pick(['m3u8', 'mpd', 'mp4', 'webm', 'ts', 'm4s', 'seg', 'png']);
    const u = kind === 'seg' ? `https://c.example/seg-${R.int(0, 30)}` : `https://c.example/${R.int(0, 30)}.${kind}`;
    sniff(h, tab, u, [{ name: 'Referer', value: 'https://p.example/' }, { name: 'ORIGIN', value: 'https://p.example' }]);
    if (R.bool(0.01)) h.chrome.tabs.onRemoved.listeners[0](R.int(0, 3));
    if (R.bool(0.01)) h.chrome.tabs.onUpdated.listeners[0](R.int(0, 3), { status: 'loading' });
  }
  const streams = h.peek('detectedStreams');
  assert.ok(!('-1' in streams), 'tabId < 0 must be ignored');
  for (const list of Object.values(streams)) {
    assert.ok(list.length <= 20);
    assert.equal(new Set(list.map((s) => s.url)).size, list.length, 'duplicate URL');
    for (const s of list) {
      assert.ok(!/\.(ts|m4s)$|\/seg-/.test(s.url) && !/\.png$/.test(s.url), `non-media recorded: ${s.url}`);
      assert.deepEqual([s.referer, s.origin], ['https://p.example/', 'https://p.example']);
    }
  }
  h.chrome.tabs.onRemoved.listeners[0](2); assert.ok(!('2' in h.peek('detectedStreams')));
  sniff(h, 3, 'https://c.example/x.mp4'); h.chrome.tabs.onUpdated.listeners[0](3, { status: 'loading' }); assert.ok(!('3' in h.peek('detectedStreams')));
});

test('An extensionless playlist retains its request headers and survives a full cache of fragments', () => {
  const h = G.loadBackground();
  const url = 'https://cdn.example/media/playlist?fixture=1';
  const details = { tabId: 3, frameId: 4, requestId: 'abc', type: 'xmlhttprequest', url };
  h.web({ ...details, requestHeaders: [{ name: 'Referer', value: 'https://example.test/player' }] });
  const response = h.chrome.webRequest.onHeadersReceived.listeners[0];
  response({ ...details, statusCode: 200, responseHeaders: [{ name: 'Content-Type', value: 'Application/Vnd.Apple.MpegURL; charset=utf-8' }] });
  for (let i = 0; i < 45; i++) sniff(h, 3, `https://cdn.example/hls/chunk-${i}`);
  const entries = h.peek('detectedStreams')[3];
  assert.equal(entries.length, 20);
  assert.ok(entries.some(s => s.url === url && s.type === 'HLS' && s.referer === 'https://example.test/player' && s.frameId === 4));
  response({ ...details, url: url + 'bad', statusCode: 403, responseHeaders: [{ name: 'Content-Type', value: 'application/dash+xml' }] });
  assert.ok(!h.peek('detectedStreams')[3].some(s => s.url.endsWith('bad')));
});

test('Automatic selects the playing frame and master playlist, without choosing between different videos', () => {
  const p = G.loadPopup();
  const stream = (path, frameId = 1) => ({ url: 'https://media.example/' + path, type: 'HLS', frameId });
  const choose = (streams, playingFrames = []) => p.call(`automaticSource(${JSON.stringify(streams)}, ${JSON.stringify(playingFrames)})`)?.url;
  const master = stream('lesson/manifest/video.m3u8?token=a%2Bb');
  const dash = { ...stream('lesson/manifest/video.mpd'), type: 'DASH' };
  const ad = stream('ad/master.m3u8', 2);
  assert.equal(choose([ad, dash, master, stream('lesson/360.m3u8')], [1]), master.url);
  assert.equal(choose([ad, master]), undefined);
  assert.equal(choose([ad, master], [2]), ad.url);
  assert.equal(choose([]), undefined);
  const direct = { url: 'https://cdn.example/video.mp4', type: 'VIDEO', playing: true, frameId: 1 };
  assert.equal(choose([direct, ad], [1]), direct.url);
});

test('ST-13 sniffer precision: judged by URL path, so lookalike hosts and query strings neither hide nor create streams', () => {
  const h = G.loadBackground();
  const want = { 'https://cdn.tsite.com/v.mp4': 'MP4', 'https://e.com/a/master.m3u8?token=1': 'HLS', 'https://e.com/manifest.mpd': 'DASH', 'https://e.com/clip.webm': 'WEBM', 'https://e.com/live/hls/index': 'STREAM' };
  const reject = ['https://e.com/seg-1.ts', 'https://e.com/a.m4s', 'https://tracker.example/p?u=a.mp4', 'https://e.com/image.png', 'https://seg-cdn.example/page', 'not a url'];
  for (const u of [...Object.keys(want), ...reject]) sniff(h, 7, u);
  const got = Object.fromEntries((h.peek('detectedStreams')['7'] || []).map((s) => [s.url, s.type]));
  assert.deepEqual(got, want);
});

test('ST-14 no markup injection: hostile job text only ever goes through textContent (innerHTML is only cleared)', () => {
  const p = G.loadPopup();
  const evil = '<img src=x onerror=alert(1)>';
  p.call(`renderQueue(${JSON.stringify([{ job_id: 'a', title: evil, format: evil, quality: evil, status: evil }])}, ${JSON.stringify([{ job_id: 'b', title: evil }])})`);
  p.call(`renderHistory(${JSON.stringify([{ job_id: 'c', title: evil, status: evil, error_code: 'X', error_message: evil, output_dir: evil, url: evil }])})`);
  assert.ok(p.innerHTMLWrites.every((w) => w === ''), `innerHTML written with: ${p.innerHTMLWrites.filter((w) => w !== '')}`);
});

test('ST-19 a failed tool install is shown as a problem (not "getting ready"), then clears itself; progress and ready behave as before', async () => {
  // background: status is kept, broadcast, and replaced by later progress
  const h = connected();
  h.host({ event: 'bootstrap_progress', component: 'ffmpeg', status: 'downloading', percent: 40, message: 'Downloading ffmpeg...' });
  assert.equal(h.msg({ type: 'GET_STATE' }).bootstrapStatus.status, 'downloading');
  h.host({ event: 'bootstrap_progress', component: 'ffmpeg', status: 'failed', message: 'ffmpeg cannot be installed automatically. Install it with: brew install ffmpeg' });
  const st = h.msg({ type: 'GET_STATE' }).bootstrapStatus;
  assert.deepEqual([st.component, st.status], ['ffmpeg', 'failed']);
  assert.ok(h.log.broadcasts.some((m) => m.type === 'BOOTSTRAP_UPDATE' && m.status && m.status.status === 'failed'), 'popup was not told');

  // popup: the banner says what failed, hides the spinner via the "failed" class, and ready hides it again
  const p = G.loadPopup();
  const banner = p.els.bootstrapBanner;
  p.call(`updateBootstrapStatus({component:'ffmpeg',status:'downloading',percent:40,message:'Downloading ffmpeg...'})`);
  assert.ok(!banner.classList.contains('hidden') && !banner.classList.contains('failed'));
  assert.equal(p.els.bootstrapComponent.textContent, 'Getting Breebly ready…');
  p.call(`updateBootstrapStatus({component:'ffmpeg',status:'failed',message:'Install it with: brew install ffmpeg'})`);
  assert.ok(!banner.classList.contains('hidden') && banner.classList.contains('failed'));
  assert.equal(p.els.bootstrapComponent.textContent, 'Could not set up ffmpeg');
  assert.equal(p.els.bootstrapMessage.textContent, 'Install it with: brew install ffmpeg');
  p.call(`updateBootstrapStatus({component:'ffmpeg',status:'ready'})`);
  assert.ok(banner.classList.contains('hidden'));
  p.call(`updateBootstrapStatus({component:'yt-dlp',status:'downloading',percent:5})`);
  assert.ok(!banner.classList.contains('failed'), 'the failed look must not stick to the next install');
});

test('ST-15 Retry never enables cookie sharing unless it was already on, or the button is "Retry with my sign-in" (exhaustive 3x3x3)', () => {
  const p = G.loadPopup();
  const jobs = [];
  for (const pc of [true, false, undefined]) for (const code of ['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', undefined]) for (const status of ['failed', 'completed', 'cancelled'])
    jobs.push({ job_id: 'x', url: 'https://e.com/v', title: 't', format: 'mp4', quality: 'best', output_dir: '/d', status, error_code: code, error_message: code ? 'm' : '', pass_cookies: pc });
  assert.equal(jobs.length, 27);
  for (const job of jobs) {
    p.sent.length = 0;
    const retry = histButtons(p, job).find((b) => /^Retry/.test(b.textContent));
    assert.ok(retry, 'retry button missing for ' + JSON.stringify(job));
    const label = retry.textContent;
    retry.listeners.click[0]();
    const msg = p.sent.find((m) => m.type === 'ENQUEUE_JOB');
    const explicit = label === 'Retry with my sign-in';
    assert.equal(explicit, job.error_code === 'AUTH_REQUIRED' && !job.pass_cookies, JSON.stringify(job));
    if (msg.job.pass_cookies) assert.ok(explicit || job.pass_cookies, `cookie sharing turned on silently: ${JSON.stringify(job)}`);
    if (job.pass_cookies) assert.equal(msg.job.pass_cookies, true);
    assert.ok(!('cookies' in msg.job), 'manual cookie text must never be re-sent from history');
    assert.equal(typeof msg.job.pass_cookies, 'boolean');
  }
});

test('ST-16 Retry after reconnect preserves settings and sends no headers when sharing was off', async () => {
  const h = connected();
  const url = 'https://cdn.e.com/m.m3u8';
  const settings = { referer: 'https://e.com/', origin: 'https://e.com', pass_headers: false, playlist: true,
    playlist_items: '2-4', playlist_subfolder: false, custom_flags: '--no-warnings' };
  const { job_id } = h.msg({ type: 'ENQUEUE_JOB', job: { url, ...settings } });
  h.host({ event: 'job_error', job_id, message: 'boom' });
  h.msg({ type: 'RECONNECT_HOST' });
  h.host({ event: 'list_jobs_result', history: [{ job_id, url, state: 'failed' }] });
  const p = G.loadPopup();
  histButtons(p, h.peek('history')[0]).find((b) => /^Retry/.test(b.textContent)).listeners.click[0]();
  const retry = p.sent.find((m) => m.type === 'ENQUEUE_JOB');
  for (const [key, expected] of Object.entries(settings)) assert.equal(retry.job[key], expected, key);
  const restarted = h.msg(retry);
  await h.tick();
  const start = h.log.sent.find((m) => m.action === 'start' && m.job_id === restarted.job_id);
  assert.deepEqual([start.user_agent, start.referer, start.origin], [null, null, null]);
});

test('ST-17 every id popup.js requests at load exists in popup.html (whole popup.js run against a fake DOM)', () => {
  const p = G.loadPopup();
  const html = G.readExt('popup/popup.html');
  const missing = [...p.requested].filter((id) => !new RegExp(`id="${id}"`).test(html));
  assert.deepEqual(missing, []);
});

test('Confirmed protection links to the browsing page; uncertain records remain retryable', () => {
  const p = G.loadPopup();
  const job = { status: 'failed', page_url: 'https://service.example/watch?episode=1', url: 'https://cdn.example/playlist.m3u8?private=1' };
  const render = (props) => {
    p.call(`renderHistory([${JSON.stringify({ ...job, ...props })}])`);
    return p.walk(p.els.historyJobList);
  };
  const nodes = render({ error_code: 'DRM_CONFIRMED' });
  const link = nodes.find(n => n.textContent === 'Open on streaming service');
  assert.equal(link.href, job.page_url);
  assert.equal(link.rel, 'noopener noreferrer');
  assert.equal(link.target, '_blank');
  assert.ok(!nodes.some(n => /Retry/.test(n.textContent)));
  for (const page_url of [undefined, 'javascript:alert(1)', 'https://user:pass@example.com/', job.url]) {
    assert.ok(!render({ error_code: 'DRM_CONFIRMED', page_url }).some(n => n.href));
  }
  assert.ok(render({ error_code: 'DRM_OR_PROTECTED_MEDIA' }).some(n => n.textContent === 'Retry'));
  assert.ok(render({ error_code: 'YTDLP_ERROR', error_message: 'Widevine metadata unavailable' }).some(n => n.textContent === 'Retry'));
  assert.equal(p.sent.length, 0);
});

test('Progress deltas match a fresh snapshot, preserve card identity, and read sources only after discovery', () => {
  const r = G.rng(SEED);
  const h = connected({ store: { maxConcurrent: 3 } });
  const jobs = Array.from({ length: 5 }, (_, i) => h.msg({ type: 'ENQUEUE_JOB', job: { title: `Fixture ${i}`, url: `https://media.example/${i}` } }).job_id);
  h.host({ event: 'job_complete', job_id: jobs[0] });
  const p = G.loadPopup();
  const requests = [];
  p.ctx.chrome.runtime.sendMessage = (msg, cb) => { requests.push(msg); cb?.(h.msg(msg)); };
  p.call('currentTabId = 7; loadState()');
  requests.length = 0;
  const deliver = p.call('handleBackgroundMessage');
  h.chrome.runtime.sendMessage = (msg) => { deliver(structuredClone(msg)); return Promise.resolve(); };
  const cards = p.els.queueJobList.children.slice();
  const historyCard = p.els.historyJobList.children[0];
  const badgeWrites = h.log.badge.length;
  const stored = JSON.stringify(h.store);
  for (let i = 0; i < 100; i++) {
    const id = r.pick(jobs); // includes a completed job and one waiting job
    const data = { event: r.pick(['progress', 'job_update']), job_id: id, percent: r.pick([0, undefined, r.next() * 100]),
      status: r.pick(['merging', 'downloading', undefined]), speed: r.pick(['2 MiB/s', '', undefined]), eta: r.pick(['00:10', undefined]) };
    if (i === 25) sniff(h, 7, 'https://cdn.example/first.mp4');
    if (i === 35) sniff(h, 7, 'https://cdn.example/first.mp4'); // cache hit; no extra read
    h.host(data);
    assert.equal(p.els.historyJobList.children[0], historyCard);
    const state = h.msg({ type: 'GET_STATE', tabId: 7 });
    for (const [index, job] of [...state.activeJobs, ...state.queuedJobs].entries()) {
      const card = p.els.queueJobList.children[index];
      assert.equal(card, cards[index]);
      const [, progress, info] = card.children;
      assert.equal(progress.attrs['aria-valuenow'], String(Math.round(job.percent || 0)));
      assert.equal(progress.children[0].style.width, `${job.percent || 0}%`);
      assert.equal(info.children[0].textContent, job.status || 'Queued');
      const speed = job.speed ? `${job.percent ? job.percent.toFixed(1) + '%' : ''} • ${job.speed} ${job.eta ? '• ETA ' + job.eta : ''}` : '';
      assert.equal(info.children[1].textContent, index < state.activeJobs.length ? speed : 'Up next');
    }
  }
  assert.deepEqual(requests.map(m => [m.type, m.tabId]), [['GET_STREAMS', 7]]);
  assert.equal(p.els.sourceSelect.children[0].value, 'https://cdn.example/first.mp4');
  assert.equal(h.log.badge.length, badgeWrites);
  assert.equal(JSON.stringify(h.store), stored);
  h.host({ event: 'job_complete', job_id: jobs[1] });
  h.host({ event: 'progress', job_id: jobs[1], percent: 42 });
  assert.equal(p.call(`activeProgress.has(${JSON.stringify(jobs[1])})`), false);
  assert.equal(p.els.queueJobList.children.length, 3);
});

test('Delayed bootstrap cleanup clears only the terminal status that scheduled it', () => {
  const h = connected();
  const timers = [];
  h.ctx.setTimeout = (fn, ms) => timers.push({ fn, ms });
  for (const status of ['ready', 'failed']) {
    h.host({ event: 'bootstrap', component: 'tool-a', status });
    h.host({ event: 'bootstrap_progress', component: 'tool-b', status: 'downloading' });
    timers.shift().fn();
    assert.equal(h.msg({ type: 'GET_STATE' }).bootstrapStatus.component, 'tool-b');
    h.host({ event: 'bootstrap', component: 'tool-b', status });
    const timer = timers.shift();
    assert.equal(timer.ms, status === 'ready' ? 3000 : 15000);
    timer.fn();
    assert.equal(h.msg({ type: 'GET_STATE' }).bootstrapStatus, null);
  }
});

test('Concurrent reconnect waits release both their resolver and timeout on every outcome', async () => {
  const h = G.loadBackground();
  const timers = new Set();
  h.ctx.setTimeout = (fn) => { timers.add(fn); return fn; };
  h.ctx.clearTimeout = (fn) => timers.delete(fn);
  const wait = () => h.ctx.waitForHost(3000);
  for (let count = 1; count <= 8; count++) {
    const waits = Array.from({ length: count }, wait);
    const expired = Math.floor(count / 2);
    for (const expire of [...timers].slice(0, expired)) expire();
    assert.equal(h.peek('hostWaiters.size'), count - expired);
    h.host({ event: 'hello_result' });
    assert.deepEqual(await Promise.all(waits), waits.map((_, i) => i >= expired));
    assert.equal(timers.size, 0);
    assert.equal(h.peek('hostWaiters.size'), 0);
    h.disconnectLast();
    h.msg({ type: 'GET_STATE' });
  }
});

test('Opening mid-transfer: late read replies cannot erase newer progress or resurrect a finished card', () => {
  for (const terminal of [false, true]) {
    const p = G.loadPopup();
    const replies = [];
    p.ctx.chrome.runtime.sendMessage = (m, cb) => { if (m.type === 'GET_STATE') replies.push(cb); };
    const snapshot = { activeJobs: [{job_id:'a', percent:7}], queuedJobs:[], history:[], streamRevision:0, hostConnected:true };
    const receive = p.call('handleBackgroundMessage');
    p.call('loadState()');
    for (const percent of [42, 63]) receive({ type:'JOB_PROGRESS', job_id:'a', data:{percent}, streamRevision:0 });
    if (terminal) receive({ ...snapshot, type:'STATE_SNAPSHOT', activeJobs:[], history:[{job_id:'a',status:'completed'}] });
    replies[0](snapshot);
    if (terminal) {
      assert.equal(p.els.queueJobList.children[0], p.els.emptyQueueMsg);
      assert.ok(p.walk(p.els.historyJobList).some(n=>n.textContent==='Completed'));
    } else {
      assert.equal(p.els.queueJobList.children[0].children[1].attrs['aria-valuenow'], '63');
    }
  }
});

test('Host persistence failure remains visible across an empty snapshot without replaying the job', () => {
  const h = connected();
  const id = h.msg({ type: 'ENQUEUE_JOB', job: { url: 'https://media.example/fixture' } }).job_id;
  h.host({ event: 'job_error', job_id: id, code: 'INTERNAL_ERROR', message: 'Could not save this job' });
  const restored = G.loadBackground({ store: h.store });
  restored.host({ event: 'hello_result', engine: {} });
  restored.host({ event: 'list_jobs_result', history: [] });
  assert.deepEqual(ids(restored, 'history').map(j => [j.job_id, j.error_code]), [[id, 'INTERNAL_ERROR']]);
  assert.deepEqual(startsFor(restored, id), []);
  restored.host({ event: 'list_jobs_result', history: [{ job_id: id, state: 'failed', error_code: 'INVALID_REQUEST' }] });
  assert.deepEqual(ids(restored, 'history').map(j => [j.job_id, j.error_code]), [[id, 'INVALID_REQUEST']]);
});
