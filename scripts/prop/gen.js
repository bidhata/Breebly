// Tiny seeded generator + harnesses that run the REAL extension sources in a node:vm context with
// stubbed browser globals. Zero dependencies. Seed: PROP_SEED=<int> (default random, always logged).
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const ROOT = path.resolve(__dirname, '..', '..');

// ---- seeded PRNG (mulberry32) ----
function seedFromEnv() {
  const s = process.env.PROP_SEED ? Number(process.env.PROP_SEED) >>> 0 : (Math.random() * 2 ** 32) >>> 0;
  return s;
}
function rng(seed) {
  let a = seed >>> 0;
  const next = () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  const r = {
    next,
    int: (lo, hi) => lo + Math.floor(next() * (hi - lo + 1)), // inclusive
    pick: (arr) => arr[Math.floor(next() * arr.length)],
    bool: (p = 0.5) => next() < p,
    str(maxLen, alphabet = 'abcdefghijklmnopqrstuvwxyz0123456789-_.') {
      const n = r.int(0, maxLen);
      let s = '';
      for (let i = 0; i < n; i++) s += alphabet[Math.floor(next() * alphabet.length)];
      return s;
    },
  };
  return r;
}

// Hostnames incl. weird ones (ccTLD second levels, long chains, punycode, digits, uppercase, trailing dot).
const LABELS = ['a', 'bb', 'ccc', 'dddd', 'www', 'co', 'com', 'org', 'uk', 'au', 'de', 'fr', 'gouv', 'io', 'github',
  'xn--mnchen-3ya', 'EXAMPLE', '1', '12', '255'];
function hostname(r) {
  const n = r.int(1, 5);
  const parts = [];
  for (let i = 0; i < n; i++) parts.push(r.pick(LABELS));
  return parts.join('.') + (r.bool(0.1) ? '.' : '');
}
const NASTY = ['', 'a', 'a b', 'a\tb', 'a\nb', 'a\r\nb', '\t', ';', 'é', '😀', '<img src=x onerror=1>', '"\'`', 'a'.repeat(300)];
function cookie(r, { clean = false } = {}) {
  const f = (alpha) => (clean ? r.str(8, alpha || 'abcxyz019_-') : (r.bool(0.3) ? r.pick(NASTY) : r.str(8)));
  return {
    name: f(), value: f(), domain: (r.bool(0.5) ? '.' : '') + (r.bool(0.9) ? 'h' + r.str(5, 'abcxyz') + '.' + r.pick(['com', 'co.uk', 'io']) : f()),
    path: r.bool(0.2) ? '' : '/' + f(), secure: r.pick([true, false, undefined]), hostOnly: r.pick([true, false, undefined]),
    expirationDate: r.pick([undefined, 0, 1.4, 1.5, 1e10, r.int(1, 2e9) + r.next()]),
  };
}

