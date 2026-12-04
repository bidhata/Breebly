// Loads pure helper functions straight out of extension/background.js so tests run the code that
// actually ships, not a copy. Usage as a module: require('./extension_cookie_tools').load()
// CLI (used by the e2e test): node extension_cookie_tools.js netscape <host> <name=value> [session|persistent]
const fs = require('fs');
const path = require('path');

function extract(src, name) {
  const start = src.indexOf(`function ${name}(`);
  if (start < 0) throw new Error(`function ${name} not found in background.js`);
  let i = src.indexOf('{', start), depth = 0;
  for (; i < src.length; i++) {
    if (src[i] === '{') depth++;
    else if (src[i] === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error(`unterminated function ${name}`);
}

function load() {
  const src = fs.readFileSync(path.join(__dirname, '..', 'extension', 'background.js'), 'utf8');
  const code = ['cookieLookupUrls', 'formatNetscapeCookies'].map((n) => extract(src, n)).join('\n');
  return new Function(`${code}; return { cookieLookupUrls, formatNetscapeCookies };`)();
}

module.exports = { load };

if (require.main === module) {
  const [, , cmd, host, nv, kind] = process.argv;
  if (cmd !== 'netscape') { console.error('usage: netscape <host> <name=value> [session|persistent]'); process.exit(2); }
  const [name, value] = nv.split('=');
  const { formatNetscapeCookies } = load();
  // Shaped like chrome.cookies.getAll() results: host-only, HttpOnly, no expirationDate for session cookies.
  const c = { name, value, domain: host, hostOnly: true, httpOnly: true, secure: false, path: '/', session: kind !== 'persistent' };
  if (kind === 'persistent') c.expirationDate = 4102444800.5;
  process.stdout.write(formatNetscapeCookies([c]));
}
