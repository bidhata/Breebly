// Run the shipped worker in the existing VM harness. A storage callback is the
// commit boundary; a restart sees only accepted writes, never worker memory.
const test = require('node:test');
const assert = require('node:assert/strict');
const { loadBackground } = require('./gen');

function delayed(store = {}) {
  const worker = loadBackground({ store });
  let inflight;
  worker.chrome.storage.local.set = (data, done) => {
    assert.ok(!inflight, 'only one queue writer at a time');
    inflight = { data: structuredClone(data), done };
  };
  function settle(success = true) {
    assert.ok(inflight, 'expected an outstanding write');
    const { data, done } = inflight;
    inflight = undefined;
    if (success) Object.assign(store, data);
    worker.chrome.runtime.lastError = success ? null : { message: 'synthetic storage failure' };
    try { done(); } finally { worker.chrome.runtime.lastError = null; }
  }
  function request(message) {
    const answers = [];
    worker.chrome.runtime.onMessage.listeners[0](message, {}, answer => answers.push(structuredClone(answer)));
    return answers;
  }
  return { worker, request, settle, store };
}

const enqueue = (title, cookies) => ({ type: 'ENQUEUE_JOB', job: { title, url: `https://example.test/${title}`, cookies } });
const snapshot = { event: 'list_jobs_result', history: [], queued_jobs: [], active_jobs: [] };
function connect(worker) {
  worker.host({ event: 'hello_result', engine: {} });
  worker.host(snapshot);
}
const starts = worker => worker.log.sent.filter(msg => msg.action === 'start');

function assertRecovered(store, expected) {
  const next = loadBackground({ store: structuredClone(store) });
  connect(next);
  for (const title of expected) {
    const job = starts(next).at(-1);
    assert.equal(job?.title, title);
    next.host({ event: 'job_complete', job_id: job.job_id });
  }
  assert.deepEqual(starts(next).map(job => job.title), expected);
}

test('every committed prefix replays only successful FIFO edits, including queued host snapshot saves', () => {
  // Five concurrent requests; exhaust the 32 success/failure combinations.
  // A, B and D are enqueues; cancel and clear must affect only preceding requests.
  for (let mask = 0; mask < 32; mask++) {
    const old = { job_id: 'old', title: 'old', url: 'https://example.test/old' };
    const h = delayed({ downloadQueue: { waiting: [old], dispatched: [] } });
    const requests = [enqueue('A'), { type: 'CANCEL_JOB', job_id: 'old' }, enqueue('B'),
      { type: 'CLEAR_QUEUE' }, enqueue('D')];
    const replies = requests.map(h.request);
    h.worker.host(snapshot); // snapshot save issued before the success/failure of any request is known
    let expected = ['old'];
    assertRecovered(h.store, expected);
    for (const [i, req] of requests.entries()) {
      assert.equal(replies[i].length, 0, `early acknowledgement (${mask}, ${i})`);
      const ok = Boolean(mask & (1 << i));
      h.settle(ok);
      assert.equal(replies[i].length, 1);
      assert.equal(replies[i][0].ok, ok);
      if (!ok) assert.match(replies[i][0].error, /storage failure/);
      else if (req.type === 'ENQUEUE_JOB') expected.push(req.job.title);
      else if (req.type === 'CLEAR_QUEUE') expected = [];
      else expected = expected.filter(title => title !== 'old');
      assert.deepEqual(h.worker.peek('queuedJobs.map(j => j.title)'), expected);
      assertRecovered(h.store, expected);
    }
    h.settle(); // a stale captured snapshot would undo a committed edit
    assertRecovered(h.store, expected);
  }
});

test('cancel/clear failures retain manual cookies; no dispatch or file disclosure before commit', () => {
  for (const type of ['CANCEL_JOB', 'CLEAR_QUEUE']) {
    const h = delayed();
    const enqueued = h.request(enqueue('private', 'SYNTHETIC_FILE'));
    h.settle();
    const { job_id } = enqueued[0];
    const removed = h.request({ type, job_id });
    connect(h.worker); // now eligible except for the pending edit
    assert.deepEqual(starts(h.worker), []);
    assert.deepEqual(removed, []);
    h.settle(false);
    assert.equal(removed[0].ok, false);
    h.settle(); // reconciliation snapshot
    assert.equal(starts(h.worker).length, 0);
    h.settle(); // dispatch record
    assert.equal(starts(h.worker).length, 1);
    assert.equal(starts(h.worker)[0].cookies, 'SYNTHETIC_FILE');
    assert.ok(!JSON.stringify(h.store).includes('SYNTHETIC_FILE'));
    assert.equal(h.worker.peek('manualCookies.size'), 0);
  }
});

test('reconciliation during a waiting edit cannot restore an owned or finished job to RAM', () => {
  const waiting = ['owned', 'done'].map(job_id => ({ job_id, title: job_id, url: 'https://example.test' }));
  const h = delayed({ downloadQueue: { waiting, dispatched: [] } });
  h.request(enqueue('new'));
  h.worker.host({ event: 'hello_result', engine: {} });
  h.worker.host({ event: 'list_jobs_result', active_jobs: ['owned'],
    history: [{ job_id: 'owned', state: 'downloading' }, { job_id: 'done', state: 'completed' }] });
  h.settle();
  h.settle();
  assert.deepEqual(h.worker.peek('queuedJobs.map(j => j.title)'), ['new']);
  assert.deepEqual(h.store.downloadQueue.dispatched.map(j => j.job_id), ['owned']);
  assert.deepEqual(h.store.history.map(j => j.job_id), ['done']);
  h.worker.host({ event: 'job_complete', job_id: 'owned' });
  h.settle();
  h.settle();
  assert.deepEqual(starts(h.worker).map(j => j.title), ['new']);
});

test('successful overlapping clears forget only committed waiting files; rejected enqueue leaves no file', () => {
  const h = delayed();
  const rejected = h.request(enqueue('reject', 'SYNTHETIC_REJECTED'));
  h.request(enqueue('first', 'SYNTHETIC_FIRST'));
  const clear = h.request({ type: 'CLEAR_QUEUE' });
  h.request(enqueue('later', 'SYNTHETIC_LATER'));
  h.settle(false);
  assert.equal(rejected[0].ok, false);
  assert.deepEqual(h.worker.peek('Array.from(manualCookies.values())'), []);
  h.settle();
  assert.deepEqual(h.worker.peek('Array.from(manualCookies.values())'), ['SYNTHETIC_FIRST']);
  assert.deepEqual(clear, []);
  h.settle();
  assert.deepEqual(clear, [{ ok: true }]);
  assert.deepEqual(h.worker.peek('Array.from(manualCookies.values())'), []);
  h.settle();
  assert.deepEqual(h.worker.peek('Array.from(manualCookies.values())'), ['SYNTHETIC_LATER']);
  assert.ok(!JSON.stringify(h.store).includes('SYNTHETIC_'));
  const next = loadBackground({ store: structuredClone(h.store) });
  connect(next);
  assert.equal(starts(next).length, 0);
  assert.deepEqual(next.peek('history.map(j => [j.title, j.status, j.needs_cookie_file])'),
    [['later', 'interrupted', true]]);
});

test('model witness: A fails, B succeeds, fresh worker starts B exactly once', () => {
  const h = delayed();
  const a = h.request(enqueue('A'));
  const b = h.request(enqueue('B'));
  h.settle(false);
  assert.equal(a[0].ok, false);
  assert.deepEqual(b, []);
  h.settle();
  assert.equal(b[0].ok, true);
  assertRecovered(h.store, ['B']);
});
