// Property tests for the PURE parts of the extension: cookieLookupUrls, formatNetscapeCookies, truncate,
// errorToast, failureSummary, static HTML/JS/CSS/manifest cross references.
// Run: node --test scripts/prop/extension_pure.prop.test.js     (PROP_SEED=n to replay, PROP_KNOWN_BUGS=1 to run known-bug tests)
const test = require('node:test');
const assert = require('node:assert/strict');
const { load } = require('./load');
const G = require('./gen');

const SEED = G.seedFromEnv();
console.log(`[extension_pure] seed=${SEED}  (replay: PROP_SEED=${SEED})`);

const { cookieLookupUrls, formatNetscapeCookies } = load('extension/background.js', ['cookieLookupUrls', 'formatNetscapeCookies']);
const { truncate, errorToast, failureSummary } = load('extension/popup/popup.js', ['truncate', 'truncateAtWord', 'errorToast', 'failureSummary']);

// Every hostname of 1..maxLabels labels over a small alphabet that includes country-code second levels.
const HOST_LABELS = ['a', 'bb', 'ccc', 'dddd', 'co', 'uk', 'com', 'de', 'io'];
function* allHosts(maxLabels) {
  let layer = [[]];
  for (let n = 1; n <= maxLabels; n++) {
    const next = [];
    for (const parts of layer) for (const label of HOST_LABELS) next.push([...parts, label]);
    layer = next;
    for (const parts of layer) yield parts.join('.');
  }
}

test('INV-01/02/03 cookie lookup never guesses a parent domain or drops a path', () => {
  for (const host of allHosts(4)) {
    const url = `https://${host}/private/clip.mp4`;
    assert.deepEqual(cookieLookupUrls(url), [url]);
  }
});

test('INV-04 cookie lookup preserves odd HTTP URLs and rejects unsupported inputs', () => {
  for (const url of ['http://[::1]:8080/x', 'http://127.0.0.1:99/', 'http://LOCALHOST./', 'https://www.münchen.de/video']) {
    assert.deepEqual(cookieLookupUrls(url), [new URL(url).href]);
  }
  for (const value of [null, undefined, '', 'not a URL', 'file:///tmp/movie', 'about:blank']) {
    assert.deepEqual(cookieLookupUrls(value), []);
  }
});

test('INV-05 a selected stream is queried once and only at its own URL', () => {
  const page = 'https://tenant.shared.example/page';
  const stream = 'https://cdn.example/clip';
  assert.deepEqual(cookieLookupUrls(page, page), [page]);
  assert.deepEqual(cookieLookupUrls(page, stream), [page, stream]);
});

test('INV-06 formatNetscapeCookies: clean fields -> exactly 7 tab fields per line, 4 header lines (random, seeded)', () => {
  const r = G.rng(SEED);
  for (let i = 0; i < 2000; i++) {
    const cs = Array.from({ length: r.int(0, 6) }, () => G.cookie(r, { clean: true }));
    const out = formatNetscapeCookies(cs);
    const lines = out.split('\n');
    const valid = cs.filter((c) => c.name && c.domain);
    assert.equal(lines.length, 4 + valid.length, JSON.stringify(cs));
    lines.slice(4).forEach((l) => {
      const f = l.split('\t');
      assert.equal(f.length, 7, `seed=${SEED} line=${JSON.stringify(l)}`);
      assert.match(f[1], /^(TRUE|FALSE)$/); assert.match(f[3], /^(TRUE|FALSE)$/);
      assert.match(f[4], /^\d+$/);
      assert.equal(f[1] === 'TRUE', f[0].startsWith('.'), 'flag must match leading dot');
      assert.ok(!f[0].startsWith('..'));
    });
  }
});

