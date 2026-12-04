// Run: node scripts/test_extension_cookies.js
const assert = require('assert');
const { cookieLookupUrls, formatNetscapeCookies } = require('./extension_cookie_tools').load();

const hosts = ['a.b.example.org', 'www.bbc.co.uk', 'shop.example.co.uk', 'foo.co.in',
  'www.abc.com.au', 'news.site.ac.jp', 'www.example.io', '127.0.0.1', '[::1]', 'localhost',
  'alice.github.io', 'alice.duckdns.org', 'alice.unknown-hosting.example'];
for (const host of hosts) {
  const url = `https://${host}/watch`;
  assert.deepStrictEqual(cookieLookupUrls(url), [url]);
}

const out = formatNetscapeCookies([
  { name: 'sid', value: 'abc', domain: 'site.com', hostOnly: true, secure: true, path: '/', expirationDate: 1999999999.9 },
  { name: 'pref', value: 'x', domain: '.site.com', hostOnly: false, secure: false, path: '/a' },
  { name: 'dom', value: 'y', domain: 'api.site.com', hostOnly: false, path: '/' },
  { name: '', value: 'skip-no-name', domain: 'site.com' },
  { name: 'nodomain', value: 'skip' },
]).split('\n').filter((l) => l && !l.startsWith('#'));
assert.strictEqual(out.length, 3, 'cookies without a name or domain must be skipped');
assert.deepStrictEqual(out[0].split('\t'), ['site.com', 'FALSE', '/', 'TRUE', '2000000000', 'sid', 'abc'], 'host-only cookie');
assert.deepStrictEqual(out[1].split('\t'), ['.site.com', 'TRUE', '/a', 'FALSE', '0', 'pref', 'x'], 'domain cookie, session expiry 0');
assert.deepStrictEqual(out[2].split('\t'), ['.api.site.com', 'TRUE', '/', 'FALSE', '0', 'dom', 'y'], 'non-host-only cookie gets a leading dot');
for (const l of out) assert.strictEqual(l.split('\t').length, 7, 'every line has the 7 Netscape fields');
assert.ok(formatNetscapeCookies([]).startsWith('# Netscape HTTP Cookie File'), 'header is required by yt-dlp');
const { execFileSync } = require('node:child_process');
const fixture = execFileSync(process.execPath, [require.resolve('./extension_cookie_tools'), 'netscape', 'site.example', 'padded=abc=='], { encoding: 'utf8' });
assert.equal(fixture.split('\n').pop().split('\t')[6], 'abc==', 'the CLI preserves equals signs in cookie values');
console.log(`extension cookie tests passed (${hosts.length} URL-scope cases + format checks)`);