// ---- generic stub of chrome.* for the background worker ----
function loadBackground({ store = {}, deferStorage = false, cookies = {}, cookieGate = null } = {}) {
  const sandboxLog = { sent: [], broadcasts: [], connects: 0, ports: [], badge: [] };
  const pendingStorage = [];
  const mkEvt = () => { const l = []; return { addListener: (f) => l.push(f), listeners: l }; };
  const storage = {
    get(keys, cb) {
      const o = {}; for (const k of keys) if (k in store) o[k] = JSON.parse(JSON.stringify(store[k])); // snapshot at call time, like the real API
      const run = () => cb(o);
      if (deferStorage) pendingStorage.push(run); else run();
    },
    set(o, cb) { Object.assign(store, JSON.parse(JSON.stringify(o))); if (cb) cb(); }, // the real API calls back
  };
  const chrome = {
    storage: { local: storage },
    runtime: {
      lastError: null,
      getManifest: () => JSON.parse(readExt('manifest_chrome.json')),
      onMessage: mkEvt(),
      sendMessage(m) { sandboxLog.broadcasts.push(m); return Promise.resolve(); },
      connectNative() {
        sandboxLog.connects++;
        const port = { onMessage: mkEvt(), onDisconnect: mkEvt(), disconnected: false,
          postMessage(m) { sandboxLog.sent.push(m); }, disconnect() { port.disconnected = true; } };
        sandboxLog.ports.push(port);
        return port;
      },
    },
    action: { setBadgeText: (o) => sandboxLog.badge.push(o.text), setBadgeBackgroundColor() {} },
    webRequest: { onBeforeSendHeaders: mkEvt(), onHeadersReceived: mkEvt(), onErrorOccurred: mkEvt() },
    tabs: { onRemoved: mkEvt(), onUpdated: mkEvt() },
    cookies: {
      async getAll(q) {
        if (cookieGate) await cookieGate();
        return cookies[q.url || q.domain] || [];
      },
    },
  };
  const ctx = vm.createContext({ chrome, navigator: { userAgent: 'UA' }, console: { warn() {}, error() {}, log() {} },
    URL, setTimeout, clearTimeout, Date, Math, JSON, Promise });
  vm.runInContext(fs.readFileSync(path.join(ROOT, 'extension/background.js'), 'utf8'), ctx, { filename: 'background.js' });
  const h = {
    ctx, chrome, log: sandboxLog, store,
    peek: (expr) => JSON.parse(JSON.stringify(vm.runInContext(expr, ctx))), // let-bound globals via expression
    flushStorage() { while (pendingStorage.length) pendingStorage.shift()(); },
    async tick(n = 3) { for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r)); },
    msg(m) { let resp; chrome.runtime.onMessage.listeners[0](m, {}, (x) => { resp = x; }); return resp; },
    host(ev) { sandboxLog.ports[sandboxLog.ports.length - 1].onMessage.listeners[0](ev); },
    disconnectLast() { sandboxLog.ports[sandboxLog.ports.length - 1].onDisconnect.listeners[0](); },
    web(details) { chrome.webRequest.onBeforeSendHeaders.listeners[0](details); },
  };
  return h;
}

// ---- minimal fake DOM for popup.js ----
function loadPopup() {
  const requested = new Set();
  const innerHTMLWrites = [];
  const sent = [];
  const mkEl = (id) => {
    const el = {
      id, children: [], listeners: {}, style: {}, dataset: {}, _cls: new Set(), _text: '', value: '', checked: false, attrs: {},
      set className(v) { this._cls = new Set(String(v).split(/\s+/).filter(Boolean)); }, get className() { return [...this._cls].join(' '); },
      classList: null,
      set textContent(v) { this._text = String(v); this.children = []; }, get textContent() { return this._text; },
      set innerHTML(v) { innerHTMLWrites.push(String(v)); this.children = []; }, get innerHTML() { return ''; },
      appendChild(c) { this.children.push(c); return c; },
      setAttribute(k, v) { this.attrs[k] = v; }, getAttribute(k) { return this.attrs[k] ?? null; },
      addEventListener(t, f) { (this.listeners[t] ||= []).push(f); },
      querySelector() { return null; }, querySelectorAll() { return []; }, focus() {},
    };
    el.classList = { add: (c) => el._cls.add(c), remove: (c) => el._cls.delete(c), contains: (c) => el._cls.has(c),
      toggle: (c, on) => { const want = on === undefined ? !el._cls.has(c) : !!on; want ? el._cls.add(c) : el._cls.delete(c); return want; } };
    return el;
  };
  const els = {};
  const document = {
    getElementById(id) { requested.add(id); return (els[id] ||= mkEl(id)); },
    querySelectorAll() { return []; }, createElement: () => mkEl(null),
    addEventListener() {}, body: mkEl('body'),
  };
  const chrome = { runtime: { sendMessage(m, cb) { sent.push(m); if (cb) cb(undefined); }, onMessage: { addListener() {} } },
    storage: { local: { get() {}, set() {} } }, tabs: {} };
  const ctx = vm.createContext({ chrome, document, console, URL, setTimeout, FileReader: function () {}, Math, JSON });
  vm.runInContext(fs.readFileSync(path.join(ROOT, 'extension/popup/popup.js'), 'utf8'), ctx, { filename: 'popup.js' });
  const walk = (el, out = []) => { out.push(el); el.children.forEach((c) => walk(c, out)); return out; };
  return { ctx, requested, innerHTMLWrites, sent, els, walk, call: (src) => vm.runInContext(src, ctx) };
}

function readExt(rel) { return fs.readFileSync(path.join(ROOT, 'extension', rel), 'utf8'); }

module.exports = { seedFromEnv, rng, hostname, cookie, NASTY, loadBackground, loadPopup, readExt, ROOT };