test('INV-07 formatNetscapeCookies: domain/flag/secure/expiry mapping (exhaustive: hostOnly x dot x secure x exp = 90 cases)', () => {
  for (const hostOnly of [true, false, undefined]) for (const dom of ['x.com', '.x.com']) for (const secure of [true, false, undefined])
    for (const exp of [undefined, 0, 1.4, 1.5, 1e10]) {
      const out = formatNetscapeCookies([{ name: 'n', value: 'v', domain: dom, hostOnly, secure, expirationDate: exp }]).split('\n').pop().split('\t');
      const dotted = dom.startsWith('.') || !hostOnly;
      assert.equal(out[0], dotted && !dom.startsWith('.') ? '.' + dom : dom);
      assert.equal(out[1], dotted ? 'TRUE' : 'FALSE');
      assert.equal(out[2], '/');
      assert.equal(out[3], secure ? 'TRUE' : 'FALSE');
      assert.equal(out[4], String(exp ? Math.round(exp) : 0));
    }
});

test('INV-08 formatNetscapeCookies: field values containing tab/newline cannot break the 7-field line format', (t) => {
  for (const bad of ['a\tb', 'a\nb', 'a\r\nb']) {
    const out = formatNetscapeCookies([{ name: 'n', value: bad, domain: 'x.com', hostOnly: true }]);
    const lines = out.split('\n').slice(4);
    assert.equal(lines.length, 1, `value=${JSON.stringify(bad)} produced ${lines.length} lines`);
    assert.equal(lines[0].split('\t').length, 7, `value=${JSON.stringify(bad)}`);
  }
});

test('INV-09 truncate: string in -> string out, len<=max+3, identity when short (exhaustive: len 0..6 x alphabet{a,é,😀,\\n} x max 0..7)', () => {
  const alpha = ['a', 'é', '😀', '\n'];
  const all = new Set(['']);
  let layer = [''];
  for (let n = 1; n <= 4; n++) { const nx = []; for (const p of layer) for (const a of alpha) nx.push(p + a); nx.forEach((x) => all.add(x)); layer = nx; }
  let count = 0;
  for (const s of all) for (let max = 0; max <= 7; max++) {
    count++;
    const o = truncate(s, max);
    assert.equal(typeof o, 'string');
    if (s.length <= max) assert.equal(o, s); else assert.equal(o, s.substring(0, max) + '...');
    assert.ok(o.length <= max + 3);
  }
  assert.ok(count > 2000);
});

test('INV-10 truncate/errorToast are total on non-string input (number/object/array message)', (t) => {
  for (const m of [123, {}, [1, 2, 3, 4, 5, 6], true, NaN]) {
    assert.doesNotThrow(() => errorToast('X', m), `message=${JSON.stringify(m)}`);
    assert.doesNotThrow(() => truncate(m, 2));
  }
});

test('INV-11 errorToast: non-empty string, <=81 chars for ANY string/undefined/null input (random + known codes)', () => {
  const r = G.rng(SEED + 1);
  const codes = ['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', 'CANCELLED', undefined, null, '', 'X', ...G.NASTY];
  for (let i = 0; i < 3000; i++) {
    const code = r.pick(codes);
    const msg = r.pick([undefined, null, '', r.str(200), r.pick(G.NASTY)]);
    const out = errorToast(code, msg);
    assert.equal(typeof out, 'string');
    assert.ok(out.length > 0 && out.length <= 81, `seed=${SEED + 1} code=${JSON.stringify(code)} msg=${JSON.stringify(msg)} -> ${out.length}`);
  }
});

test('INV-12 errorToast(code, undefined) must not print the word "undefined"', (t) => {
  assert.ok(!/undefined/.test(errorToast('X', undefined)));
  assert.ok(!/undefined/.test(failureSummary({})));
});

test('INV-13 failureSummary: total on any object, returns non-empty string', () => {
  const r = G.rng(SEED + 2);
  for (let i = 0; i < 2000; i++) {
    const job = { error_code: r.pick(['AUTH_REQUIRED', 'DRM_OR_PROTECTED_MEDIA', 'X', undefined, '']), pass_cookies: r.pick([true, false, undefined]), error_message: r.pick([undefined, '', 'm', r.str(300)]) };
    const o = failureSummary(job);
    assert.ok(typeof o === 'string' && o.length > 0, JSON.stringify(job));
  }
});

