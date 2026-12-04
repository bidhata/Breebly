// From the repository root: node scripts/prop/bench_progress.js
// An optional checkout path selects that checkout's shipped scripts and VM harness.
const path = require('node:path');
const { performance } = require('node:perf_hooks');
const { loadBackground, loadPopup } = require(path.resolve(process.argv[2] || '.', 'scripts/prop/gen.js'));

function run(waiting, finished) {
  const job = (job_id) => ({ job_id, title: `Fixture ${job_id}`, url: `https://media.example/${job_id}`, format: 'mp4' });
  const h = loadBackground();
  h.host({ event: 'hello_result', engine: {} });
  h.host({ event: 'list_jobs_result', history: Array.from({ length: finished }, (_, i) => ({ ...job(`h${i}`), state: 'completed' })) });
  const { job_id } = h.msg({ type: 'ENQUEUE_JOB', job: job('active') });
  for (let i = 0; i < waiting; i++) h.msg({ type: 'ENQUEUE_JOB', job: job(`q${i}`) });
  const p = loadPopup();
  const receive = p.call('handleBackgroundMessage');
  let messages = 0, bytes = 0, nodes = 0;
  function deliver(msg) {
    const json = JSON.stringify(msg);
    messages++;
    bytes += Buffer.byteLength(json);
    return JSON.parse(json);
  }
  p.ctx.chrome.runtime.sendMessage = (req, callback) => {
    const reply = deliver(h.msg(deliver(req)));
    if (callback) callback(reply);
    return Promise.resolve(reply);
  };
  h.chrome.runtime.sendMessage = (msg) => { receive(deliver(msg)); return Promise.resolve(); };
  p.call('loadState()');
  const create = p.ctx.document.createElement;
  p.ctx.document.createElement = (...args) => { nodes++; return create(...args); };
  const tick = (i) => h.host({ event: 'job_update', job_id, status: 'downloading', percent: i % 100, speed: '2 MiB/s', eta: '00:12' });
  for (let i = 0; i < 10; i++) tick(i);
  messages = bytes = nodes = 0;
  h.log.badge.length = 0;
  const start = performance.now();
  for (let i = 0; i < 100; i++) tick(i);
  return { ms: performance.now() - start, messages, bytes, nodes, badgeTextWrites: h.log.badge.length };
}

for (const [waiting, history] of [[0, 0], [20, 50]]) {
  const samples = Array.from({ length: 7 }, () => run(waiting, history)).sort((a, b) => a.ms - b.ms);
  const { ms, ...counts } = samples[3];
  console.log(JSON.stringify({ waiting, history, ticks: 100, medianMs: +ms.toFixed(2), ...counts }));
}
