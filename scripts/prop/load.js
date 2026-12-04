// Loads functions straight out of the shipped extension sources so property tests exercise the real
// code, not a copy. Zero dependencies. Works for plain `function name(` / `async function name(`
// declarations at any nesting level.
//
//   const { load } = require('./load');
//   const f = load('extension/background.js', ['cookieLookupUrls', 'formatNetscapeCookies']);
//   const f = load('extension/popup/popup.js', ['errorToast'], { truncate: (s, n) => ... });  // inject globals
//
// Functions that touch the DOM or `chrome.*` must be given stubs through the third argument.
const fs = require('fs');
const path = require('path');
const ROOT = path.resolve(__dirname, '..', '..');

function extract(src, name) {
  const m = new RegExp(`(?:async\\s+)?function\\s+${name}\\s*\\(`).exec(src);
  if (!m) throw new Error(`function ${name} not found`);
  let i = src.indexOf('{', src.indexOf(')', m.index)), depth = 0, inStr = null, esc = false;
  for (; i < src.length; i++) {
    const c = src[i];
    if (inStr) { if (esc) esc = false; else if (c === '\\') esc = true; else if (c === inStr) inStr = null; continue; }
    if (c === '"' || c === "'" || c === '`') { inStr = c; continue; }
    if (c === '{') depth++;
    else if (c === '}' && --depth === 0) return src.slice(m.index, i + 1);
  }
  throw new Error(`unterminated function ${name}`);
}

function load(file, names, globals = {}) {
  const src = fs.readFileSync(path.join(ROOT, file), 'utf8');
  const code = names.map((n) => extract(src, n)).join('\n');
  const keys = Object.keys(globals);
  return new Function(...keys, `${code}\nreturn { ${names.join(', ')} };`)(...keys.map((k) => globals[k]));
}

module.exports = { load, extract, ROOT };