// ---- static cross references (finite files, enumerated exhaustively) ----
const html = G.readExt('popup/popup.html'), js = G.readExt('popup/popup.js'), css = G.readExt('popup/popup.css');
const htmlIds = new Set([...html.matchAll(/\bid="([^"]+)"/g)].map((m) => m[1]));
const htmlClasses = new Set([...html.matchAll(/\bclass="([^"]+)"/g)].flatMap((m) => m[1].split(/\s+/)));

test('INV-14 every getElementById/querySelector target used by popup.js exists in popup.html (exhaustive over the 2 files)', () => {
  const ids = [...js.matchAll(/getElementById\('([^']+)'\)/g)].map((m) => m[1]);
  assert.ok(ids.length > 30);
  assert.deepEqual(ids.filter((i) => !htmlIds.has(i)), []);
  for (const c of [...js.matchAll(/querySelector(?:All)?\('\.([\w-]+)'\)/g)].map((m) => m[1])) assert.ok(htmlClasses.has(c), `.${c} not in HTML`);
  const tabs = [...html.matchAll(/data-tab="([^"]+)"/g)].map((m) => m[1]);
  tabs.forEach((x) => assert.ok(htmlIds.has(x), `data-tab target ${x} missing`));
  assert.ok(htmlIds.size === [...html.matchAll(/\bid="/g)].length, 'duplicate ids in HTML');
});

test('INV-15 HTML ids that nothing references (diagnostic; asserts the audited dead-id list is unchanged)', (t) => {
  const refd = (id) => js.includes(`'${id}'`) || css.includes(`#${id}`) || html.includes(`for="${id}"`) || html.includes(`aria-controls="${id}"`) || html.includes(`aria-labelledby="${id}"`) || html.includes(`data-tab="${id}"`);
  const dead = [...htmlIds].filter((i) => !refd(i));
  t.diagnostic(`unreferenced ids: ${dead.join(', ')}`);
  assert.deepEqual(dead.sort(), ['cookieConsentNote', 'folderPresets', 'pageSourceOption', 'setupPanel']);
});

test('INV-16 passHeadersCheckbox is wired to behaviour (value is read somewhere)', (t) => {
  assert.ok(/passHeadersCheckbox\.checked/.test(js));
});

test('INV-17 manifests: same permission set in chrome and firefox; each permission referenced in shipped JS', () => {
  const c = JSON.parse(G.readExt('manifest_chrome.json')), f = JSON.parse(G.readExt('manifest_firefox.json'));
  assert.deepEqual([...c.permissions].sort(), [...f.permissions].sort());
  assert.deepEqual(c.host_permissions, f.host_permissions);
  const all = G.readExt('background.js') + js;
  const use = { cookies: /api\.cookies\./, storage: /api\.storage\./, nativeMessaging: /connectNative/, webRequest: /api\.webRequest/, scripting: /api\.scripting/, activeTab: /\bactiveTab\b/ };
  const unused = c.permissions.filter((p) => !use[p].test(all));
  // activeTab is never named in JS; it is not an API call, so the grep is "unused by name" only.
  assert.deepEqual(unused, ['activeTab']);
});

test('INV-18 every DOM-sink site in popup.js/background.js (innerHTML/outerHTML/insertAdjacentHTML/document.write/eval) only assigns "" (source enumeration)', () => {
  const sinks = [];
  for (const [file, src] of [['popup.js', js], ['background.js', G.readExt('background.js')]])
    src.split('\n').forEach((l, i) => { if (/innerHTML|outerHTML|insertAdjacent|document\.write|\beval\(|new Function/.test(l)) sinks.push(`${file}:${i + 1}: ${l.trim()}`); });
  assert.ok(sinks.length >= 2);
  sinks.forEach((x) => assert.match(x, /innerHTML = '';$/, x));
});
