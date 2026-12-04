// Loads pure helper functions straight out of extension/background.js so tests run the code that
// actually ships, not a copy. Usage as a module: require('./extension_cookie_tools').load()
// CLI (used by the e2e test): node extension_cookie_tools.js netscape <host> <name=value> [session|persistent]
const { load: loadFunctions } = require('./prop/load');

function load() {
  return loadFunctions('extension/background.js', ['cookieLookupUrls', 'formatNetscapeCookies']);
}

module.exports = { load };

if (require.main === module) {
  const [, , cmd, host, nv, kind] = process.argv;
  const separator = nv?.indexOf('=') ?? -1;
  if (cmd !== 'netscape' || !host || separator < 1) {
    console.error('usage: netscape <host> <name=value> [session|persistent]');
    process.exit(2);
  }
  const name = nv.slice(0, separator);
  const value = nv.slice(separator + 1);
  const { formatNetscapeCookies } = load();
  // Shaped like chrome.cookies.getAll() results: host-only, HttpOnly, no expirationDate for session cookies.
  const c = { name, value, domain: host, hostOnly: true, httpOnly: true, secure: false, path: '/', session: kind !== 'persistent' };
  if (kind === 'persistent') c.expirationDate = 4102444800.5;
  process.stdout.write(formatNetscapeCookies([c]));
}
