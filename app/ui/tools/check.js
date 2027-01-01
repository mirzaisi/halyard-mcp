#!/usr/bin/env node
/* Checks for the Halyard app window. Node only, no packages, no network.
 *   node app/ui/tools/check.js        (from the repo root)
 * 1 syntax of every script   2 texts: text.js is the copy of locales/app, every language has every key, plural form and
 *   placeholder, every used key exists   3 no network, no HTML strings, strict CSP
 * 4 contrast of the colour tokens, light and dark (text, controls, focus rings, inactive buttons, hover), the QR dark on
 *   white, no physical side in the CSS (Arabic mirrors), buttons wrap long labels
 * 5 every screen and state listed in docs/APP_UI.md renders in a small fake DOM, in every language and both looks:
 *   lang and dir, the look, one focused title, no key, no English left over, no critical text cut to one line
 * 11 languages: the system's language, the choice in Settings and setup, right to left, Latin digits, plural forms,
 *   a broken critical text shows English with a visible note
 * 6c the person's own change: Edit, the kept typing, Send during typing, Ctrl+Enter, a refused character, Escape, Undo,
 *   a dropped tag shown before Send
 * 6 the approval flow: Send is not focused, stays inactive until the text was seen, then sends once with the draft's
 *   hash; a refusal (declined, replaced, chat taken off the list, pressed elsewhere) is said in plain words
 * 9 private reading: switching off asks for one confirmation, switching on does not; the read-mark line on drafts
 * 10 the hidden-character rule equals internal/draft.HiddenRune (tools/hidden-ranges.txt)
 * 12 the states around the core: start at sign-in, locked and banned accounts, config.json, what Send sent
 * 12b the first open: the window starts a program that is simply not there, once, with "starting" meanwhile; a failed
 *   start, a later stop and a state with a reason keep their screens
 * 7b the sync strip on every step after linking, screens that fill by themselves   7c the order of the first run,
 *   Connect your AI (the reopen sentence after Add, no waiting test; with no app found the three "Get it" rows, which
 *   name ids only; with one found they are folded; the list that looks again by itself), the end page, the keyboard path
 *   in the chat list
 * 13 in a real headless browser when one is found (tools/browser.js): Continue in the window with 800 chats at
 *   360 x 520, 1120 x 780 and 150 % text size in every language, the Tab path with visible focus, Send in view */
'use strict';
const fs = require('fs'), path = require('path'), vm = require('vm');
const UI = path.resolve(__dirname, '..'), DOC = path.resolve(UI, '..', '..', 'docs', 'APP_UI.md');
const SCRIPTS = ['text.js', 'core.js', 'art.js', 'demo.js', 'app.js', 'start.js'];
const read = (f) => fs.readFileSync(path.join(UI, f), 'utf8');
let failed = 0, passed = 0;
const ok = (cond, what) => { if (cond) passed++; else { failed++; console.log('FAIL ' + what); } };

// ---------------------------------------------------------------- 1 syntax
for (const f of SCRIPTS.concat(['tools/check.js'])) {
  try { new vm.Script(read(f), { filename: f }); ok(true); } catch (e) { ok(false, 'syntax ' + f + ': ' + e.message); }
}

// ---------------------------------------------------------------- 2 texts
// text.js is the copy of locales/app/*.json (tools/texts.js); locales/check.js checks the files themselves in depth
ok(require('./texts.js').upToDate(), 'app/ui/text.js is not the copy of locales/: run node app/ui/tools/texts.js');
const textCtx = { window: {} }; vm.runInNewContext(read('text.js'), textCtx);
const LOC = textCtx.window.HY_LOCALES, LANGS = Object.keys(LOC), en = LOC.en, CRITICAL = textCtx.window.HY_CRITICAL || [];
ok(LANGS[0] === 'en', 'English is not the first language in text.js');
ok(LANGS.length >= 6, 'text.js has only ' + LANGS.length + ' languages');
const holes = (s) => [...String(s).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort().join(',');
const PL = /_(zero|one|two|few|many|other)$/;
const meta = (k) => k.startsWith('_');
for (const lang of LANGS) {
  const o = LOC[lang], cats = new Intl.PluralRules(lang).resolvedOptions().pluralCategories;
  ok(typeof o._name === 'string' && o._name.trim() !== '' && ['ltr', 'rtl'].includes(o._dir) && ['source', 'project', 'machine'].includes(o._status), lang + ': _name, _dir or _status missing');
  for (const k of Object.keys(en)) {
    if (meta(k)) continue;
    if (PL.test(k)) {                                       // plural forms: every category of the language
      const base = k.replace(PL, '');
      for (const c of cats) ok(typeof o[base + '_' + c] === 'string' && o[base + '_' + c].trim() !== '', lang + ' is missing ' + base + '_' + c);
      continue;
    }
    ok(typeof o[k] === 'string', lang + ' is missing ' + k);
    if (typeof o[k] === 'string') ok(holes(en[k]) === holes(o[k]), lang + ': placeholders differ for ' + k + ': ' + holes(en[k]) + ' / ' + holes(o[k]));
  }
  for (const k of Object.keys(o)) if (!meta(k)) ok(k in en || (PL.test(k) && (k.replace(PL, '_other') in en)), lang + ' has ' + k + ', English does not');
}
const critical = (k) => CRITICAL.includes(k) || CRITICAL.includes(k.replace(PL, '_other'));
for (const k of CRITICAL) ok(k in en, 'locales/critical.json names ' + k + ', which is not a window text');
const code = SCRIPTS.filter((f) => f !== 'text.js').map(read).join('\n');
const used = new Set();
// direct calls must name a defined key; a key ending in "." is a prefix completed by a family below
for (const m of code.matchAll(/\b(?:HY\.)?tn?\('([a-z][\w.]*[\w])'/g)) used.add(m[1]);
for (const m of code.matchAll(/HY\.pluraln?\('([a-z][\w.]*[\w])'/g)) { used.add(m[1] + '_one'); used.add(m[1] + '_other'); }
// any other string literal that is exactly a key counts as a use (keys chosen in a ternary or a table)
const literals = new Set([...code.matchAll(/'([a-z][\w.]*)'/g)].map((m) => m[1]));
const reached = (k) => used.has(k) || literals.has(k);
// keys built from a value: every value the code can produce
const fam = (pre, list, post) => list.forEach((x) => (post || ['']).forEach((p) => used.add(pre + x + p)));
fam('link.', ['connected', 'connecting', 'phone_offline', 'logged_out', 'no_internet', 'outdated', 'not_linked', 'locked', 'banned', 'restricted', 'replaced', 'stopped_trying'], ['', '.body']);
fam('out.', ['sent', 'declined', 'expired', 'unknown', 'failed', 'changed', 'gone', 'replaced', 'chat_removed', 'member_left', 'elsewhere', 'untold', 'scheduled'], ['.title', '.body', '.short']);
fam('why.', ['declined', 'replaced', 'used', 'chat_removed', 'member_left', 'members_unknown', 'gone', 'changed', 'edited', 'not_opened', 'not_linked', 'account_changed', 'not_paused', 'already', 'policy_damaged', 'noask_blocked',
  'scheduled', 'sched_time', 'sched_too_close', 'sched_gone', 'sched_sending', 'sched_sent', 'sched_full', 'sched_made_again',
  'way_changed', 'native_too_close', 'handing', 'kept', 'kept_offline', 'kept_refused', 'kept_account', 'not_known',
  'send_now_held', 'change_taken_back']);
fam('sl.why.', ['late', 'unlinked', 'account', 'chat_removed', 'member_left', 'altered', 'whatsapp', 'offline', 'crash', 'no_answer',
  'wa_refused', 'wa_full', 'wa_failed', 'taken_back', 'take_back_accepted', 'no_word', 'wa_offline', 'wa_no_answer', 'wa_crash']);   // app.js SL_WHY and SL_WA_WHY, the daemon's reasons
fam('sl.wa.', ['take_back', 'unlinked', 'account']);   // app.js laterSection: why one WhatsApp holds says more
fam('inchat.st.', ['scheduling', 'scheduled', 'failed', 'cancelled', 'changed', 'missed', 'stopped', 'restored', 'sent', 'not_sent', 'unknown', 'handing', 'with_whatsapp']);   // app.js LATER_ST, chatLaterState
fam('noask.blocked.', ['not_paired', 'inchat_off', 'all_chats', 'list']);   // app.js NOASK_BLOCKED, the daemon's reasons
fam('noask.self_off.', ['not_paired', 'account', 'inchat_off', 'all_chats', 'list']);   // app.js NOASK_SELF_OFF
fam('ap.edit.err.', ['refused_char', 'too_long', 'empty', 'secret', 'no_earlier']);
fam('press.err.', ['expired', 'not_pending', 'not_available', 'too_many_pending', 'drafts_paused', 'stopped', 'slow', 'invalid_params', 'internal']);
fam('pf.', ['expired', 'no_internet', 'outdated', 'too_many', 'phone_offline', 'refused', 'keychain', 'busy', 'passkey', 'blocked'], ['.title', '.body']);
fam('f.', ['stopped', 'starting', 'restarting', 'not_answering', 'pipe_taken', 'keychain', 'key_missing', 'version'], ['.title', '.body', '.more']);
fam('f.res.', ['no_daemon', 'start', 'not_answering', 'restart_failed', 'stopped', 'again']);
fam('stat.', ['messages', 'chats', 'readable', 'reads', 'approved', 'declined', 'expired', 'unknown', 'size']);
fam('chats.f.', ['all', 'on', 'off']); fam('src.', ['contacts', 'self', 'group', 'none']);
fam('l.', ['android', 'iphone'], ['.1', '.2', '.3', '.4']);
fam('setup.s.', ['welcome', 'link', 'client', 'chats', 'start']);
fam('reads.tool.', ['wa_read', 'wa_search', 'wa_get_message', 'wa_overview', 'wa_chat_context', 'wa_open_media']);
for (const k of used) ok(k in en, 'used but not defined: ' + k);
const unused = Object.keys(en).filter((k) => !meta(k) && !reached(k));
ok(unused.length === 0, 'defined but never used: ' + unused.join(', '));

// ---------------------------------------------------------------- 3 no network, no HTML strings, CSP
const all = { ...Object.fromEntries(SCRIPTS.map((f) => [f, read(f)])), 'halyard.css': read('halyard.css'), 'index.html': read('index.html') };
const BAD = [/\.innerHTML\b/, /\.outerHTML\b/, /insertAdjacentHTML/, /document\.write/, /\beval\s*\(/, /new\s+Function\b/, /\bfetch\s*\(/, /XMLHttpRequest/, /WebSocket/,
  /EventSource/, /sendBeacon/, /\bimport\s*\(/, /localStorage/, /sessionStorage/, /indexedDB/, /document\.cookie/, /\.src\s*=\s*['"`]http/, /setAttribute\(\s*['"]on/, /setAttribute\(\s*['"]style/, /window\.open\s*\(/];
for (const [f, s] of Object.entries(all)) {
  if (f.endsWith('.js')) for (const re of BAD) ok(!re.test(s), f + ' uses ' + re);
  const urls = [...s.matchAll(/\b(?:https?|wss?|ftp):\/\/[^\s'"`)<>]+/g)].map((m) => m[0]).filter((u) => u !== 'http://www.w3.org/2000/svg');
  ok(urls.length === 0, f + ' has external addresses: ' + urls.join(' '));
  if (f.endsWith('.css')) {
    // the only url()s are the shipped fonts: an @font-face src naming a woff2 file in fonts/ that the program embeds
    const faces = [...s.matchAll(/@font-face\s*\{([^}]*)\}/g)].map((m) => m[1]);
    const fontUrls = faces.flatMap((b) => [...b.matchAll(/url\("(fonts\/[a-z0-9-]+\.woff2)"\) format\("woff2"\)/g)].map((m) => m[1]));
    const embedded = (fs.readFileSync(path.resolve(UI, '..', 'embed.go'), 'utf8').match(/var Files = \[\]string\{([^}]*)\}/) || [])[1] || '';
    ok((s.match(/url\(/g) || []).length === fontUrls.length && fontUrls.length === 2, f + ' loads a url() that is not one of the two shipped fonts');
    for (const u of fontUrls) {
      ok(fs.existsSync(path.join(UI, u)) && fs.readFileSync(path.join(UI, u)).subarray(0, 4).toString('latin1') === 'wOF2', f + ': ' + u + ' is missing or not a woff2 file');
      ok(embedded.includes('"' + u + '"'), f + ': ' + u + ' is not in app/embed.go, so the window would not have it');
    }
    ok(!/@import/.test(s), f + ' uses @import');
  }
}
// fonts: only from the program itself
ok(/font-src 'self';/.test(all['index.html']), "CSP: fonts are not limited to the program's own files");
// the fonts' licences are in the notices the release ships (packaging/release puts THIRD_PARTY_NOTICES.md in the zip)
{
  const notices = fs.readFileSync(path.resolve(UI, '..', '..', 'THIRD_PARTY_NOTICES.md'), 'utf8');
  for (const name of ['Figtree', 'Noto Sans Arabic', 'Lucide']) ok(notices.includes(name), 'THIRD_PARTY_NOTICES.md does not name ' + name);
  ok(/SIL Open Font License/.test(notices) && /ISC License/.test(notices), 'THIRD_PARTY_NOTICES.md lacks the OFL or the ISC licence text');
}
const html = all['index.html'];
const csp = (html.match(/http-equiv="Content-Security-Policy" content="([^"]+)"/) || [])[1] || '';
for (const d of ["default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'none'", "object-src 'none'", "base-uri 'none'", "form-action 'none'"]) ok(csp.includes(d), 'CSP lacks ' + d);
ok(!/unsafe-inline|unsafe-eval|\*/.test(csp), 'CSP allows inline, eval or wildcards');
ok(!/<script(?![^>]*\ssrc=)[^>]*>/.test(html), 'index.html has an inline script');
ok(!/\sstyle=|<style/.test(html), 'index.html has inline style');
ok(!/\son[a-z]+=/.test(html), 'index.html has an inline event handler');
ok(SCRIPTS.every((f) => html.includes('src="' + f + '"')), 'index.html does not load every script');

// ---------------------------------------------------------------- 4 contrast
function tokens(css, sel) {
  const block = (css.match(new RegExp(sel.replace(/[.[\]"=]/g, '\\$&') + '\\s*\\{([^}]*)\\}')) || [])[1] || '';
  return Object.fromEntries([...block.matchAll(/--([\w-]+):\s*(#[0-9a-fA-F]{6})/g)].map((m) => [m[1], m[2]]));
}
const lum = (hex) => { const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4); return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]; };
const ratio = (a, b) => { const x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
const light = tokens(all['halyard.css'], '.studio'), dark = { ...light, ...tokens(all['halyard.css'], '.studio[data-theme="dark"]') };
const lowest = [];
for (const [name, v] of [['light', light], ['dark', dark]]) {
  const pairs = [];
  for (const fg of ['text', 'text-2', 'signal']) for (const bg of ['ground', 'sheet', 'card', 'hover']) pairs.push([fg, bg, 4.5]);
  pairs.push(['sheet', 'text', 4.5]);                       // filled button, toast, error band
  pairs.push(['text', 'bubble', 4.5]);
  for (const bg of ['card', 'sheet']) pairs.push(['edge', bg, 3]);   // control outlines: controls sit on the sheet or a card, never on the ground
  for (const bg of ['card', 'sheet']) pairs.push(['signal', bg, 3]);          // warning borders
  pairs.push(['ground', 'text', 4.5]);                      // the current page in the side navigation
  for (const bg of ['ground', 'sheet', 'card', 'hover']) pairs.push(['text', bg, 3]);   // focus ring (2px, var(--text))
  pairs.push(['sheet', 'text', 3]);                         // focus ring on a filled band or button (tray, error band, chosen segment)
  pairs.push(['text-2', 'hover', 4.5]);                    // inactive buttons: label and dashed outline (both text-2)
  for (const [fg, bg, need] of pairs) {
    ok(v[fg] && v[bg], name + ' token missing: ' + fg + ' or ' + bg);
    if (!v[fg] || !v[bg]) continue;
    const r = ratio(v[fg], v[bg]);
    ok(r >= need, name + ' contrast ' + fg + ' on ' + bg + ' is ' + r.toFixed(2) + ', needs ' + need);
    if (need === 4.5) lowest.push([r, name + ' ' + fg + ' on ' + bg]);
  }
  // the filled button's hover colour: color-mix(text 84%, sheet), with the sheet colour as its label
  const mix = (a, b, p) => '#' + [1, 3, 5].map((i) => Math.round(parseInt(a.slice(i, i + 2), 16) * p + parseInt(b.slice(i, i + 2), 16) * (1 - p)).toString(16).padStart(2, '0')).join('');
  const hov = ratio(v.sheet, mix(v.text, v.sheet, 0.84));
  ok(hov >= 4.5, name + ' contrast of a filled button on hover is ' + hov.toFixed(2));
  lowest.push([hov, name + ' filled button on hover']);
}
lowest.sort((a, b) => a[0] - b[0]);
{
  const css = all['halyard.css'];
  // inactive controls use their own colours, never opacity (which would take their label below 4.5:1)
  const rules = [...css.matchAll(/([^{}]+)\{([^}]*)\}/g)].map((m) => [m[1].trim(), m[2]]);
  const faded = rules.filter(([sel, body]) => /disabled/.test(sel) && /opacity/.test(body)).map(([sel]) => sel);
  ok(faded.length === 0, 'inactive controls are faded with opacity: ' + faded.join(' | '));
  // the QR code is dark on white in both themes, whatever the theme does
  ok(/\.s-qr \.code \{[^}]*background: #ffffff/.test(css), 'the QR code area is not white');
  ok(!rules.some(([sel, body]) => /data-theme/.test(sel) && /s-qr/.test(sel) && /background|color|filter/.test(body)), 'a theme changes the QR code');
  const qr = /qrSvg\(grid\)[\s\S]{0,600}/.exec(all['app.js']);
  ok(qr && /fill: '#ffffff'/.test(qr[0]) && /fill: '#000000'/.test(qr[0]), 'the QR modules are not black on white');
  ok(ratio('#000000', '#ffffff') >= 15, 'QR contrast');
  // right to left: no physical side in the layout, except where a rule says why
  const physical = css.split(/\r?\n/).filter((l) => /(^|[\s;{])(left|right|margin-left|margin-right|padding-left|padding-right|border-left|border-right)\s*:|text-align:\s*(left|right)|translateX\(/.test(l))
    .filter((l) => !/both directions|dir="rtl"|@keyframes|\.s-snippet|\.s-switch::after \{ background/.test(l));
  ok(physical.length === 0, 'halyard.css uses a physical side that does not mirror in Arabic: ' + physical.map((l) => l.trim().slice(0, 70)).join(' | '));
  ok(/\[dir="rtl"\] \[aria-checked="true"\] > \.s-switch::after/.test(css), 'the switch knob does not move the other way in Arabic');
  ok(/\[dir="rtl"\] \.s-ic\.chev/.test(css), 'arrows do not point the other way in Arabic');
  // long German and Spanish labels wrap inside the button instead of leaving a 360 px screen
  for (const sel of ['.s-btn, .s-btn2', '.s-link']) {
    const body = (rules.find(([s]) => s === sel) || [])[1] || '';
    ok(body && !/nowrap/.test(body) && /overflow-wrap: anywhere/.test(body) && /max-width: 100%/.test(body), sel + ' does not wrap a long label');
  }
}

let factWidth = null;
// ---------------------------------------------------------------- fact lists: no value column under 18 characters
// The fake DOM has no layout, so this computes the narrowest value column of every fact list (the facts beside a draft,
// the file inside the message card, Settings' Advanced part) for every window width from 360 to 2400 px from the rules
// in halyard.css itself: the page's padding and greatest width, the draft's two columns and where they become one, the
// card paddings and borders, the icon column of a fact, the file's two columns, and the columns of Advanced. Container
// queries are applied the way the browser does: every one whose width matches, in the order of the file. A changed rule
// changes the numbers; a rule this cannot read fails the check. Characters are counted in the monospaced value font at
// 0.62 em (wider than Cascadia Mono and Consolas), so the count errs low. Seen in pictures on 24 Dec: the long path
// label squeezed the file card's value column to one character per line.
{
  const css = all['halyard.css'].replace(/\/\*[\s\S]*?\*\//g, '');
  const blocks = [], stack = [];
  for (let i = 0, start = 0; i < css.length; i++) {
    if (css[i] === '{') { stack.push({ head: css.slice(start, i).trim(), from: i + 1 }); start = i + 1; }
    else if (css[i] === '}') {
      const top = stack.pop();
      if (top && !top.head.startsWith('@')) blocks.push({ sels: top.head.split(',').map((x) => x.trim()), cond: stack.length ? stack[stack.length - 1].head : null, body: css.slice(top.from, i) });
      start = i + 1;
    }
  }
  // does a block's condition hold at window width w? (only container queries on the window's width count here)
  const holds = (cond, w) => {
    if (!cond) return true;
    if (!/^@container studio\b/.test(cond)) return false;
    const max = /max-width:\s*(\d+)px/.exec(cond), min = /min-width:\s*(\d+)px/.exec(cond);
    return (!max || w <= Number(max[1])) && (!min || w >= Number(min[1]));
  };
  const decl = (body, name) => { const m = new RegExp('(?:^|;)\\s*' + name.replace(/-/g, '\\-') + ':\\s*([^;]+)').exec(body); return m ? m[1].trim() : null; };
  /** The value of a property (or of a custom property, sel '.studio' with its '.studio > *' overrides) at width w. */
  const at = (sels, name, w) => { let v = null; for (const b of blocks) if (b.sels.some((s) => sels.includes(s)) && holds(b.cond, w)) { const x = decl(b.body, name); if (x !== null) v = x; } return v; };
  const px = (v) => { const m = /^(-?\d+(?:\.\d+)?)px$/.exec(String(v).trim()); return m ? Number(m[1]) : String(v).trim() === '0' ? 0 : NaN; };
  const val = (v, w) => { const m = /^var\(--([\w-]+)\)$/.exec(String(v).trim()); return m ? px(at(['.studio', '.studio > *'], '--' + m[1], w)) : px(v); };
  // the inline (start and end) size of a padding or margin: its -inline form wins over the shorthand when it comes later
  const inline = (sel, prop, w) => {
    let v = NaN;
    for (const b of blocks) if (b.sels.includes(sel) && holds(b.cond, w)) {
      const short = decl(b.body, prop), own = decl(b.body, prop + '-inline');
      if (short !== null) { const p = short.split(/\s+/); v = val(p.length === 1 ? p[0] : p[1], w); }
      if (own !== null) v = val(own.split(/\s+/)[0], w);
    }
    return v;
  };
  const cols = (v) => { const r = /^repeat\((\d+),/.exec(String(v)); return r ? Number(r[1]) : (String(v).match(/minmax\(/g) || []).length; };
  const second = (v) => Number((/minmax\(0,\s*1fr\)\s+minmax\(0,\s*(\d+)px\)\s*$/.exec(String(v)) || [])[1]);
  const monoPx = Number((/(\d+)px\/\d+px/.exec(at(['.s-mono'], 'font', 1920)) || [])[1]);
  const factIndent = px(decl((blocks.find((b) => b.sels.includes('.s-fact') && !b.cond) || {}).body || '', 'padding-inline-start'));
  const plainFacts = blocks.some((b) => b.sels.includes('.s-file .s-fact') && b.sels.includes('.s-adv .s-fact') && /padding-inline-start:\s*0/.test(b.body));
  const charPx = monoPx * 0.62, minChars = 18, border = 1;
  const sample = 1920, numbers = { monoPx, factIndent, pad: val('var(--pad)', sample), page: val('var(--page)', sample), aside: second(at(['.s-draft'], 'grid-template-columns', sample)),
    gap: val(at(['.s-draft'], 'gap', sample), sample), card: inline('.s-pad', 'padding', sample), fileCol: second(at(['.s-file'], 'grid-template-columns', sample)),
    fileMargin: inline('.s-file', 'margin', sample), filePad: val(at(['.s-file'], 'padding', sample), sample), adv: cols(at(['.s-advbody'], 'grid-template-columns', sample)),
    advPad: inline('.s-advbody', 'padding', sample) };
  const unread = Object.entries(numbers).filter(([, v]) => !Number.isFinite(v)).map(([k]) => k);
  ok(unread.length === 0 && plainFacts, 'fact width check: could not read ' + unread.concat(plainFacts ? [] : ['the plain facts of the file and Advanced']).join(', ') + ' from halyard.css');
  ok(/class: 's-box s-pad', 'aria-labelledby': 'h-who' \}[^;]*\bwho\b/.test(all['app.js']) && /class: 's-file', 'aria-labelledby': 'h-file' \}/.test(all['app.js']) && /class: 's-advbody' \}/.test(all['app.js']),
    'fact width check: the facts beside a draft, the file or Advanced are no longer where this check measures them');
  if (!unread.length) {
    let worst = { chars: Infinity };
    for (let w = 360; w <= 2400; w++) {
      const sheet = w - 2 * Math.max(val('var(--pad)', w), (w - val('var(--page)', w)) / 2);
      const draft = at(['.s-draft'], 'grid-template-columns', w), aw = second(draft), gap = val(at(['.s-draft'], 'gap', w), w);
      const aside = aw ? Math.min(aw, sheet - gap) : sheet, main = aw ? sheet - gap - aside : sheet;
      const facts = aside - 2 * border - 2 * inline('.s-pad', 'padding', w) - factIndent;
      const fileInner = main - 2 * border - 2 * inline('.s-file', 'margin', w) - 2 * border - 2 * val(at(['.s-file'], 'padding', w), w);
      const fc = second(at(['.s-file'], 'grid-template-columns', w)), fgap = 24;
      const file = fc ? fileInner - fgap - Math.min(fc, fileInner / 2) : fileInner;
      const n = cols(at(['.s-advbody'], 'grid-template-columns', w)), agap = val(at(['.s-advbody'], 'gap', w), w);
      const adv = (sheet - 4 - 2 * inline('.s-advbody', 'padding', w) - (n - 1) * agap) / n;
      for (const [where, width] of [['facts beside the draft', facts], ['file', file], ['Advanced', adv]]) {
        const chars = Math.floor(width / charPx);
        if (chars < worst.chars) worst = { chars, where, w };
      }
    }
    ok(worst.chars >= minChars, 'fact width check: the ' + worst.where + ' value column has room for only ' + worst.chars + ' characters at ' + worst.w + ' px');
    factWidth = worst;
  }
}

// ---------------------------------------------------------------- 5 a small fake DOM
function fakeDom() {
  let active = null;
  class Node {
    constructor(type) { this.nodeType = type; this.parentNode = null; this.childNodes = []; }
    get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
    get textContent() { return this.nodeType === 3 ? this.data : this.childNodes.map((n) => n.textContent).join(''); }
    set textContent(v) { if (this.nodeType === 3) { this.data = String(v); return; } this.replaceChildren(String(v)); }
    append(...kids) { for (let k of kids) { if (!(k instanceof Node)) k = new Text(String(k)); /* like a browser: anything else becomes text */ if (k.parentNode) k.remove(); k.parentNode = this; this.childNodes.push(k); } }
    replaceChildren(...kids) { for (const k of this.childNodes) k.parentNode = null; this.childNodes = []; this.append(...kids.filter((k) => k !== '')); }
    remove() { if (this.parentNode) { this.parentNode.childNodes = this.parentNode.childNodes.filter((n) => n !== this); this.parentNode = null; } }
  }
  class Text extends Node { constructor(s) { super(3); this.data = String(s); } }
  class El extends Node {
    constructor(tag) {
      super(1); this.tagName = tag.toUpperCase(); this.attrs = new Map(); this.listeners = {}; this.open = false;
      const self = this;
      this.style = { props: {}, setProperty(k, v) { this.props[k] = v; } };
      this.dataset = new Proxy({}, { get: (_, k) => self.getAttribute('data-' + String(k).replace(/[A-Z]/g, (c) => '-' + c.toLowerCase())) ?? undefined,
        set: (_, k, v) => { self.setAttribute('data-' + String(k).replace(/[A-Z]/g, (c) => '-' + c.toLowerCase()), v); return true; } });
      this.value = ''; this.checked = false;
    }
    setAttribute(k, v) { this.attrs.set(k, String(v)); if (k === 'value') this.value = String(v); }
    getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
    get id() { return this.getAttribute('id') || ''; }   // as in a browser: the page restores focus by el.id
    removeAttribute(k) { this.attrs.delete(k); }
    hasAttribute(k) { return this.attrs.has(k); }
    get hidden() { return this.attrs.has('hidden'); }
    set hidden(v) { if (v) this.attrs.set('hidden', ''); else this.attrs.delete('hidden'); }
    addEventListener(type, f) { (this.listeners[type] = this.listeners[type] || []).push(f); }
    dispatch(type, extra) { const e = { type, target: this, preventDefault() {}, ...extra }; for (const f of this.listeners[type] || []) f(e); if (type === 'click' && typeof this.onclick === 'function') this.onclick(e); }
    click() { this.dispatch('click'); }
    focus() { active = this; }
    showModal() { this.open = true; } close() { this.open = false; }
  }
  const body = new El('body'), html = new El('html'), app = new El('div'), layer = new El('div');
  app.setAttribute('id', 'app'); layer.setAttribute('id', 'layer'); body.append(app, layer); html.append(body);
  const walk = (n, f) => { f(n); for (const k of n.childNodes) walk(k, f); };
  const document = {
    body, documentElement: html,
    createElement: (t) => new El(t), createElementNS: (_, t) => new El(t), createTextNode: (s) => new Text(s),
    getElementById: (id) => { let hit = null; walk(html, (n) => { if (!hit && n.nodeType === 1 && n.getAttribute('id') === id) hit = n; }); return hit; },
    get activeElement() { return active; },
  };
  return { document, body, app, walk };
}

function runRoute(hash, opts) {
  const dom = fakeDom(), queue = [], listeners = {}, errors = [];
  let clock = 0, seq = 0;
  const timer = (f, ms) => { const id = ++seq; queue.push({ id, at: clock + (ms || 0), f }); return id; };
  const ctx = {
    document: dom.document, console: { log() {}, warn() {}, error: (...a) => errors.push(a.join(' ')) },
    setTimeout: timer, clearTimeout: (id) => { const i = queue.findIndex((q) => q.id === id); if (i >= 0) queue.splice(i, 1); },
    setInterval: () => ++seq, clearInterval: () => {}, requestAnimationFrame: (f) => timer(f, 16),
    location: { _h: hash, get hash() { return this._h; }, set hash(v) { this._h = '#' + String(v).replace(/^#/, ''); (listeners.hashchange || []).forEach((f) => timer(f, 0)); } },
    matchMedia: () => ({ matches: !!(opts && opts.dark), addEventListener() {} }),
    navigator: { languages: (opts && opts.languages) || ['en-US'], language: ((opts && opts.languages) || ['en-US'])[0] }, URL, Blob, Promise, Date, Intl,
    addEventListener: (type, f) => { (listeners[type] = listeners[type] || []).push(f); },
  };
  ctx.window = ctx; vm.createContext(ctx);
  let shown = Promise.resolve();
  for (const f of SCRIPTS) {
    if (f === 'start.js') { const real = ctx.HYApp.show; ctx.HYApp.show = (...a) => (shown = real(...a).catch((e) => errors.push(String(e && e.stack || e)))); }
    vm.runInContext(read(f), ctx, { filename: f });
    if (f === 'text.js' && opts && opts.patch) opts.patch(ctx.HY_LOCALES);
    // opts.demo(source) changes the made-up source before the window's first draw (the first look of an opening)
    if (f === 'demo.js' && opts && opts.demo) { const made = ctx.HYDemo; ctx.HYDemo = (o) => opts.demo(made(o)); }
  }
  const settle = async (upTo) => {
    for (let round = 0; round < 50; round++) {
      await shown; await new Promise((r) => setImmediate(r));
      queue.sort((a, b) => a.at - b.at);
      const next = queue[0];
      if (!next || next.at > upTo) break;
      queue.shift(); clock = Math.max(clock, next.at);
      try { next.f(); } catch (e) { errors.push(String(e && e.stack || e)); }
    }
    await shown; await new Promise((r) => setImmediate(r));
  };
  // fire: an event on the window itself (a press, a key), as the page's capture listeners hear it; its target is the
  // window as the page sees it (inside the context that is the context's own global, not ctx)
  const fire = (type, extra) => { const w = vm.runInContext('window', ctx); for (const f of listeners[type] || []) f({ type, target: w, ...extra }); };
  return { ctx, dom, errors, settle, fire, advance: async (ms) => settle(clock + ms) };
}

const textOf = (n) => n.textContent;
// after Send or Not now the next waiting draft opens (front.*): told is the line about the draft before; back opens that
// draft again (with the same demo knobs) to look at its outcome
const told = (r) => { const p = find(r.dom, (n) => n.getAttribute('id') === 'ap-told')[0]; return p ? textOf(p).replace(/\s+/g, ' ') : ''; };
const back = async (r, id, knobs) => { r.ctx.location.hash = '#screen=approval&id=' + id + (knobs || ''); await r.advance(400); };
const find = (dom, f) => { const out = []; dom.walk(dom.document.documentElement, (n) => { if (n.nodeType === 1 && f(n)) out.push(n); }); return out; };
const HEADS = new Set(Object.keys(en).map((k) => k.split('.')[0]));
const KEYLIKE = { test: (w) => /^[a-z]+(\.[a-z0-9_]+)+$/.test(w) && HEADS.has(w.split('.')[0]) };   // a text key shown instead of its text

async function renderAll() {
  const doc = fs.readFileSync(DOC, 'utf8');
  const sec = doc.split(/^## /m).find((s) => s.startsWith('Screens and states')) || '';
  const hashes = [...sec.matchAll(/`(#[^`]*)`/g)].map((m) => m[1]);
  ok(hashes.length >= 40, 'docs/APP_UI.md lists only ' + hashes.length + ' screen states');
  ok(new Set(hashes).size === hashes.length, 'docs/APP_UI.md lists a state twice');
  // English texts that differ in a language: if one of them shows there, a text was left untranslated or hard-coded
  const english = new Map(LANGS.map((lang) => [lang, new Set(Object.keys(en).filter((k) => !meta(k) && !/\{/.test(en[k]) && en[k].length > 3 && LOC[lang][k] !== en[k] && !Object.values(LOC[lang]).includes(en[k])).map((k) => en[k]))]));
  // elements the CSS cuts to one line (text-overflow: ellipsis): no critical text may sit in one
  const cut = (n) => {
    const cls = (x) => (x && x.getAttribute && x.getAttribute('class') || '').split(/\s+/);
    const up = (x, c) => { for (let p = x.parentNode; p; p = p.parentNode) if (cls(p).includes(c)) return !cls(p).includes('wrap'); return false; };
    return (up(n, 's-row') && ['H3', 'P'].includes(n.tagName)) || (up(n, 's-pick') && ['B', 'SMALL'].includes(n.tagName));
  };
  const critTexts = (lang) => CRITICAL.filter((k) => k in LOC[lang]).map((k) => LOC[lang][k].split(/\{\w+\}/).sort((a, b) => b.length - a.length)[0].trim()).filter((s) => s.length > 12);
  let renders = 0;
  for (const hash of hashes) for (const lang of LANGS) for (const theme of ['light', 'dark']) {
    const r = runRoute(hash + (hash === '#' ? '' : '&') + 'lang=' + lang + '&theme=' + theme, { dark: theme === 'light' });   // the system says the opposite: the choice must win
    await r.settle(100);
    renders++;
    const where = hash + ' [' + lang + ', ' + theme + ']', T = LOC[lang];
    ok(r.errors.length === 0, where + ' threw: ' + r.errors.join(' | '));
    const html = r.dom.document.documentElement;
    ok(html.lang === lang && html.getAttribute('dir') === T._dir, where + ' page has lang ' + html.lang + ' dir ' + html.getAttribute('dir'));
    ok(r.dom.app.getAttribute('data-theme') === theme && r.dom.document.getElementById('layer').getAttribute('data-theme') === theme, where + ' is not in the ' + theme + ' look');
    const h1 = find(r.dom, (n) => n.tagName === 'H1');
    ok(h1.length === 1, where + ' has ' + h1.length + ' h1');
    ok(h1[0] && textOf(h1[0]).trim().length > 2, where + ' has an empty title');
    const dialog = find(r.dom, (n) => n.tagName === 'DIALOG' && n.open)[0], act = r.dom.document.activeElement;
    if (dialog) ok(act && textOf(act).trim() === T['act.cancel'], where + ' open dialog does not focus Cancel');
    else ok(act && act.tagName === 'H1', where + ' does not focus its title');
    const words = [], texts = [];
    r.dom.walk(html, (n) => { if (n.nodeType === 3) { words.push(n.data.trim()); texts.push(n.data); } if (n.nodeType === 1) for (const a of ['aria-label', 'placeholder', 'alt']) if (n.getAttribute(a)) words.push(n.getAttribute(a)); });
    // "null" too: a native append() of a null child writes the word (the bug in the old FIDO list box)
    const raw = words.filter((w) => KEYLIKE.test(w) || /undefined|NaN|\[object|^null$|\bnull\b/.test(w));
    ok(raw.length === 0, where + ' shows raw text: ' + raw.slice(0, 5).join(' | '));
    const all = texts.join('');
    ok(!all.includes(T['lang.fallback']) && !all.includes(en['lang.fallback']), where + ' shows a critical text in English (translation missing)');
    const leak = words.filter((w) => english.get(lang).has(w));
    ok(leak.length === 0, where + ' shows English text: ' + leak.slice(0, 3).join(' | '));
    const buttons = find(r.dom, (n) => n.tagName === 'BUTTON');
    ok(buttons.every((b) => textOf(b).trim() || b.getAttribute('aria-label')), where + ' has a button without a name');
    const send = buttons.filter((b) => textOf(b).trim() === T['act.send']);
    if (send.length) ok(send[0].getAttribute('aria-disabled') === 'true' && r.dom.document.activeElement !== send[0], where + ' Send is usable or focused at once');
    if (/screen=approval&id=d1$/.test(hash)) ok(send.length === 1 && buttons.some((b) => textOf(b).trim() === T['act.not_now']), where + ' lacks Send or Not now');
    // no Windows Hello, PIN, security key or lock left on any screen
    ok(!/Windows Hello|security key|FIDO|\bPIN\b/i.test(all) && !find(r.dom, (n) => /\bs-ic (lock|key)\b/.test(n.getAttribute('class') || '')).length, where + ' still shows a credential word or a lock icon');
    const cutCrit = find(r.dom, cut).map(textOf).filter((s) => critTexts(lang).some((c) => s.includes(c)));
    ok(cutCrit.length === 0, where + ' cuts a critical text to one line: ' + cutCrit.slice(0, 2).join(' | '));
  }
  return renders;
}

// ---------------------------------------------------------------- 11 languages: the system's, the choice, right to left, the critical fallback
async function languages() {
  const page = (r) => r.dom.document.documentElement;
  // like the system: an exact match, then the same language, else English
  for (const [want, got] of [[['de-AT', 'en'], 'de'], [['pt-PT'], 'pt-BR'], [['fr-FR', 'es-MX'], 'es'], [['fr'], 'en'], [['ar-EG'], 'ar'], [['tr-TR'], 'tr']]) {
    const r = runRoute('#screen=home', { languages: want });
    await r.settle(100);
    ok(page(r).lang === got, 'system languages ' + want.join(',') + ' gave ' + page(r).lang + ', expected ' + got);
  }
  const rtl = runRoute('#screen=home', { languages: ['ar'] });
  await rtl.settle(100);
  ok(page(rtl).getAttribute('dir') === 'rtl', 'Arabic does not set dir=rtl');
  // phone numbers, ids, paths and hashes stay left to right in Arabic
  const ap = runRoute('#screen=approval&id=d2&lang=ar');
  await ap.settle(100);
  const ltrs = find(ap.dom, (n) => n.tagName === 'BDI' && n.getAttribute('dir') === 'ltr').map(textOf);
  ok(ltrs.some((s) => /^\+1 555 01\d\d$/.test(s)) && ltrs.some((s) => /[\\/]/.test(s)) && ltrs.some((s) => /^[0-9a-f]{16,}$/.test(s)), 'Arabic: number, path or hash is not isolated left to right (' + ltrs.join(' | ') + ')');
  const untrusted = find(ap.dom, (n) => n.tagName === 'BDI' && n.getAttribute('dir') === 'auto');
  ok(untrusted.length > 0, 'Arabic: untrusted names are not isolated');

  // the choice in Settings: every language in its own name, "like the system" first; picking one changes the page
  const s = runRoute('#screen=settings&lang=de');
  await s.settle(100);
  const sel = find(s.dom, (n) => n.tagName === 'SELECT' && /s-langpick/.test(n.getAttribute('class') || ''))[0];
  ok(sel, 'settings: no language choice');
  if (sel) {
    const opts = sel.children.map((o) => [o.getAttribute('value'), textOf(o)]);
    ok(opts[0][0] === '' && opts.length === LANGS.length + 1, 'settings: the choice is not "like the system" and every language');
    for (const lang of LANGS) ok(opts.some(([v, txt]) => v === lang && txt === LOC[lang]._name), 'settings: ' + lang + ' is not offered in its own name');
    ok(sel.value === 'de', 'settings: the chosen language is not selected');
    ok(textOf(s.dom.document.documentElement).includes(LOC.de['set.lang.machine']), 'settings: a machine-written language does not say so');
    sel.value = 'ar'; sel.dispatch('change'); await s.advance(50);
    ok(page(s).lang === 'ar' && page(s).getAttribute('dir') === 'rtl', 'settings: choosing Arabic did not switch the page');
    const sel2 = find(s.dom, (n) => n.tagName === 'SELECT' && /s-langpick/.test(n.getAttribute('class') || ''))[0];
    sel2.value = ''; sel2.dispatch('change'); await s.advance(50);
    ok(page(s).lang === 'en' && !/lang=/.test(s.ctx.location.hash), 'settings: "like the system" did not go back to the system language');
  }
  const e = runRoute('#screen=settings&lang=en');
  await e.settle(100);
  ok(!textOf(e.dom.document.documentElement).includes(en['set.lang.machine']), 'settings: English says it is machine-written');
  // the setup steps offer the same choice
  const w = runRoute('#screen=setup&step=welcome&lang=es');
  await w.settle(100);
  ok(find(w.dom, (n) => n.tagName === 'SELECT' && /s-langpick/.test(n.getAttribute('class') || '')).length === 1, 'setup: no language choice');

  // a critical text that is missing, empty or has other placeholders shows the English text with a visible note;
  // a missing ordinary text shows the English text; never a key, never an empty string
  const broken = runRoute('#screen=approval&id=d1&lang=de', { patch: (L) => { delete L.de['act.send']; L.de['ap.title'] = ' '; L.de['ap.hint.scroll'] = L.de['ap.hint.scroll'] + ' {x}'; delete L.de['ap.f.whole']; } });
  await broken.settle(100);
  const note = LOC.de['lang.fallback'], body = textOf(broken.dom.document.documentElement);
  ok(find(broken.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['act.send'] + ' ' + note).length === 1, 'fallback: a missing critical text is not English with the note');
  ok(find(broken.dom, (n) => n.tagName === 'H1').map(textOf)[0] === en['ap.title'] + ' ' + note, 'fallback: an empty critical text is not English with the note');
  ok(body.includes(en['ap.hint.scroll'] + ' ' + note), 'fallback: a critical text with other placeholders is not English with the note');
  ok(body.includes(en['ap.f.whole']) && !body.includes(en['ap.f.whole'] + ' ' + note), 'fallback: a missing ordinary text is not plain English');
  ok(!/\bact\.send\b|\bap\.title\b/.test(body) && broken.errors.length === 0, 'fallback: a key is shown or the screen threw');

  // plural forms of the language: Arabic has six, Brazilian Portuguese "one" is also 0
  const pl = runRoute('#screen=home&lang=ar');
  await pl.settle(100);
  const HY = pl.ctx.HY;
  ok(HY.pkey('home.need', 0) === 'home.need_zero' && HY.pkey('home.need', 2) === 'home.need_two' && HY.pkey('home.need', 7) === 'home.need_few' && HY.pkey('home.need', 11) === 'home.need_many' && HY.pkey('home.need', 103) === 'home.need_few' && HY.pkey('home.need', 100) === 'home.need_other', 'Arabic plural forms do not follow n % 100');
  ok(HY.num(1234567) === '1,234,567', 'Arabic numbers are not in Latin digits: ' + HY.num(1234567));
  // an empty plural form English does not have falls back to English "other", with the note when critical
  const L = pl.ctx.HY_LOCALES, keepFew = [L.ar['home.need_few'], L.ar['ap.w.group_few']];
  L.ar['home.need_few'] = ''; L.ar['ap.w.group_few'] = ' ';
  ok(HY.plural('home.need', 5) === en['home.need_other'].replace('{n}', '5'), 'fallback: an empty Arabic plural form is not English: ' + HY.plural('home.need', 5));
  ok(HY.plural('ap.w.group', 5) === en['ap.w.group_other'].replace('{n}', '5') + ' ' + L.ar['lang.fallback'], 'fallback: an empty critical Arabic plural form is not English with the note: ' + HY.plural('ap.w.group', 5));
  [L.ar['home.need_few'], L.ar['ap.w.group_few']] = keepFew;
  ok([pl, broken, s, e, w, ap, rtl].every((x) => x.errors.length === 0), 'languages threw: ' + [pl, broken, s, e, w, ap, rtl].flatMap((x) => x.errors).join(' | '));
}

// ---------------------------------------------------------------- 6 the approval flow, step by step
async function approvalFlow() {
  const r = runRoute('#screen=approval&id=d1');
  await r.settle(100);
  const btn = (label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  const send = btn('Send');
  ok(send && send.getAttribute('aria-disabled') === 'true', 'flow: Send starts inactive');
  ok(btn('Not now'), 'flow: no Not now');
  send.click(); await r.advance(10);
  const box = find(r.dom, (n) => (n.getAttribute('class') || '').includes('s-msgbox'))[0];
  ok(box && r.dom.document.activeElement === box, 'flow: clicking the inactive Send does not move focus to the message');
  await r.advance(1200);                                   // armed by time, but not yet seen
  ok(btn('Send').getAttribute('aria-disabled') === 'true', 'flow: Send became active before the text was seen');
  box.scrollHeight = 900; box.clientHeight = 300; box.scrollTop = 600; box.dispatch('scroll');
  ok(btn('Send').getAttribute('aria-disabled') === 'false', 'flow: Send stays inactive after the whole text was seen');
  ok(textOf(find(r.dom, (n) => n.getAttribute('id') === 'ap-hint')[0]) === en['ap.hint.ready'], 'flow: the hint does not say Send sends this message once');
  btn('Send').click(); await r.advance(10);
  ok(!find(r.dom, (n) => n.tagName === 'DIALOG').length, 'flow: Send opened a dialog: one press must be enough');
  await r.advance(500);
  ok(told(r).includes(en['front.next.sent'].replace('{name}', 'Ada Example')) && !/id=d1(&|$)/.test(r.ctx.location.hash), 'flow: after Send the next draft did not open with a line on what was sent (' + told(r) + ')');
  await back(r, 'd1');
  const h1 = find(r.dom, (n) => n.tagName === 'H1')[0];
  ok(h1 && /^Sent at/.test(textOf(h1)), 'flow: after Send the outcome is not "Sent" (got: ' + (h1 && textOf(h1)) + ')');
  ok(r.errors.length === 0, 'flow threw: ' + r.errors.join(' | '));

  // the daemon refuses the press: the screen shows the outcome and says why in plain words
  for (const [why, title] of [['declined', 'out.declined.title'], ['replaced', 'out.replaced.title'], ['chat_removed', 'out.chat_removed.title'], ['used', 'out.elsewhere.title']]) {
    const c = runRoute('#screen=approval&id=d1&refuse=' + why);
    await c.settle(100);
    const cbox = find(c.dom, (n) => (n.getAttribute('class') || '').includes('s-msgbox'))[0];
    cbox.scrollHeight = 10; cbox.clientHeight = 10; cbox.scrollTop = 0; cbox.dispatch('scroll');
    await c.advance(1100);
    find(c.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === 'Send')[0].click();
    await c.advance(600);
    const t1 = find(c.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '';
    ok(t1.startsWith(en[title].replace(/\{at\}.*$/, '').trim()), 'flow: a press refused as ' + why + ' shows "' + t1 + '"');
    ok(!/^Sent at/.test(t1), 'flow: a refused press shows "Sent"');
    ok(c.errors.length === 0, 'flow (' + why + ') threw: ' + c.errors.join(' | '));
  }

  // Not now sends nothing
  const k = runRoute('#screen=approval&id=d1');
  await k.settle(100);
  find(k.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === 'Not now')[0].click();
  await k.advance(100);
  ok(told(k).includes(en['front.next.declined'].replace('{name}', 'Ada Example')), 'flow: after Not now the next draft did not open with a line on the one set aside (' + told(k) + ')');
  await back(k, 'd1');
  ok(find(k.dom, (n) => n.tagName === 'H1').map(textOf)[0] === en['out.declined.title'], 'flow: Not now did not decline the draft');

  // a draft waits a day: the time left is in hours and minutes
  const d = runRoute('#screen=approval&id=d1');
  await d.settle(100);
  ok(/expires in 23 h /.test(textOf(d.dom.document.documentElement)), 'flow: the time left of a day-long draft is not in hours');

  // hidden characters are shown as boxes, never passed through
  const x = runRoute('#screen=approval&id=d2&data=hostile');
  await x.settle(100);
  const boxes = find(x.dom, (n) => n.getAttribute('class') === 's-cc').map(textOf);
  ok(boxes.includes('U+202E'), 'hostile: the right-to-left override is not shown');
  const leaked = []; x.dom.walk(x.dom.document.documentElement, (n) => { if (n.nodeType === 3 && /[\u202A-\u202E\u2066-\u2069\u200B-\u200F]/.test(n.data)) leaked.push(n.data); });
  ok(leaked.length === 0, 'hostile: hidden characters reached the screen: ' + leaked.length);
  const mismatch = find(x.dom, (n) => n.tagName === 'B' && /not what its name says/.test(textOf(n)));
  ok(mismatch.length === 1, 'hostile: the file type mismatch is not warned about');
}

// ---------------------------------------------------------------- 6c the person's own change of the text
async function editFlow() {
  const btn = (r, label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  const area = (r) => find(r.dom, (n) => n.tagName === 'TEXTAREA')[0];
  const all = (r) => textOf(r.dom.document.documentElement);
  const h1 = (r) => find(r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '';
  const open = async (hash) => {
    const r = runRoute(hash);
    await r.settle(100);
    const b = find(r.dom, (n) => n.tagName === 'DIV' && (n.getAttribute('class') || '').includes('s-msgbox'))[0];
    b.scrollHeight = 10; b.clientHeight = 10; b.scrollTop = 0; b.dispatch('scroll');
    await r.advance(1100);
    btn(r, en['ap.edit']).click();
    await r.advance(10);
    return r;
  };
  const type = (r, v) => { const a = area(r); a.value = v; a.dispatch('input'); };
  const key = (r, k, ctrl) => area(r).dispatch('keydown', { key: k, ctrlKey: !!ctrl, metaKey: false, isComposing: false, stopPropagation() {} });
  const ORIG = 'Hi Ada, the book club meets on Thursday at 7. Could you bring the second volume?';

  // the pencil opens a field with the text, focused; the pause keeps the typing; Send sends exactly the changed text
  const r = await open('#screen=approval&id=d1');
  ok(area(r) && area(r).value === ORIG && r.dom.document.activeElement === area(r), 'edit: Edit does not open a focused field with the whole text');
  ok(!find(r.dom, (n) => n.tagName === 'DIV' && (n.getAttribute('class') || '').includes('s-msgbox') && !n.hidden).length, 'edit: the text and the field are shown at once');
  type(r, 'Hi Ada, the book club meets on Friday at 7.');
  ok(all(r).includes(en['ap.f.chars_other'].replace('{n}', '43')), 'edit: the character count does not follow the typing');
  await r.advance(900);
  ok(all(r).includes(en['ap.edited']) && btn(r, en['ap.undo']), 'edit: "Edited by you" with Undo is not shown after the typing was kept');
  btn(r, 'Send').click(); await r.advance(700);
  await back(r, 'd1');
  ok(/^Sent at/.test(h1(r)) && all(r).includes('Friday at 7.') && !all(r).includes('Thursday'), 'edit: Send did not send exactly the changed text (' + h1(r) + ')');

  // Send pressed while the last typing is not kept yet: kept first, then sent
  const q = await open('#screen=approval&id=d1');
  type(q, 'Changed right before Send.');
  btn(q, 'Send').click(); await q.advance(900);
  await back(q, 'd1');
  ok(/^Sent at/.test(h1(q)) && all(q).includes('Changed right before Send.') && !all(q).includes('Thursday'), 'edit: Send during typing did not send the typed text');

  // Ctrl+Enter never sends
  const c = await open('#screen=approval&id=d1');
  type(c, 'Not with the keyboard.');
  key(c, 'Enter', true); await c.advance(900);
  ok(!/^Sent at/.test(h1(c)) && area(c), 'edit: Ctrl+Enter sent the draft or closed the field');

  // a refused character keeps nothing, and Send never sends the old text instead
  const x = await open('#screen=approval&id=d1');
  type(x, 'Bad' + String.fromCharCode(0x2028) + 'line');
  btn(x, 'Send').click(); await x.advance(900);
  ok(!/^Sent at/.test(h1(x)) && all(x).includes(en['ap.edit.err.refused_char'].replace('{char}', 'U+2028')), 'edit: a refused character was not said, or something was sent');

  // Escape goes back to the text from before this edit, also after the typing was kept
  const e = await open('#screen=approval&id=d1');
  type(e, 'Kept for a moment.'); await e.advance(900);
  type(e, 'Kept for a moment, and more.');
  key(e, 'Escape'); await e.advance(900);
  ok(!area(e) && all(e).includes(ORIG) && !all(e).includes(en['ap.edited']), 'edit: Escape did not go back to the text from before the edit');

  // Undo goes back to the AI's text
  const u = await open('#screen=approval&id=d1');
  type(u, 'Mine now.'); await u.advance(900);
  btn(u, en['ap.undo']).click(); await u.advance(900);
  ok(!area(u) && all(u).includes(ORIG) && !all(u).includes(en['ap.edited']), 'edit: Undo did not bring the AI\'s text back');

  // a tag whose text was removed is no longer notified; the view says so, and a Send during that typing waits
  const t = await open('#screen=approval&id=d3&data=tags');
  ok(area(t).value.startsWith('@Ada Example the hall'), 'edit: a tag is not edited as "@" and the name');
  type(t, 'The hall is booked for Saturday. @all please bring chairs. cc @team');
  btn(t, 'Send').click(); await t.advance(900);
  ok(!/^Sent at/.test(h1(t)) && all(t).includes(en['ap.edit.check']) && all(t).includes(en['ap.lost'].replace('{name}', 'Ada Example')),
    'edit: a dropped tag was not shown before Send, or Send did not wait for another press');
  btn(t, 'Send').click(); await t.advance(900);
  await back(t, 'd3', '&data=tags');
  ok(/^Sent at/.test(h1(t)), 'edit: the second press after a dropped tag did not send');

  // voice carries no text: no pencil
  const v = runRoute('#screen=approval&id=d2&data=tags');
  await v.settle(100);
  ok(!btn(v, en['ap.edit']), 'edit: a voice message offers Edit');
  ok([r, q, c, x, e, u, t, v].every((y) => y.errors.length === 0), 'edit flow threw: ' + [r, q, c, x, e, u, t, v].flatMap((y) => y.errors).join(' | '));
}

// ---------------------------------------------------------------- 6b unknowns, and emoji that could carry hidden bits
async function signedFacts() {
  // selectors that change nothing are boxes; many joiners between emoji get a warning
  const u = runRoute('#screen=approval&id=d1&data=emoji_bits');
  await u.settle(100);
  const ut = textOf(u.dom.document.documentElement);
  ok(find(u.dom, (n) => n.getAttribute('class') === 's-cc' && textOf(n) === 'U+FE0F').length === 3, 'emoji: a selector after an emoji that is already an emoji is not shown as a box');
  ok(ut.includes(en['ap.w.joiners.body']) && /4 invisible joiners/.test(ut), 'emoji: many joiners between emoji are not warned about');
  const ok1 = runRoute('#screen=approval&id=d1&data=emoji');
  await ok1.settle(100);
  ok(!find(ok1.dom, (n) => n.getAttribute('class') === 's-cc').length && !textOf(ok1.dom.document.documentElement).includes(en['ap.w.joiners.body']),
    'emoji: ordinary emoji (a family, a heart, a keycap) are flagged');
  // tags: each tagged person with name and number, everyone with the count, the text with names, the plain @word
  const tg = runRoute('#screen=approval&id=d3&data=tags');
  await tg.settle(100);
  const tgt = textOf(tg.dom.document.documentElement);
  ok(tgt.includes(en['ap.f.tags']) && /Ada Example\s*\(\+1 555 0102\)/.test(tgt), 'tags: a tagged person is not shown with name and number');
  ok(tgt.includes(en['ap.f.tag_all'].replace('{members}', '12 members')), 'tags: "everyone" is not shown with the member count');
  const box = find(tg.dom, (n) => (n.getAttribute('class') || '').includes('s-msgbox'))[0];
  ok(box && /^@Ada Example the hall is booked/.test(textOf(box)) && !textOf(box).includes('100000000000001'), 'tags: the text does not show the tag as the receiver sees it');
  ok(find(tg.dom, (n) => n.getAttribute('class') === 's-mention' && n.getAttribute('title') === '+1 555 0102').length === 1, 'tags: the number is not reachable on the name');
  // the character count is what the receiver reads: a tag counts as "@" and the shown name, not its number form
  const seenChars = box ? [...textOf(box)].length : -1;
  ok(seenChars === [...'@Ada Example the hall is booked for Saturday. @all please bring chairs. cc @team'].length &&
    tgt.includes(en['ap.f.chars_other'].replace('{n}', String(seenChars))), 'tags: the character count is not what the receiver sees');
  ok(tgt.includes(en['ap.f.plain_at']) && tgt.includes('@team'), 'tags: the @word that notifies nobody is not named');
  const vo = runRoute('#screen=approval&id=d2&data=tags');
  await vo.settle(100);
  const vot = textOf(vo.dom.document.documentElement);
  ok(vot.includes('0:17') && vot.includes(en['ap.f.voice']) && vot.includes(en['ap.f.no_play']), 'voice: length, kind or "not played here" missing');
  // what the daemon does not send yet says "unknown", never 0, "not readable" or an empty text
  const k = runRoute('#screen=approval&id=d1&data=unknown');
  await k.settle(100);
  const kt = textOf(k.dom.document.documentElement);
  ok(kt.includes(en['ap.f.number_unknown']) && kt.includes(en['ap.w.lid']), 'unknown: a LID recipient does not say the number is not known');
  ok(kt.includes(en['ap.f.readable_unknown']) && !kt.includes(en['ap.f.unreadable']), 'unknown: readability not known is shown as a fact');
  ok(kt.includes(en['ap.client_unknown']), 'unknown: the AI client without a name is not "unknown"');
  ok(kt.includes(en['ap.f.marks.unseen']), 'unknown: the read-mark line does not say it can include messages the AI never saw');
  const g = runRoute('#screen=approval&id=d3&data=unknown');
  await g.settle(100);
  const gt = textOf(g.dom.document.documentElement);
  ok(gt.includes(en['ap.w.group_unknown']) && gt.includes(en['ap.f.members_unknown']) && !/0 people/.test(gt), 'unknown: a group without a member count shows a number');
  // the sending account is shown, from the draft itself
  const f = runRoute('#screen=approval&id=d1');
  await f.settle(100);
  ok(find(f.dom, (n) => n.tagName === 'BDI' && textOf(n) === '+1 555 0199').length > 0, 'facts: the sending account is not shown');
  ok(!textOf(f.dom.document.documentElement).includes(en['ap.f.own']), 'own chat: a draft to someone else says it is your own chat');
  // a draft to the account's own chat (own: true): "You (your own chat)" beside the number, in the facts and under the
  // title, in every language
  for (const lang of LANGS) {
    const o = runRoute('#screen=approval&id=d1&data=own&lang=' + lang);
    await o.settle(100);
    const own = LOC[lang]['ap.f.own'];
    const dd = find(o.dom, (n) => n.tagName === 'DD' && find({ walk: o.dom.walk, document: { documentElement: n } }, (k) => k.tagName === 'BDI' && textOf(k) === '+1 555 0199').length > 0)[0];
    ok(dd && dd.children.some((k) => k.tagName === 'SMALL' && textOf(k) === own), 'own chat [' + lang + ']: the number fact does not say "' + own + '" beside the number');
    const sub = find(o.dom, (n) => n.tagName === 'P' && n.getAttribute('class') === 'sub')[0];
    ok(sub && textOf(sub).includes('+1 555 0199') && textOf(sub).includes(own), 'own chat [' + lang + ']: the line under the title does not say it is your own chat');
    ok(o.errors.length === 0, 'own chat [' + lang + '] threw: ' + o.errors.join(' | '));
  }
  ok([u, ok1, k, g, f].every((x) => x.errors.length === 0), 'facts threw: ' + [u, ok1, k, g, f].flatMap((x) => x.errors).join(' | '));
}

// ---------------------------------------------------------------- 7 setup "choose chats": the real allow list, never a pretend empty one
async function setupChats() {
  const switches = (r) => find(r.dom, (n) => n.getAttribute('role') === 'switch');
  const onCount = (r) => switches(r).filter((n) => n.getAttribute('aria-checked') === 'true').length;
  const next = (r) => find(r.dom, (n) => n.tagName === 'BUTTON' && /^(Allow|Continue without chats)/.test(textOf(n).trim()))[0];
  // the end page says how many chats the AI can read: Continue on the start step, then read it there
  const testChats = async (r) => {
    const go = find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['act.continue'])[0];
    if (go) { go.click(); await r.advance(300); }
    const all = textOf(r.dom.document.documentElement), m = /Your AI can read (\d+) chats/.exec(all);
    return m ? Number(m[1]) : all.includes(en['d.chats_none']) ? 0 : -1;
  };

  // a first install: nothing is readable, nothing is on, and no "kept from before" line
  const f = runRoute('#screen=setup&step=chats&fresh');
  await f.settle(100);
  ok(switches(f).length > 0 && onCount(f) === 0, 'setup chats (first install): ' + onCount(f) + ' switches start on, expected none');
  ok(!find(f.dom, (n) => n.getAttribute('data-kept') !== null).length, 'setup chats (first install): says chats are kept from before');

  // setup entered again (Link again, or after Disconnect): the switches show what is readable now, and a line says so
  const a = runRoute('#screen=setup&step=chats');
  await a.settle(100);
  ok(onCount(a) === 4, 'setup chats (again): ' + onCount(a) + ' switches on, but 4 chats are readable');
  const kept = find(a.dom, (n) => n.getAttribute('data-kept') !== null)[0];
  ok(kept && /4 chats/.test(textOf(kept)), 'setup chats (again): no line says 4 chats are still readable');
  // switching all of them off and continuing narrows every one: the next step offers no chat to test
  for (const s of switches(a).filter((n) => n.getAttribute('aria-checked') === 'true')) s.click();
  ok(next(a) && textOf(next(a)).trim() === 'Continue without chats', 'setup chats (again): Continue does not say "without chats" after switching all off');
  next(a).click(); await a.advance(200);
  ok(find(a.dom, (n) => n.tagName === 'H1').map(textOf)[0] === en['as.title'], 'setup chats (again): Continue did not reach the start step');
  const left = await testChats(a);
  ok(left === 0, 'setup chats (again): ' + left + ' chats are still readable after switching all off');

  // leaving them on keeps them: Continue narrows nothing it showed as on
  const b = runRoute('#screen=setup&step=chats');
  await b.settle(100);
  ok(next(b) && textOf(next(b)).trim() === 'Allow 4 chats', 'setup chats (again): Continue does not count the 4 kept chats');
  next(b).click(); await b.advance(200);
  const kept4 = await testChats(b);
  ok(kept4 === 4, 'setup chats (again): ' + kept4 + ' chats readable after Continue, expected the 4 kept');

  // "Switch all off" switches every chosen chat off, near Continue with the count; there is no "all on"
  const z = runRoute('#screen=setup&step=chats');
  await z.settle(100);
  const zt = () => textOf(z.dom.document.documentElement);
  ok(zt().includes('4 chosen') && find(z.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['chats.clear'] && !n.hidden).length === 1, 'setup chats: no count of the chosen chats or no Switch all off');
  find(z.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['chats.clear'])[0].click();
  ok(onCount(z) === 0 && next(z) && textOf(next(z)).trim() === en['c.none'] && !zt().includes('chosen'), 'setup chats: Switch all off left a chat on');
  ok(!Object.values(en).some((v) => /\b(select|switch) all on\b|\ball on\b|\bselect all\b/i.test(v)), 'chats: a text offers to switch all chats on');
  // most recent first
  const order = find(f.dom, (n) => n.getAttribute('role') === 'switch').map((n) => n.getAttribute('data-jid'));
  ok(order[0] === '15550101@s.whatsapp.net' && order.indexOf('1203630000000003@g.us') === order.length - 1, 'setup chats: the most recent chats are not first: ' + order.slice(0, 3).join());
  ok(a.errors.length + b.errors.length + f.errors.length + z.errors.length === 0, 'setup chats threw: ' + a.errors.concat(b.errors, f.errors, z.errors).join(' | '));
}

// ---------------------------------------------------------------- 7b messages arriving after linking: the sync strip, and screens that fill by themselves
async function arrivingScreens() {
  const text = (r) => textOf(r.dom.document.documentElement);
  const stripOf = (r) => find(r.dom, (n) => /(^|\s)s-sync(\s|$)/.test(n.getAttribute('class') || ''))[0];
  const shown = (r) => { const s = stripOf(r); return !!s && !s.hidden; };
  const bar = (r) => find(r.dom, (n) => n.getAttribute('role') === 'progressbar' && !n.hidden).length;
  const live = (r, history, chats) => { const real = r.ctx.HYDemo; r.ctx.HYDemo = (o) => Object.assign(real(o), { history: async () => history(), chats: async () => chats().map((c) => Object.assign({}, c)) }); r.ctx.location.hash = r.ctx.location.hash + '&data=empty'; };
  const T0 = Date.now(), chat = (n, name, at) => ({ jid: '1555010' + n + '@s.whatsapp.net', kind: 'direct', name, name_source: 'contacts', number: '+1 555 010' + n, members: null, readable: false, last_at: at || Date.now() });

  // the strip sits on every step after linking, in the same place (between the header and the step), never before
  for (const step of ['welcome', 'link', 'client', 'chats', 'start', 'done']) {
    const r = runRoute('#screen=setup&step=' + step + '&fresh');
    await r.settle(100);
    const s = stripOf(r), first = find(r.dom, (n) => /(^|\s)s-first(\s|$)/.test(n.getAttribute('class') || ''))[0];
    const places = first ? first.children.map((k) => k.tagName + '.' + (k.getAttribute('class') || '').split(' ')[0]) : [];
    if (step === 'welcome' || step === 'link') ok(!s, 'sync strip: shown on the ' + step + ' step, before linking');
    else ok(shown(r) && places[1] === 'DIV.s-sync' && places[2] === 'MAIN.', 'sync strip: not in its place on the ' + step + ' step (' + places.join(' ') + ')');
    if (s && shown(r)) ok(text(r).includes(en['hi.go_on']) && bar(r) === 1, 'sync strip: on the ' + step + ' step it does not say the person can go on, or has no moving bar');
    ok(r.errors.length === 0, 'sync strip (' + step + ') threw: ' + r.errors.join(' | '));
  }

  // nothing yet: no "0 messages from 0 chats", a moving bar; then the numbers come without a click; then "all here",
  // and a few seconds later the strip leaves
  let h = { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null };
  const r = runRoute('#screen=setup&step=client');
  live(r, () => h, () => []);
  await r.advance(100);
  ok(text(r).includes(en['hi.wait']) && !/\b0 messages\b/.test(text(r)) && bar(r) === 1, 'arriving: the first wait shows zeros or no moving bar');
  h = { state: 'loading', pct: 50, messages: 415, chats: 12, oldest_at: Date.now() - 86400000 };
  await r.advance(3100);
  ok(/415 messages from 12 chats so far/.test(text(r)) && !text(r).includes(en['hi.wait']), 'arriving: the numbers do not come by themselves');
  h = Object.assign({}, h, { state: 'done' });
  await r.advance(3100);
  ok(shown(r) && text(r).includes(en['hi.done']) && bar(r) === 0, 'arriving: "all here" is not shown');
  const realNow = r.ctx.HY.now; r.ctx.HY.now = () => realNow() + 5000;
  await r.advance(3100);
  ok(!shown(r), 'arriving: the strip does not leave after "all here"');
  // a window that never saw it loading says nothing
  const quiet = runRoute('#screen=home');
  await quiet.settle(100);
  ok(!shown(quiet), 'arriving: Home shows the strip although everything was here');

  // nothing for three minutes: a next step, and it goes away when messages come
  h = { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null };
  const s = runRoute('#screen=setup&step=start');
  live(s, () => h, () => []);
  await s.advance(100);
  ok(!text(s).includes(en['hi.slow']), 'arriving: the slow message comes at once');
  const real = s.ctx.HY.now; s.ctx.HY.now = () => real() + 181000;
  await s.advance(3100);
  ok(text(s).includes(en['hi.slow']), 'arriving: no next step after three minutes without a message');
  h = { state: 'loading', pct: 9, messages: 3, chats: 1, oldest_at: Date.now() };
  await s.advance(3100);
  ok(!text(s).includes(en['hi.slow']), 'arriving: the slow message stays after messages came');

  // Home while older messages load
  const hm = runRoute('#screen=home&state=history_loading');
  await hm.settle(100);
  ok(shown(hm) && /messages from \d+ chats so far/.test(text(hm)), 'arriving: Home does not show the strip while messages load');

  // the chat step fills by itself; a choice, the order and the focus survive the next arrivals
  h = { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null };
  let list = [];
  const c = runRoute('#screen=setup&step=chats');
  live(c, () => h, () => list);
  await c.advance(100);
  const sw = () => find(c.dom, (n) => n.getAttribute('role') === 'switch');
  ok(sw().length === 0 && text(c).includes(en['chats.loading']) && !text(c).includes(en['chats.empty']), 'arriving chats: the empty list does not say chats are on their way');
  h = { state: 'loading', pct: 5, messages: 20, chats: 2, oldest_at: Date.now() };
  list = [chat(1, 'Ada Example', T0 - 2000), chat(2, 'Ben Sample', T0 - 1000)];
  await c.advance(3100);
  ok(sw().length === 2 && sw()[0].getAttribute('data-jid').startsWith('15550102'), 'arriving chats: ' + sw().length + ' chats after two arrived, or not the most recent first');
  sw()[1].focus(); sw()[1].click();
  // a newer chat arrives while the focus is in the list: it goes below, nothing moves
  list = [chat(3, 'Cleo Demo', T0), chat(1, 'Ada Example', T0 - 2000), chat(2, 'Ben Sample', T0 - 1000)];
  await c.advance(3100);
  ok(sw().length === 3 && sw().map((n) => n.getAttribute('data-jid').slice(6, 8)).join() === '02,01,03', 'arriving chats: the order changed under the person');
  ok(sw()[1] && sw()[1].getAttribute('aria-checked') === 'true' && sw()[0].getAttribute('aria-checked') === 'false' && sw()[2].getAttribute('aria-checked') === 'false', 'arriving chats: a choice was lost or made');
  ok(c.dom.document.activeElement === sw()[1], 'arriving chats: the focus was lost');
  ok(find(c.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === 'Allow one chat').length === 1, 'arriving chats: Continue does not count the choice');
  // the person leaves the list: the next arrival sorts it again, most recent first, the choice kept
  c.ctx.HY.h('button').focus();
  list = list.concat([chat(4, 'Dana Test', T0 - 500)]);
  await c.advance(3100);
  ok(sw().map((n) => n.getAttribute('data-jid').slice(6, 8)).join() === '03,04,02,01' && sw()[3].getAttribute('aria-checked') === 'true', 'arriving chats: outside the list the order is not most recent first again');
  h = Object.assign({}, h, { state: 'done' });
  await c.advance(3100);
  ok(text(c).includes(en['hi.done']), 'arriving chats: does not say everything is here');

  // the screen that was left asks nothing more
  let asked = 0;
  const g = runRoute('#screen=setup&step=client');
  live(g, () => { asked++; return { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null }; }, () => []);
  await g.advance(3100);
  g.ctx.location.hash = '#screen=settings&data=empty'; await g.advance(100);
  const then = asked; await g.advance(9000);
  ok(then > 1 && asked === then, 'arriving: a screen that was left keeps asking (' + then + ', ' + asked + ')');
  ok([r, s, c, g, hm, quiet].every((x) => x.errors.length === 0), 'arriving threw: ' + [r, s, c, g, hm, quiet].flatMap((x) => x.errors).join(' | '));
}

// ---------------------------------------------------------------- 7c the order of the first run, Connect your AI, the end, the keyboard
async function firstRun() {
  const runs = [], h1 = (r) => find(r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '';
  const all = (r) => textOf(r.dom.document.documentElement);
  const button = (r, label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  const next = (r) => find(r.dom, (n) => n.tagName === 'BUTTON' && (n.parentNode.getAttribute('class') || '') === 'end').pop();

  // the order: welcome, link, connect your AI, choose chats, start at sign-in, done; no step of its own for history
  const r = runRoute('#screen=setup&step=welcome&state=success&fresh'); runs.push(r);
  await r.settle(100);
  const seen = [h1(r) + ' | ' + (all(r).match(/Step \d of \d/) || [''])[0]];
  const box = find(r.dom, (n) => n.tagName === 'INPUT' && n.getAttribute('type') === 'checkbox')[0];
  box.checked = true; box.dispatch('change');
  next(r).click(); await r.advance(100);
  seen.push(h1(r) + ' | ' + (all(r).match(/Step \d of \d/) || [''])[0]);
  await r.advance(2600);                                        // the demo links after 2.5 s
  for (let k = 0; k < 3; k++) {
    seen.push(h1(r) + ' | ' + (all(r).match(/Step \d of \d/) || [''])[0]);
    next(r).click(); await r.advance(400);
  }
  seen.push(h1(r));
  const want = [en['w.title'] + ' | Step 1 of 5', en['l.title'] + ' | Step 2 of 5', en['cl.title'] + ' | Step 3 of 5', en['c.title'] + ' | Step 4 of 5', en['as.title'] + ' | Step 5 of 5', en['d.title']];
  ok(seen.join(' > ') === want.join(' > '), 'first run order: ' + seen.join(' > '));

  // connect your AI: found apps first with one button each, the ones not found folded under one line with no path in
  // the main view; after Add the plain "close it completely and open it again"; no waiting test
  const cl = runRoute('#screen=setup&step=client&fresh'); runs.push(cl);
  await cl.settle(100);
  const folds = (r) => find(r.dom, (n) => n.tagName === 'DETAILS');
  const foldOf = (r, key) => folds(r).find((n) => n.getAttribute('data-fold') === key);
  const isOpen = (n) => !!n && n.getAttribute('open') !== null;
  const inFold = (n) => { for (let p = n; p; p = p.parentNode) if (p.tagName === 'DETAILS') return true; return false; };
  const paths = find(cl.dom, (n) => n.tagName === 'BDI' && /%[A-Z]+%/.test(textOf(n)) && !inFold(n));
  ok(paths.length === 0, 'connect your AI: a settings path in the main view: ' + paths.map(textOf).join(' | '));
  ok(folds(cl).length === 3 && /Not found on this computer: Cursor and Gemini CLI/.test(textOf(foldOf(cl, 'where').children[0])), 'connect your AI: the apps not found are not folded under one line');
  const adds = find(cl.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['cl.add'] && !inFold(n));
  ok(adds.length === 4, 'connect your AI: ' + adds.length + ' Add buttons, expected one for each of the 4 apps found');
  ok(all(cl).includes('ChatGPT desktop app and Codex'), 'connect your AI: the ChatGPT desktop app is not shown by its own name');
  // with an app found, "Get it" sits folded under one line, closed, and holds the same three rows
  const getFold = foldOf(cl, 'get'), gets = (r) => find(r.dom, (n) => n.tagName === 'BUTTON' && /^get-/.test(n.getAttribute('id') || ''));
  ok(getFold && !isOpen(getFold) && textOf(getFold.children[0]).trim() === en['get.ask'] && gets(cl).length === 3 && gets(cl).every(inFold),
    'connect your AI: with an app found, "Get it" is not folded under "' + en['get.ask'] + '"');
  ok(!/test/i.test(all(cl)) && !find(cl.dom, (n) => n.tagName === 'SELECT' && !/s-langpick/.test(n.getAttribute('class') || '')).length, 'connect your AI: still offers a waiting test');
  button(cl, en['cl.add']).click(); await cl.advance(300);
  ok(all(cl).includes(en['cl.reopen'].replace('{app}', 'Claude Desktop')) && all(cl).includes(en['cl.reopen_why'].replace('{app}', 'Claude Desktop')), 'connect your AI: after Add it does not say to close the app completely and open it again');
  ok(all(cl).includes(en['cl.reopen_projects']), 'connect your AI: after Add on Claude Desktop it does not say that a Claude project or Claude Code needs only a new chat or thread');
  const note = find(cl.dom, (n) => (n.getAttribute('class') || '') === 's-reopen')[0];
  ok(note && cl.dom.document.activeElement === note, 'connect your AI: the focus does not go to what to do next after Add');
  ok(note && /claude_desktop_config\.halyard-backup\.json/.test(textOf(note)) && !/%APPDATA%/.test(textOf(note)), 'connect your AI: the kept copy is not named by its file name alone');
  ok(next(cl) && textOf(next(cl)).trim() === en['act.continue'], 'connect your AI: Continue is not plain Continue');
  // no app found: where to get a desktop app is the main content: why (a website cannot reach a program here), three rows
  // in this order with one short line and one "Get it" each; the settings to paste are open
  const none = runRoute('#screen=setup&step=client&state=no_clients&fresh'); runs.push(none);
  await none.settle(100);
  const nt = all(none), getRows = find(none.dom, (n) => n.tagName === 'LI' && n.parentNode && /s-apps/.test(n.parentNode.getAttribute('class') || ''));
  ok(nt.includes(en['get.none']) && nt.includes(en['get.ask']) && nt.includes(en['get.why']) && nt.includes(en['get.after']), 'connect your AI: with no app found, it does not say why and what to do');
  ok(getRows.map((li) => textOf(li.children[1].children[0])).join() === 'Claude Desktop,ChatGPT,Antigravity',
    'connect your AI: the three rows are not Claude Desktop, ChatGPT, Antigravity: ' + getRows.map(textOf).join(' | '));
  ok(nt.includes(en['get.claude']) && nt.includes(en['get.chatgpt']) && nt.includes(en['get.antigravity']), 'connect your AI: a row lacks its short line');
  ok(gets(none).length === 3 && gets(none).every((b) => !inFold(b) && textOf(b).trim() === en['get.button'] && /Claude Desktop|ChatGPT|Antigravity/.test(b.getAttribute('aria-label') || '')),
    'connect your AI: with no app found, the three "Get it" buttons are not in the main view, each named for its app');
  ok(!isOpen(foldOf(none, 'other')) && !foldOf(none, 'get') && !/Not found on this computer/.test(textOf(foldOf(none, 'where').children[0])), 'connect your AI: with no app found, technical settings are open, the list of names is repeated, or "Get it" is folded');
  // each "Get it" names only its id; the page holds no address; the demo opens nothing and notes the id
  none.ctx.HYDemoOpened = [];
  for (const b of gets(none)) { b.click(); await none.advance(50); }
  ok(none.ctx.HYDemoOpened.join() === 'claude-desktop,chatgpt,antigravity', 'connect your AI: "Get it" asked for ' + none.ctx.HYDemoOpened.join());
  ok(nt.length && all(none).includes(en['get.opened'].replace('{app}', 'Antigravity')), 'connect your AI: after "Get it" it does not say the page opened in the browser');
  // the list looks again by itself: an app installed while the step is open appears with Add Halyard, without going back;
  // the folds keep how the person left them; the focus, on a "Get it" that is now folded away, goes to the new Add Halyard
  const ins = runRoute('#screen=setup&step=client&state=installs&fresh'); runs.push(ins);
  await ins.settle(100);
  ok(!find(ins.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['cl.add']).length && gets(ins).length === 3, 'self-refresh: the demo starts with an app found');
  foldOf(ins, 'where').setAttribute('open', '');
  gets(ins)[0].focus();
  const liveText = () => textOf(find(ins.dom, (n) => n.getAttribute('aria-live') === 'polite' && n.getAttribute('aria-atomic') === 'true')[0] || { textContent: '' });
  await ins.advance(3100);
  ok(!find(ins.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['cl.add']).length, 'self-refresh: the app appeared before it was installed');
  await ins.advance(3100);
  const addNow = find(ins.dom, (n) => n.tagName === 'BUTTON' && n.getAttribute('id') === 'cl-claude-desktop')[0];
  ok(addNow && textOf(addNow).trim() === en['cl.add'] && !inFold(addNow) && h1(ins) === en['cl.title'], 'self-refresh: Claude Desktop did not appear with Add Halyard by itself');
  ok(gets(ins).length === 3 && gets(ins).every(inFold) && !isOpen(foldOf(ins, 'get')), 'self-refresh: "Get it" is not folded once an app is found');
  ok(isOpen(foldOf(ins, 'where')) && !isOpen(foldOf(ins, 'other')), 'self-refresh: a fold the person had open closed when the list redrew');
  ok(ins.dom.document.activeElement === addNow, 'self-refresh: the focus was lost instead of going to the new Add Halyard');
  await ins.advance(50);
  ok(liveText() === en['cl.appeared'].replace('{app}', 'Claude Desktop'), 'self-refresh: the new app is not announced: ' + liveText());
  // it keeps looking, and a redraw with nothing new keeps the focus where it is
  addNow.click(); await ins.advance(300);
  const reopen = find(ins.dom, (n) => (n.getAttribute('class') || '') === 's-reopen')[0];
  ok(reopen && all(ins).includes(en['cl.reopen'].replace('{app}', 'Claude Desktop')), 'self-refresh: Add on the app that appeared does not lead to the reopen note');
  await ins.advance(6500);
  ok(find(ins.dom, (n) => (n.getAttribute('class') || '') === 's-reopen').length === 1 && ins.dom.document.activeElement && ins.dom.document.activeElement.getAttribute('id') === 'cl-claude-desktop-now',
    'self-refresh: a quiet look lost the reopen note or the focus');
  // Settings, Connections: the same rows when no app is found, folded when one is
  const sn = runRoute('#screen=settings&state=no_clients'); runs.push(sn);
  await sn.settle(100);
  ok(gets(sn).length === 3 && !foldOf(sn, 'get') && gets(sn).every((b) => !inFold(b)) && all(sn).includes(en['get.why']), 'settings: with no app found, Connections does not show where to get one');
  const sf = runRoute('#screen=settings'); runs.push(sf);
  await sf.settle(100);
  ok(foldOf(sf, 'get') && gets(sf).length === 3 && gets(sf).every(inFold), 'settings: with an app found, "Get it" is not folded');
  // Settings: the same list, the same sentence after Add
  const set = runRoute('#screen=settings'); runs.push(set);
  await set.settle(100);
  button(set, en['cl.add']).click(); await set.advance(300);
  ok(['Visual Studio Code', 'Antigravity'].some((a) => all(set).includes(en['cl.reopen'].replace('{app}', a))), 'settings: after Add it does not say to close the app and open it again');
  // Claude Code and a Claude project's threads load Halyard in a new session or thread: nothing to quit
  const ccSet = runRoute('#screen=settings&state=claude_code'); runs.push(ccSet);
  await ccSet.settle(100);
  const ccAdd = find(ccSet.dom, (n) => n.getAttribute && n.getAttribute('id') === 'cl-claude-code')[0];
  if (ccAdd) { ccAdd.click(); await ccSet.advance(300); }
  ok(ccAdd && all(ccSet).includes(en['cl.reopen_code']) && !all(ccSet).includes(en['cl.reopen'].replace('{app}', 'Claude Code')), 'settings: after Add on Claude Code it says to quit it instead of a new session or thread');

  // the end: what is connected, the sentence to try with Copy, what goes on in the background, one button to Home
  const d = runRoute('#screen=setup&step=done'); runs.push(d);
  await d.settle(100);
  const dt = all(d);
  ok(dt.includes(en['d.linked'].replace('{device}', 'Halyard (Windows)')) && dt.includes('Claude Desktop') && /Your AI can read 4 chats/.test(dt), 'done: does not say what is connected');
  ok(dt.includes(en['d.ask']) && dt.includes(en['d.try_lead']) && button(d, en['act.copy']), 'done: no sentence to try with a Copy button');
  ok(/new chat or thread/.test(en['d.try_lead']) && /quit your AI app completely/.test(en['d.try_lead']), 'done: does not say that a project or Claude Code needs a new chat or thread and a normal chat the app reopened');
  ok(dt.includes(en['d.background']) && dt.includes(en['d.autostart_on']), 'done: does not say what goes on in the background');
  const dbtn = find(d.dom, (n) => n.tagName === 'BUTTON' && /s-btn$/.test(n.getAttribute('class') || ''));
  ok(dbtn.length === 1 && textOf(dbtn[0]).trim() === en['d.open'] && !button(d, en['act.back']), 'done: not one button to Home');
  dbtn[0].click(); await d.advance(300);
  ok(h1(d).startsWith('3 messages need you'), 'done: Open Halyard does not go Home');
  // the Copy button's note sits at the top in the first run (Continue is at the bottom), at the bottom elsewhere
  const cp = runRoute('#screen=setup&step=done'); runs.push(cp);
  await cp.settle(100);
  button(cp, en['act.copy']).click(); await cp.advance(50);
  const toastEl = find(cp.dom, (n) => String(n.getAttribute('class') || '').split(' ').includes('s-toast'))[0];
  ok(toastEl && toastEl.getAttribute('class').split(' ').includes('s-top') && /\.s-toast\.s-top\s*\{[^}]*top:\s*24px[^}]*bottom:\s*auto/.test(read('halyard.css')), 'done: the Copy note is not moved off Continue');
  // Home: whether an AI app has read anything yet, and the sentence to ask until one has
  const hn = runRoute('#screen=home&data=empty'); runs.push(hn);
  await hn.settle(100);
  ok(all(hn).includes(en['home.ai_none'].replace('{ask}', en['d.ask'])) && button(hn, en['act.copy']), 'home: no line that no AI app has read anything yet, with the sentence');
  const hu = runRoute('#screen=home'); runs.push(hu);
  await hu.settle(100);
  ok(/Working: Claude Desktop and Claude Code read your chats\. The first time was/.test(all(hu)) && button(hu, en['home.ai_see']), 'home: the first read by an AI app is not shown');

  // the keyboard: the chat list is one Tab stop, the arrow keys move inside it, nothing has a positive tabindex
  const k = runRoute('#screen=setup&step=chats&fresh'); runs.push(k);
  await k.settle(100);
  const rows = () => find(k.dom, (n) => n.getAttribute('role') === 'switch');
  ok(rows().filter((n) => n.getAttribute('tabindex') === '0').length === 1 && rows()[0].getAttribute('tabindex') === '0', 'keyboard: the chat list is not one Tab stop');
  rows()[0].dispatch('keydown', { key: 'ArrowDown' });
  ok(k.dom.document.activeElement === rows()[1] && rows()[1].getAttribute('tabindex') === '0' && rows()[0].getAttribute('tabindex') === '-1', 'keyboard: ArrowDown does not move to the next chat');
  rows()[1].dispatch('keydown', { key: 'End' });
  ok(k.dom.document.activeElement === rows()[rows().length - 1], 'keyboard: End does not move to the last chat');
  rows()[rows().length - 1].dispatch('keydown', { key: 'Home' });
  ok(k.dom.document.activeElement === rows()[0], 'keyboard: Home does not move to the first chat');
  const tabs = find(k.dom, (n) => Number(n.getAttribute('tabindex')) > 0);
  ok(tabs.length === 0, 'keyboard: an element has a positive tabindex');
  const keyText = find(k.dom, (n) => n.getAttribute('id') === 'chats-keys')[0];
  ok(keyText && find(k.dom, (n) => n.getAttribute('aria-describedby') === 'chats-keys').length === 1, 'keyboard: the list does not say how the keys work');
  // the end bar: Back, then Continue, after the step's own controls
  const end = find(k.dom, (n) => (n.getAttribute('class') || '') === 'end')[0];
  ok(end && end.children.map(textOf).map((s) => s.trim()).join(' | ') === en['act.back'] + ' | ' + en['c.none'], 'keyboard: the end bar is not Back, then Continue');
  ok(runs.every((x) => x.errors.length === 0), 'first run threw: ' + runs.flatMap((x) => x.errors).slice(0, 3).join(' | '));
}

// ---------------------------------------------------------------- 8 names in confirmations and the AI client's name: boxes, never raw or stripped
async function hostileNames() {
  const HIDDEN_RAW = /[\u0000-\u0008\u000B-\u001F\u007F-\u009F\u00AD\u061C\u200B-\u200F\u2028\u2029\u202A-\u202E\u2060-\u2069\uFEFF]/;
  const boxesIn = (dom, el) => { const out = []; dom.walk(el, (n) => { if (n.nodeType === 1 && n.getAttribute('class') === 's-cc') out.push(textOf(n)); }); return out; };
  const rawIn = (dom, el) => { let n = 0; dom.walk(el, (x) => { if (x.nodeType === 3 && HIDDEN_RAW.test(x.data)) n++; }); return n; };

  // the "let your AI read more chats" confirmation
  const r = runRoute('#screen=chats&data=hostile');
  await r.settle(100);
  const hostile = find(r.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-checked') === 'false' && boxesIn(r.dom, n).length);
  ok(hostile.length === 4, 'hostile names: expected 4 hostile chats to switch on, found ' + hostile.length);
  hostile.forEach((s) => s.click());
  find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === 'Save')[0].click();
  await r.advance(100);
  const dlg = find(r.dom, (n) => n.tagName === 'DIALOG' && n.open)[0];
  ok(dlg, 'hostile names: Save did not open the confirmation');
  if (dlg) {
    const b = boxesIn(r.dom, dlg);
    for (const code of ['U+200B', 'U+202E', 'U+2066', 'U+00AD', 'U+0000']) ok(b.includes(code), 'hostile names: the confirmation does not show ' + code + ' as a box (boxes: ' + b.join(' ') + ')');
    ok(rawIn(r.dom, dlg) === 0, 'hostile names: hidden characters reach the confirmation raw');
    ok(/Line one ⏎ Line two/.test(textOf(dlg)), 'hostile names: a line break in a name is not shown as ⏎ in the confirmation');
  }

  // the AI client's own name on Home, in the approval header and in the setup test read
  const client = async (hash, act, where) => {
    const x = runRoute(hash);
    await x.settle(100);
    if (act) { await act(x); }
    const p = find(x.dom, (n) => n.tagName === 'P' && textOf(n).includes('Demo assistant')).pop();
    ok(p && boxesIn(x.dom, p).includes('U+202E') && boxesIn(x.dom, p).includes('U+00AD'), 'hostile client name ' + where + ': not shown with boxes');
    ok(p && rawIn(x.dom, p) === 0, 'hostile client name ' + where + ': hidden characters reach the screen raw');
    ok(x.errors.length === 0, 'hostile client name ' + where + ' threw: ' + x.errors.join(' | '));
  };
  // on Home the last line naming it is the AI-app row ("Working: ... read your chats")
  await client('#screen=home&data=hostile', null, 'on Home');
  await client('#screen=approval&id=d1&data=hostile', null, 'in the approval header');
  // HY.plain, the helper for text-only places (an <option>): hidden characters as [U+XXXX], emoji joiners left alone,
  // line breaks as a return sign
  const tr = runRoute('#screen=home');
  await tr.settle(100);
  const plain = tr.ctx.HY.plain;
  const hostileName = 'Eve' + String.fromCodePoint(0x202E) + 'fdp.exe' + String.fromCodePoint(0x200B) + String.fromCodePoint(0xAD) + String.fromCodePoint(0) + 'x' + String.fromCodePoint(10) + 'y';
  const pv = plain(hostileName);
  ok(pv === 'Eve[U+202E]fdp.exe[U+200B][U+00AD][U+0000]x ⏎ y', 'HY.plain: ' + JSON.stringify(pv));
  ok(!HIDDEN_RAW.test(pv), 'HY.plain leaves a hidden character raw');
  const family = String.fromCodePoint(0x1F468, 0x200D, 0x1F469, 0x200D, 0x1F467);
  ok(plain(family) === family, 'HY.plain flags a joiner inside an emoji');
  ok(tr.errors.length === 0, 'HY.plain run threw: ' + tr.errors.join(' | '));
  ok(r.errors.length === 0, 'hostile names threw: ' + r.errors.join(' | '));
}

// ---------------------------------------------------------------- 9 private reading and the read-mark line
async function privateReading() {
  const text = (r) => { const w = []; r.dom.walk(r.dom.document.documentElement, (n) => { if (n.nodeType === 3) w.push(n.data); }); return w.join(' '); };
  const a = runRoute('#screen=approval&id=d1');
  await a.settle(100);
  ok(/2 unread messages in this chat/.test(text(a)), 'private: the approval does not say it marks 2 unread messages read');
  const m = runRoute('#screen=approval&id=d3&data=many');
  await m.settle(100);
  ok(/newest 1000 of 1500 unread messages; the 500 older ones stay unread/.test(text(m)), 'private: a capped count does not say the older ones stay unread');
  ok(m.errors.length === 0, 'private: capped draft threw');
  const b = runRoute('#screen=approval&id=d2');
  await b.settle(100);
  ok(!/unread message/.test(text(b)), 'private: a draft with nothing unread shows a read-mark line');
  // switching off asks for one confirmation first; Cancel changes nothing
  const s = runRoute('#screen=settings');
  await s.settle(100);
  ok(text(s).includes('On. Your AI'), 'private: settings do not say private reading is on by default');
  // the switch (a button with role switch, named Private reading): on, and a press asks before it switches off
  const off = () => find(s.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-label') === en['set.private'])[0];
  ok(off() && off().getAttribute('aria-checked') === 'true', 'private: the Private reading switch is missing or not on');
  off().click();
  await s.advance(10);
  let dlg = find(s.dom, (n) => n.tagName === 'DIALOG' && n.open)[0];
  ok(dlg && textOf(dlg).includes(en['confirm.private_off']), 'private: switching off did not ask for a confirmation that says what it means');
  find(s.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === 'Cancel')[0].click();
  await s.advance(500);
  ok(text(s).includes('On. Your AI'), 'private: Cancel switched private reading off');
  off().click();
  await s.advance(10);
  dlg = find(s.dom, (n) => n.tagName === 'DIALOG' && n.open)[0];
  ok(text(s).includes('On. Your AI'), 'private: switched off before the confirmation');
  // the dialog's own button: Settings has other Switch off buttons (start at sign-in)
  const inDialog = (n) => { for (let p = n; p; p = p.parentNode) if (p === dlg) return true; return false; };
  const yes = find(s.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['act.switch_off'] && inDialog(n))[0];
  ok(yes, 'private: the confirmation has no Switch off button');
  if (yes) yes.click();
  await s.advance(800);
  ok(text(s).includes('Off. Messages your AI') && off().getAttribute('aria-checked') === 'false', 'private: not off after the confirmation');
  ok(s.dom.document.activeElement === off(), 'private: the focus did not stay on the switch');
  // switching on asks for nothing
  const v = runRoute('#screen=settings&state=reading_visible');
  await v.settle(100);
  find(v.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-label') === en['set.private'] && n.getAttribute('aria-checked') === 'false')[0].click();
  await v.advance(50);
  ok(!find(v.dom, (n) => n.tagName === 'DIALOG' && n.open).length, 'private: switching on asked for a confirmation');
  ok(text(v).includes('On. Your AI'), 'private: not on again');
  ok(a.errors.length + b.errors.length + s.errors.length + v.errors.length === 0, 'private threw');
}

// ---------------------------------------------------------------- 10 one hidden-character rule
// The app's rule must flag exactly the code points of tools/hidden-ranges.txt, which the Go tests generate from
// internal/draft.HiddenRune (tab and line feed excepted: the app keeps them where it shows line breaks).
function hiddenTable() {
  const k = runRoute('#screen=home');
  const count = k.ctx.HY.hiddenCount, want = new Set();
  for (const line of read('tools/hidden-ranges.txt').split(/\r?\n/)) {
    const m = /^([0-9A-F]+)-([0-9A-F]+)$/.exec(line.trim());
    if (m) for (let c = parseInt(m[1], 16); c <= parseInt(m[2], 16); c++) want.add(c);
  }
  ok(want.size > 1000, 'hidden table: tools/hidden-ranges.txt is missing or empty');
  const diff = [];
  for (let c = 0; c <= 0x10FFFF; c++) {
    if (c >= 0xD800 && c <= 0xDFFF) continue;                      // surrogates are not characters
    const app = count(String.fromCodePoint(c)) === 1, go = want.has(c) && c !== 0x09 && c !== 0x0A;
    if (app !== go) diff.push('U+' + c.toString(16).toUpperCase().padStart(4, '0') + (app ? ' only in the app' : ' only in Go'));
  }
  ok(diff.length === 0, 'hidden table: the app and HiddenRune differ at ' + diff.length + ' code points: ' + diff.slice(0, 12).join(', '));
  // the cases internal/draft's tests also run: text people write shows no box, hidden text does
  const cases = JSON.parse(fs.readFileSync(path.resolve(UI, '..', '..', 'internal', 'draft', 'testdata', 'shown.json'), 'utf8')).cases;
  ok(cases.length >= 30, 'hidden cases: internal/draft/testdata/shown.json is missing cases');
  for (const c of cases) {
    const s = c.text.replace(/\{([0-9A-F]{4,6})\}/g, (m, h) => String.fromCodePoint(parseInt(h, 16)));
    ok(count(s) === c.boxes, 'hidden cases: ' + c.what + ' shows ' + count(s) + ' boxes, want ' + c.boxes);
    ok(k.ctx.HY.manyJoiners(s) === !!c.many, 'hidden cases: ' + c.what + ': many joiners ' + k.ctx.HY.manyJoiners(s) + ', want ' + !!c.many);
  }
  // Go takes the emoji properties of the rule from this engine
  const et = require('./emoji-table.js');
  ok(fs.readFileSync(et.OUT, 'utf8').replace(/\r\n/g, '\n') === et.source(), 'internal/draft/emoji_table.go is not what node app/ui/tools/emoji-table.js writes');
}

// ---------------------------------------------------------------- 12 the states around the core
// Start at sign-in is the last setup step, on by default; nothing claims it while it is off. Locked and banned
// accounts are never told to link again. A broken config.json names its place. Send says what went out and to whom.
async function aroundTheCore() {
  const all = (r) => { const w = []; r.dom.walk(r.dom.document.documentElement, (n) => { if (n.nodeType === 3) w.push(n.data); }); return w.join(' '); };
  const h1 = (r) => find(r.dom, (n) => n.tagName === 'H1').map(textOf)[0];
  const button = (r, label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  const runs = [];
  const open = async (hash) => { const r = runRoute(hash); runs.push(r); await r.settle(100); return r; };

  // the last setup step: the switch starts on; Continue switches start at sign-in on and the end says so
  const st = await open('#screen=setup&step=start&fresh');
  const sw = find(st.dom, (n) => n.getAttribute('role') === 'switch')[0];
  ok(h1(st) === en['as.title'] && sw && sw.getAttribute('aria-checked') === 'true', 'start step: not shown, or the switch is not on by default');
  button(st, en['act.continue']).click(); await st.advance(300);
  ok(h1(st) === en['d.title'] && all(st).includes(en['d.autostart_on']), 'start step: Continue did not switch it on and say so at the end');
  // switched off there: nothing is registered and the end says it does not start by itself
  const off = await open('#screen=setup&step=start&fresh');
  find(off.dom, (n) => n.getAttribute('role') === 'switch')[0].click();
  button(off, en['act.continue']).click(); await off.advance(300);
  ok(all(off).includes(en['d.autostart_off']) && !all(off).includes(en['d.autostart_on']), 'start step: switched off, but the end claims it starts by itself');
  // a refused task is said, and the step does not move on as if it worked
  const fails = await open('#screen=setup&step=start&state=autostart_fails&fresh');
  button(fails, en['act.continue']).click(); await fails.advance(300);
  ok(h1(fails) === en['as.title'] && all(fails).includes(en['as.failed']), 'start step: a refused task was not said');
  button(fails, en['act.continue']).click(); await fails.advance(300);
  ok(h1(fails) === en['d.title'] && all(fails).includes(en['d.autostart_off']), 'start step: after a refusal the end does not say it is off');

  // "not running" never claims start at sign-in while it is off
  const on = await open('#state=stopped'), down = await open('#state=stopped_autostart_off'), unk = await open('#state=stopped_autostart_unknown');
  ok(all(on).includes(en['f.stopped.more_on']), 'stopped: start at sign-in on, but the text does not say so');
  ok(all(down).includes(en['f.stopped.more_off']) && !all(down).includes(en['f.stopped.more_on']), 'stopped: claims start at sign-in while it is off');
  ok(!all(unk).includes(en['f.stopped.more_on']) && !all(unk).includes(en['f.stopped.more_off']), 'stopped: claims on or off while it is not known');
  // Home offers to switch it on; Settings switches it off and on without a dialog
  const home = await open('#screen=home&state=autostart_off');
  ok(all(home).includes(en['home.autostart_off']) && button(home, en['act.switch_on']), 'home: start at sign-in off is not said, or has no Switch on');
  button(home, en['act.switch_on']).click(); await home.advance(300);
  ok(all(home).includes(en['home.autostart_on']), 'home: Switch on did not switch it on');

  // locked and banned: no "Link again" anywhere, sending is off with the reason
  for (const state of ['locked', 'banned']) {
    for (const hash of ['#screen=home&state=' + state, '#screen=approvals&state=' + state, '#screen=approval&id=d1&state=' + state]) {
      const r = await open(hash);
      ok(!button(r, en['act.link_again']), hash + ': offers to link again');
      ok(all(r).includes(en['send.off.' + state]) || hash.includes('approval&'), hash + ': does not say why sending is off');
    }
  }
  const ap = await open('#screen=approval&id=d1&state=banned');
  ok(all(ap).includes(en['send.off.banned']), 'approval: a banned account does not say why Send is off');
  // a passkey request and a blocked account at linking have their own texts; blocked offers no Try again
  const pk = await open('#screen=setup&step=link&state=passkey'), bl = await open('#screen=setup&step=link&state=blocked');
  ok(all(pk).includes(en['pf.passkey.body']), 'link: the passkey failure has no own text');
  ok(all(bl).includes(en['pf.blocked.body']) && !button(bl, en['act.try_again']), 'link: a blocked account is offered Try again');

  // config.json: the banner names the line, the column, the file and the mistake, on every screen of the frame
  for (const screen of ['home', 'chats', 'settings']) {
    const c = await open('#screen=' + screen + '&state=config_broken');
    ok(all(c).includes(en['cfg.title']) && /line 3, column 3/.test(all(c)) && /config\.json/.test(all(c)) && /time_zone/.test(all(c)), screen + ': the config banner does not name its place');
  }
  ok(!all(await open('#screen=home')).includes(en['cfg.title']), 'home: config banner shown for a good file');

  // after Send the page says it was sent, to whom, and shows what went out
  const sent = await open('#screen=approval&id=d1&state=sent');
  ok(/To\s+Ada Example\s*\.\s*What was sent is below/.test(all(sent)) && all(sent).includes('the book club meets on Thursday'), 'sent: the outcome does not say to whom and what went out');
  const press = await open('#screen=approval&id=d1&state=sending');
  await press.advance(2000);
  await back(press, 'd1', '&state=sending');
  ok(all(press).includes('Sent at') && /To Ada Example/.test(all(press)), 'sent: a press in the window does not end on what was sent and to whom');

  // the Send card switch: switching it on asks once, switching it off does not; a daemon without it says so. Approval in
  // the chat is on by default, so the off and none texts are the ones that also name Claude's question
  const cardSw = (r) => find(r.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-label') === en['set.card'])[0];
  const card = await open('#screen=settings&state=card_off');
  ok(cardSw(card) && cardSw(card).getAttribute('aria-checked') === 'false' && all(card).includes(en['set.card.off_chat']), 'card: switched off is not shown as off');
  cardSw(card).click(); await card.advance(10);
  const dlg = find(card.dom, (n) => n.tagName === 'DIALOG' && n.open)[0];
  ok(dlg && textOf(dlg).includes(en['confirm.card_on']), 'card: showing the card did not ask for a confirmation');
  if (dlg) { button(card, en['act.show_card']).click(); await card.advance(500); }
  ok(all(card).includes(en['set.card.on']) && cardSw(card).getAttribute('aria-checked') === 'true', 'card: not on after the confirmation');
  ok(card.dom.document.activeElement === cardSw(card), 'card: the focus did not stay on the switch');
  cardSw(card).click(); await card.advance(500);
  ok(!find(card.dom, (n) => n.tagName === 'DIALOG' && n.open).length && all(card).includes(en['set.card.off_chat']) && cardSw(card).getAttribute('aria-checked') === 'false', 'card: hiding asked for a confirmation or did not hide');
  const na = await open('#screen=settings&state=no_card');
  ok(all(na).includes(en['set.card.na_chat']) && !cardSw(na), 'card: a daemon without the card is not said, or still has a switch');
  // a switch that could not be read is not "no card in this version", and claims neither on nor off
  const unreadRun = await open('#screen=settings&state=card_unreadable'), unread = all(unreadRun);
  ok(unread.includes(en['set.card.unreadable']) && ![en['set.card.na'], en['set.card.na_chat'], en['set.card.on'], en['set.card.off'], en['set.card.off_chat']].some((s) => unread.includes(s)) && !cardSw(unreadRun), 'card: an unreadable switch is shown as no card, on or off');
  // never switched: on only in the checked AI apps. With Claude Desktop checked (the daemon's list) the switch is on and
  // the setting says it is on there; with none checked yet it is off; both say the rule
  const dflt = await open('#screen=settings'), unchosen = all(dflt);
  ok(unchosen.replace(/\s+/g, ' ').replace(/ ,/g, ',').includes(en['set.card.on_in'].replace('{apps}', 'Claude Desktop')) && unchosen.includes(en['set.card.rule']) &&
    cardSw(dflt) && cardSw(dflt).getAttribute('aria-checked') === 'true' && !unchosen.includes(en['set.card.na']), 'card: never chosen with Claude Desktop checked does not say it is on in Claude Desktop');
  const none = await open('#screen=settings&state=card_unchecked'), noneText = all(none);
  ok(noneText.includes(en['set.card.unchosen']) && cardSw(none) && cardSw(none).getAttribute('aria-checked') === 'false', 'card: never chosen with no app checked is not off');
  // switching the "on in Claude Desktop" card off is a choice and asks nothing
  cardSw(dflt).click(); await dflt.advance(500);
  ok(!find(dflt.dom, (n) => n.tagName === 'DIALOG' && n.open).length && all(dflt).includes(en['set.card.off_chat']), 'card: switching off the card that was on in the checked apps asked or did not switch');
  const cardOn = all(await open('#screen=settings&state=card_on'));
  ok(cardOn.includes(en['set.card.on']) && cardOn.includes(en['set.card.rule']), 'card: switched on is not said');
  // the row "Approve in the chat" stands among the other rows of its group, so it has their dividing line
  const byId = (r, id) => find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === id)[0];
  const icSet = await open('#screen=settings&state=inchat_on');
  ok(byId(icSet, 'set-inchat') && byId(icSet, 'set-codes') && byId(icSet, 'set-inchat').parentNode === byId(icSet, 'set-codes').parentNode,
    'inchat: the row is wrapped apart from the other rows and has no dividing line');
  // approval in the chat on: the texts about sending name Allow too, never "no way to send"
  const icHome = all(await open('#screen=home&state=inchat_on')), icAp = all(await open('#screen=approvals&state=inchat_on'));
  ok(icHome.includes(en['home.sending_on_chat']) && !icHome.includes(en['home.sending_on']) && icAp.includes(en['ap.list.lead_chat']) && !icAp.includes(en['ap.list.lead']),
    'inchat: with approval in the chat on, Home or Approvals still say the AI app has no way to send');
  // on by default (never switched); switched off it says so, and Home and Approvals no longer name Allow
  const icDefault = all(await open('#screen=settings')), icOff = all(await open('#screen=settings&state=inchat_off'));
  ok(icDefault.includes(en['inchat.on']) && !icDefault.includes(en['inchat.off']) && icOff.includes(en['inchat.off']) && !icOff.includes(en['inchat.on']),
    'inchat: never switched is not on, or switched off is not off');
  // a message scheduled after Claude's question: listed with its moment, never as "you allowed it"
  const icList = all(icSet);
  ok(icList.includes(en['inchat.list']) && icList.includes(en['inchat.st.scheduled']) && /Message to\s+Alex Example, \+15550101\s+for\s+\S/.test(icList),
    "inchat: a message scheduled after Claude's question is not listed with its time");
  // the AI's suggested moment fills Send later's picker in the window, named as the AI's suggestion; without one the
  // picker starts an hour ahead and names nothing
  const hhmm = (ms) => { const x = new Date(ms); return String(x.getHours()).padStart(2, '0') + ':' + String(x.getMinutes()).padStart(2, '0'); };
  const sugFirst = Math.ceil((Date.now() + 26 * 3600000) / 300000) * 300000;   // demo.js later_suggest (the next slot if a 5-minute step passes)
  const slSug = await open('#screen=approval&id=d1&state=later_suggest'); await slSug.advance(300);
  const slTime = byId(slSug, 'sl-time');
  ok(byId(slSug, 'sl-suggest') && all(slSug).includes(en['sl.suggest']) && slTime && [hhmm(sugFirst), hhmm(sugFirst + 300000)].includes(slTime.getAttribute('value')),
    "later: the AI's suggested time does not fill the window's picker, or is not named as a suggestion");
  // the press on a filled-in moment arms a second after it is shown, as on the card (review 098, m7)
  const slGo = (r) => byId(r, 'sl-go') && byId(r, 'sl-go').getAttribute('aria-disabled');
  const slGoEarly = slGo(slSug); await slSug.advance(1200);
  ok(slGoEarly === 'true' && slGo(slSug) === 'false', "later: Send later on the AI's filled-in time arms at once, or never (" + slGoEarly + ', ' + slGo(slSug) + ')');
  const slPlain = await open('#screen=approval&id=d1&state=later'); await slPlain.advance(300);
  ok(byId(slPlain, 'sl-day') && !byId(slPlain, 'sl-suggest') && !all(slPlain).includes(en['sl.suggest']), 'later: a draft without a suggestion names one');
  ok(slGo(slPlain) === 'false', 'later: Send later on a time Halyard proposed does not arm (' + slGo(slPlain) + ')');
  // the way before the press: a text an hour ahead is handed to WhatsApp (the computer can be off), a file goes by
  // Halyard's clock (the computer must be on); the press names the way shown
  const slHow = (r) => byId(r, 'sl-how') ? textOf(byId(r, 'sl-how')) : '';
  ok(slHow(slPlain).includes(en['sl.way.wa']) && slHow(slPlain).includes(en['sl.way.wa.more']) && !slHow(slPlain).includes(en['sl.on']),
    'later: a text to a person an hour ahead does not say that WhatsApp sends it with the computer off');
  const slFile = await open('#screen=approval&id=d2&state=later'); await slFile.advance(300);
  ok(slHow(slFile).includes(en['sl.on']) && !slHow(slFile).includes(en['sl.way.wa']), "later: a file does not say that the computer must be on (Halyard's clock)");
  // after the press: the list says which way each takes, what each way means, and offers Halyard's clock only for one
  // WhatsApp refused
  const slList = await open('#screen=approvals&state=scheduled'), slAll = all(slList);
  ok([en['sl.list.lead_wa'], en['sl.list.wa'], en['sl.list.clock'], en['sl.way.wa.name'], en['sl.way.clock.name'], en['sl.why.wa_refused']].every((s) => slAll.includes(s)),
    'later: the list does not name both ways and what they mean');
  ok(byId(slList, 'sl-clock-s5') && !byId(slList, 'sl-clock-s3') && !byId(slList, 'sl-clock-s1'), "later: Use Halyard's clock is not offered only for one WhatsApp refused");
  ok(byId(slList, 'sl-row-s1').getAttribute('data-way') === 'whatsapp' && byId(slList, 'sl-row-s2').getAttribute('data-way') === 'clock', 'later: a row does not carry its way');
  // Cancel of one WhatsApp still holds and does not give back: said on its row that it still goes out; nothing else moves
  const slKept = await open('#screen=approvals&state=scheduled_kept'), keptRow = byId(slKept, 'sl-row-s1');
  byId(slKept, 'sl-cancel-s1').click(); await slKept.advance(300);
  ok(byId(slKept, 'sl-row-s1') === keptRow && textOf(keptRow).includes(en['why.kept_offline']) && byId(slKept, 'sl-row-s2'),
    'later: a Cancel WhatsApp did not take back is not said on its row as still going out, or the list changed');
  // while taking back is not proven (the daemon's takeBackProven): Send now on one WhatsApp holds is refused on its
  // row, and nothing moves
  const slHeld = await open('#screen=approvals&state=scheduled'), heldRow = byId(slHeld, 'sl-row-s1');
  byId(slHeld, 'sl-now-s1').click(); await slHeld.advance(50);
  const inOpenDialog = (n) => { for (let p = n; p; p = p.parentNode) if (p.tagName === 'DIALOG' && p.open) return true; return false; };
  const heldYes = find(slHeld.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['act.send_now'] && inOpenDialog(n))[0];
  if (heldYes) { heldYes.click(); await slHeld.advance(300); }
  ok(heldYes && byId(slHeld, 'sl-row-s1') === heldRow && textOf(heldRow).includes(en['why.send_now_held']),
    'later: Send now on one WhatsApp holds is not refused on its row while taking back is not proven');
  const icOffHome = all(await open('#screen=home&state=inchat_off'));
  ok(icOffHome.includes(en['home.sending_on']) && !icOffHome.includes(en['home.sending_on_chat']), 'inchat: switched off, Home still names Allow');
  // sending without asking: off by default; switching it on shows the risk once, with Cancel focused and a button that
  // names the act; on, Home says so calmly with Switch off, and Home, Approvals and Settings list what was sent that way;
  // every text that says nothing is sent without a press is followed by the exception; open to every chat, no switch
  const naSw = (r) => find(r.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-label') === en['noask.set'])[0];
  const naSet = await open('#screen=settings');
  ok(naSw(naSet) && naSw(naSet).getAttribute('aria-checked') === 'false' && all(naSet).includes(en['noask.off']) && !all(naSet).includes(en['noask.except']),
    'noask: not off by default, or the exception is said while it is off');
  naSw(naSet).click(); await naSet.advance(10);
  const naDlg = find(naSet.dom, (n) => n.tagName === 'DIALOG' && n.open)[0];
  ok(naDlg && textOf(naDlg).includes(en['noask.confirm']) && naSet.dom.document.activeElement && textOf(naSet.dom.document.activeElement).trim() === en['act.cancel'] &&
    textOf(naDlg).includes(en['noask.yes']) && !!button(naSet, en['noask.yes']) && naSet.dom.document.activeElement !== button(naSet, en['noask.yes']), 'noask: switching on did not show the risk, or Send without asking has the focus');
  if (naDlg) { button(naSet, en['act.cancel']).click(); await naSet.advance(300); }
  ok(naSw(naSet).getAttribute('aria-checked') === 'false', 'noask: Cancel switched it on');
  naSw(naSet).click(); await naSet.advance(10);
  if (find(naSet.dom, (n) => n.tagName === 'DIALOG' && n.open)[0]) { button(naSet, en['noask.yes']).click(); await naSet.advance(500); }
  ok(naSw(naSet).getAttribute('aria-checked') === 'true' && all(naSet).includes(en['noask.on']) && all(naSet).includes(en['noask.except']), 'noask: not on after the press, or the exception is not said');
  naSw(naSet).click(); await naSet.advance(500);
  ok(!find(naSet.dom, (n) => n.tagName === 'DIALOG' && n.open).length && naSw(naSet).getAttribute('aria-checked') === 'false', 'noask: switching off asked or did not switch off');
  const naOn = await open('#screen=settings&state=noask_on'), naHome = await open('#screen=home&state=noask_on'), naAp = await open('#screen=approvals&state=noask_on');
  ok(all(naOn).includes(en['noask.on']) && all(naOn).includes(en['noask.l.sent']) && all(naOn).includes('Alex Example, +15550101') && all(naOn).includes(en['inchat.on'] + ' ' + en['noask.except']),
    'noask: Settings does not list what was sent, or approval in the chat does not say the exception');
  ok(all(naHome).includes(en['noask.home']) && button(naHome, en['act.switch_off']) && all(naHome).includes(en['noask.list']) && all(naHome).includes('Hiking Club (group, 8 members)') &&
    all(naHome).includes(en['home.sending_on_chat'] + ' ' + en['noask.except']), 'noask: Home lacks the calm line, Switch off, the list or the exception');
  ok(all(naAp).includes(en['ap.list.lead_chat'] + ' ' + en['noask.except']) && all(naAp).includes(en['noask.l.sent']) && button(naAp, en['act.switch_off']),
    'noask: Approvals lacks the exception, the list or Switch off');
  button(naHome, en['act.switch_off']).click(); await naHome.advance(500);
  ok(!all(naHome).includes(en['noask.home']) && !find(naHome.dom, (n) => n.tagName === 'DIALOG' && n.open).length, 'noask: Switch off on Home asked or did not switch off');
  const naHomeOff = all(await open('#screen=home'));
  ok(!naHomeOff.includes(en['noask.home']) && !naHomeOff.includes(en['noask.except']), 'noask: Home says it is on while it is off');
  const naAll = await open('#screen=settings&state=noask_all_chats');
  ok(!naSw(naAll) && all(naAll).includes(en['noask.blocked.all_chats']), 'noask: reading open to every chat still has the switch, or does not say why');
  // switched off by Halyard itself: Settings says why in one sentence; on, or never switched, it says nothing of the kind
  const naSelf = await open('#screen=settings&state=noask_self_off');
  const selfOffSaid = (r) => ['not_paired', 'account', 'inchat_off', 'all_chats', 'list'].filter((k) => all(r).includes(en['noask.self_off.' + k]));
  ok(selfOffSaid(naSelf).join() === 'account' && naSw(naSelf) && naSw(naSelf).getAttribute('aria-checked') === 'false',
    'noask: Settings does not say why Halyard switched it off by itself, or has no switch to switch it on again');
  ok(!selfOffSaid(naOn).length && !selfOffSaid(naAll).length, 'noask: a reason for switching off by itself is shown while it was not');
  const cardSrc = await dflt.ctx.HYDemo({}).card();
  ok(cardSrc.on === false && cardSrc.chosen === false && Array.isArray(cardSrc.checked) && !('enabled' in cardSrc) && !('default' in cardSrc),
    'card: the demo source does not use the window\'s card fields on, chosen and checked');

  // outside the first run a note (here: Copy) stays at the bottom; the first run's is checked in firstRun()
  const homeToast = await open('#screen=settings');
  const copyS = button(homeToast, en['act.copy']);
  if (copyS) { copyS.click(); await homeToast.advance(50); }
  const t2 = find(homeToast.dom, (n) => String(n.getAttribute('class') || '').split(' ').includes('s-toast'))[0];
  ok(copyS && t2 && !t2.getAttribute('class').split(' ').includes('s-top'), 'settings: the toast left its place at the bottom');
  // the window says what leaves the computer, and that an archive opens only here for now
  ok(all(await open('#screen=setup&step=welcome')).includes(en['ai.provider']), 'welcome: does not say what reaches the AI provider');
  ok(all(await open('#screen=setup&step=chats&fresh')).includes(en['ai.provider']), 'setup chats: does not say what reaches the AI provider');
  const set = await open('#screen=settings');
  ok(all(set).includes(en['set.about.move']) && all(set).includes(en['ai.provider']), 'settings: archive-on-this-PC or provider line missing');
  ok(!/safe/i.test(en['w.p.risk'] + en['w.accept']), 'welcome: the risk text says safe');
  const clients = await open('#screen=settings');
  ok(all(clients).includes(en['cl.note.antigravity']) && all(clients).includes(en['cl.note.gemini_cli']), 'settings: Antigravity and Gemini CLI do not say what each is for');
  ok(runs.every((r) => r.errors.length === 0), 'around the core threw: ' + runs.flatMap((r) => r.errors).slice(0, 3).join(' | '));
}

// ---------------------------------------------------------------- 12b the first open of the window
// Seen on 30 Dec on a clean Windows: a person who had just installed Halyard first saw "Halyard is not running". Now the
// window starts a background program that is simply not there (stopped, no reason), once per opening and the same way
// as Start Halyard, with "Halyard is starting" meanwhile and never a flash of "not running"; the first run follows. A
// start that fails keeps "not running" with what happened and its button, and is not repeated; a program that stops
// while the window is open is not started again; a state with a reason is never started by itself.
async function firstOpen() {
  const runs = [], h1 = (r) => find(r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '';
  const button = (r, label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  // open: the window opened at hash with the program down as `down` (null: the demo's own state) until a start ends
  // with result(); t.drawn holds the title of every screen the window drew, t.calls counts the starts
  // unlinked: a fresh install (never linked, first run not done); t.pairs counts the starts of linking
  const open = (hash, down, result, unlinked) => {
    const t = { calls: 0, pairs: 0, drawn: [], up: !down, down: down || 'stopped', end: () => {}, hear: new Set() };
    const r = runRoute(hash, { demo: (d) => {
      const state = d.state, watch = d.watch, pairStart = d.pairStart;
      const fresh = (s) => unlinked ? { ...s, setup: { done: false }, link: { ...s.link, state: 'not_linked' } } : s;
      return Object.assign(d, {
        watch: (f) => { t.hear.add(f); return watch.call(d, f); },
        state: async () => { const s = fresh(await state.call(d)); return t.up ? s : { ...s, daemon: { ...s.daemon, state: t.down } }; },
        pairStart: (...a) => { t.pairs++; return pairStart.apply(d, a); },
        startDaemon: () => { t.calls++; return new Promise((res) => { t.end = () => { const x = result(); if (x.ok) t.up = true; t.hear.forEach((f) => f({ type: 'state' })); res(x); }; }); },
      });
    } });
    const app = r.dom.app, put = app.replaceChildren;
    app.replaceChildren = (...kids) => { put.apply(app, kids); t.drawn.push(h1(r)); };
    runs.push(r);
    return { r, t };
  };
  const OK = () => ({ ok: true }), FAILS = () => ({ ok: false, error: 'stopped', reason: 'stopped' });
  const notRunning = en['f.stopped.title'], starting = en['f.starting.title'];

  // the first open after the install: starting, then the first run (what Halyard is and the risk note)
  const a = open('#fresh', 'stopped', OK);
  await a.r.settle(100);
  ok(a.t.calls === 1 && h1(a.r) === starting, 'first open: the window did not start the program once with "Halyard is starting": ' + a.t.calls + ' starts, ' + h1(a.r));
  a.t.end(); await a.r.advance(500);
  ok(h1(a.r) === en['w.title'], 'first open: the first run does not follow the start: ' + h1(a.r));
  ok(!a.t.drawn.includes(notRunning) && a.t.calls === 1, 'first open: "not running" was shown, or the program was started again: ' + a.t.drawn.join(' > '));

  // a fresh install as the real program answers it (never linked, first run not done), opened by hand or at the setup
  // card's link page: the first real screen is what Halyard is and the risk note, and linking (the first connection to
  // WhatsApp) starts only after its box is ticked and Continue pressed
  for (const hash of ['', '#screen=setup&step=link']) {
    const f = open(hash, 'stopped', OK, true);
    await f.r.settle(100);
    f.t.end(); await f.r.advance(500);
    ok(h1(f.r) === en['w.title'] && f.t.pairs === 0 && !f.t.drawn.includes(notRunning), (hash || 'plain open') + ': a fresh install does not open at what Halyard is, or starts linking first: ' + h1(f.r) + ', ' + f.t.pairs + ' links');
    const box = find(f.r.dom, (n) => n.tagName === 'INPUT' && n.getAttribute('type') === 'checkbox')[0];
    if (!box) continue;
    box.checked = true; box.dispatch('change');
    button(f.r, en['act.continue']).click(); await f.r.advance(300);
    ok(h1(f.r) === en['l.title'] && f.t.pairs === 1, (hash || 'plain open') + ': after the risk note Continue does not lead to linking: ' + h1(f.r) + ', ' + f.t.pairs + ' links');
  }

  // a start that fails: "not running", what happened, the button; no second start by itself, but the button still works
  const b = open('#fresh', 'stopped', FAILS);
  await b.r.settle(100);
  b.t.end(); await b.r.advance(500);
  ok(h1(b.r) === notRunning && textOf(b.r.dom.app).includes(en['f.res.stopped']) && button(b.r, en['f.start']), 'failed start: not "not running" with what happened and Start Halyard: ' + h1(b.r));
  b.t.hear.forEach((f) => f({ type: 'state' })); await b.r.advance(5000);
  ok(b.t.calls === 1, 'failed start: the window started the program again by itself: ' + b.t.calls + ' starts');
  button(b.r, en['f.start']).click(); await b.r.advance(100);
  ok(b.t.calls === 2, 'failed start: Start Halyard does not start it');

  // a window opened for another reason (a draft that waits, the setup card's button, the update in Settings) does the same
  for (const hash of ['#screen=approval&id=d1', '#screen=setup&step=welcome&fresh', '#screen=settings&state=update_new']) {
    const c = open(hash, 'stopped', OK);
    await c.r.settle(100);
    ok(c.t.calls === 1 && h1(c.r) === starting, hash + ': the window did not start the program once with "Halyard is starting"');
    c.t.end(); await c.r.advance(500);
    ok(!c.t.drawn.includes(notRunning) && c.t.calls === 1, hash + ': "not running" was shown, or the program was started again');
  }

  // the program stops while the window is open: today's screen, no start by itself
  const d = open('#screen=home', null, OK);
  await d.r.settle(100);
  d.t.up = false; d.t.hear.forEach((f) => f({ type: 'state' })); await d.r.advance(500);
  ok(h1(d.r) === notRunning && d.t.calls === 0, 'stopped later: not "not running", or the window started the program by itself: ' + h1(d.r) + ', ' + d.t.calls + ' starts');

  // a state with a reason keeps its screen and its button, and is never started by itself
  for (const s of ['starting', 'restarting', 'not_answering', 'pipe_taken', 'keychain', 'key_missing', 'version']) {
    const e = open('#fresh', s, OK);
    await e.r.advance(3000);
    ok(e.t.calls === 0 && h1(e.r) === en['f.' + s + '.title'], s + ': the window started the program by itself, or left its screen: ' + e.t.calls + ' starts, ' + h1(e.r));
  }
  for (const hash of ['#screen=home&state=locked', '#screen=home&state=config_broken', '#screen=setup&step=link&state=blocked']) {
    const e = open(hash, null, OK);
    await e.r.advance(3000);
    ok(e.t.calls === 0, hash + ': the window started the program by itself');
  }
  ok(runs.every((r) => r.errors.length === 0), 'first open threw: ' + runs.flatMap((r) => r.errors).slice(0, 3).join(' | '));
}

// ---------------------------------------------------------------- 13 what only a layout engine can answer (a real headless browser)
// tools/browser.js drives a Chromium-family browser without packages. None on this computer: the section says so and is
// skipped (not failed), so the other checks still run anywhere. Seen on 26 Dec with a real account: hundreds of chats
// pushed Continue far below the window; this measures that it stays in view.
// Speed: a screen opened again is drawn at once from the last known answers and drawn again when an answer changed;
// what follows a press is drawn only from fresh answers; polls wait while the window is hidden.
/** What happens while the window is open shows by itself, and nothing the person is doing is thrown away. */
async function liveScreens() {
  const r = runRoute('#screen=home');
  let link = 'connecting', extra = 0, dead = false, last = 1; const hear = new Set();
  const real = r.ctx.HYDemo;
  r.ctx.HYDemo = (o) => {
    const d = real(o), state = d.state, drafts = d.drafts, watch = d.watch;
    return Object.assign(d, {
      watch: (f) => { hear.add(f); const off = watch.call(d, f); return () => { hear.delete(f); off(); }; },
      state: async () => {
        const s = await state.call(d);
        if (dead) return { ...s, daemon: { ...s.daemon, state: 'stopped' } };
        return { ...s, link: { ...s.link, state: link, last_message_at: last }, pending: s.pending + extra };
      },
      drafts: async (...a) => { const l = await drafts.apply(d, a); return extra ? [{ ...l.find((x) => x.state === 'pending'), id: 'dnew', text: 'A new one just now' }, ...l] : l; },
    });
  };
  const emit = async (type) => { for (const f of [...hear]) f({ type }); await r.advance(400); };
  const conn = () => textOf(find(r.dom, (n) => (n.getAttribute('class') || '').split(' ')[0] === 's-conn')[0]);
  const app = r.dom.app;
  r.ctx.location.hash = '#screen=home&data=normal'; await r.advance(100);
  ok(conn().includes(en['link.connecting']), 'live: Home does not start as connecting: ' + conn());
  link = 'connected'; await emit('state');
  ok(conn().includes(en['link.connected']), 'live: Home still says ' + conn() + ' after the connection stood');
  let view = app.childNodes[0];
  last = 99; await emit('state');
  ok(app.childNodes[0] === view, 'live: Home is drawn again though only the time of the last message changed');
  extra = 1; await emit('draft.new');
  ok(textOf(app).includes('A new one just now'), 'live: a new draft does not show on Home by itself');
  r.ctx.location.hash = '#screen=approvals&data=normal'; await r.advance(100);
  extra = 0; await emit('draft.outcome');
  ok(!textOf(app).includes('A new one just now'), 'live: the list of drafts keeps a draft that is gone');
  for (const s of ['chats', 'settings', 'reads', 'approval&id=d1']) {
    link = 'connecting'; extra = 0;
    r.ctx.location.hash = '#screen=' + s + '&data=normal'; await r.advance(100);
    view = app.childNodes[0]; link = 'connected'; extra = 1; await emit('state');
    ok(app.childNodes[0] === view, 'live: ' + s + ' is drawn again by an event (what the person was doing is lost)');
    ok(conn().includes(en['link.connected']), 'live: ' + s + ' still says ' + conn());
  }
  extra = 0; r.ctx.location.hash = '#screen=home&data=normal'; await r.advance(100);
  dead = true; r.ctx.location.hash = '#screen=approvals&data=normal'; await r.advance(100);
  view = app.childNodes[0]; dead = false; await emit('state');
  ok(app.childNodes[0] !== view && conn().includes(en['link.connected']), 'live: the "not running" page stays after the program started');
}
// review-4 m1, m2, m3: a redraw by an event never falls between the two halves of a press (pointer or keyboard, also a
// press that began while the screen's answers were on their way); after it the focus is back on the same button; the
// one-draft screen is not drawn again when its draft ended elsewhere, but says so and switches Send off.
async function pressScreens() {
  const r = runRoute('#screen=home');
  // ended: what the list says about one draft ({hide: true}: the list no longer holds it); added: drafts the list holds
  // besides the demo's; byId: what opening a draft by its id answers (null: no longer here), as the real shell answers
  let link = 'connected', pressDuring = false, ended = null, added = []; const hear = new Set(), byId = new Map();
  const real = r.ctx.HYDemo;
  r.ctx.HYDemo = (o) => {
    const d = real(o), state = d.state, drafts = d.drafts, draft = d.draft, watch = d.watch;
    return Object.assign(d, {
      watch: (f) => { hear.add(f); const off = watch.call(d, f); return () => { hear.delete(f); off(); }; },
      state: async () => {
        const s = await state.call(d);
        if (pressDuring) { pressDuring = false; r.fire('pointerdown'); }
        return { ...s, link: { ...s.link, state: link } };
      },
      drafts: async (...a) => {
        const l = await drafts.apply(d, a);
        const m = ended ? l.filter((x) => !(ended.hide && x.id === ended.id)).map((x) => x.id === ended.id ? { ...x, ...ended } : x) : l;
        return m.concat(added.map((x) => ({ ...x })));
      },
      draft: async (id) => byId.has(id) ? (byId.get(id) && { ...byId.get(id) }) : draft.call(d, id),
    });
  };
  const emit = async (type, id) => { for (const f of [...hear]) f({ type, id }); await r.advance(400); };
  const app = r.dom.app, act = () => r.dom.document.activeElement;
  r.ctx.location.hash = '#screen=home&data=normal'; await r.advance(100);
  // m2: focus on a button of Home stays on that button when Home is drawn again
  const review = find(r.dom, (n) => n.tagName === 'BUTTON' && /^review-/.test(n.getAttribute('id') || ''))[0];
  ok(!!review, 'press: the Review button on Home has no id');
  const tabs = find(r.dom, (n) => n.tagName === 'BUTTON' && /^nav-/.test(n.getAttribute('id') || ''));
  ok(tabs.length === 5, 'press: the tabs have no ids (' + tabs.length + ')');
  for (const id of [review && review.getAttribute('id'), 'nav-chats', 'home-reading']) {
    const b = find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === id)[0];
    ok(!!b, 'press: no button ' + id + ' on Home');
    if (!b) continue;
    b.focus();
    let view = app.childNodes[0];
    link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state');
    ok(app.childNodes[0] !== view, 'press: Home was not drawn again after the connection changed');
    ok(act() && act() !== b && act().getAttribute('id') === id && findIn(app, act()), 'press: after Home was drawn again the focus is not on the new ' + id + ' but on ' + (act() && act().getAttribute('id')) + ' (same element: ' + (act() === b) + ', in the page: ' + findIn(app, act()) + ')');
  }
  // m1: while a pointer or a key is down no redraw comes; it comes once the press ended
  for (const [down, upType, extra] of [['pointerdown', 'pointerup', {}], ['keydown', 'keyup', { key: ' ' }], ['keydown', 'keyup', { key: 'Enter' }]]) {
    const view = app.childNodes[0];
    r.fire(down, extra);
    link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state'); await r.advance(1000);
    ok(app.childNodes[0] === view, 'press: Home was drawn again while ' + down + ' ' + (extra.key || '') + ' was held');
    r.fire(upType, extra); await r.advance(1000);
    ok(app.childNodes[0] !== view, 'press: Home was not drawn again after the ' + down + ' ended');
  }
  // review-5 m1: a click on one button moves the focus away from another; that button's blur, which the capture
  // listener hears too, does not end the press; only the window's own blur (another program came to the front) does
  {
    const view = app.childNodes[0], other = find(r.dom, (n) => n.tagName === 'BUTTON')[0];
    r.fire('pointerdown'); r.fire('blur', { target: other });
    link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state'); await r.advance(1000);
    ok(app.childNodes[0] === view, 'press: Home was drawn again while a click moved the focus from one button to another');
    r.fire('pointerup'); await r.advance(1000);
    ok(app.childNodes[0] !== view, 'press: Home was not drawn again after the click that moved the focus ended');
    const then = app.childNodes[0];
    r.fire('pointerdown'); r.fire('blur');
    link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state'); await r.advance(1000);
    ok(app.childNodes[0] !== then, 'press: a press still held the redraw back after the window itself lost the focus');
  }
  // a press that began while the state was being asked: the redraw waits for its end
  {
    const view = app.childNodes[0];
    pressDuring = true; link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state'); await r.advance(1000);
    ok(app.childNodes[0] === view, 'press: Home was drawn again though a press began while its answers were on their way');
    r.fire('pointerup'); await r.advance(1000);
    ok(app.childNodes[0] !== view, 'press: Home was not drawn again after that press ended');
  }
  // the list of drafts: its open buttons have ids and keep the focus
  r.ctx.location.hash = '#screen=approvals&data=normal'; await r.advance(100);
  const open = find(r.dom, (n) => n.tagName === 'BUTTON' && /^open-/.test(n.getAttribute('id') || ''))[0];
  ok(!!open, 'press: the list of drafts has no ids on its buttons');
  if (open) {
    const id = open.getAttribute('id');
    open.focus(); link = link === 'connected' ? 'phone_offline' : 'connected'; await emit('state');
    ok(act() && act() !== open && act().getAttribute('id') === id, 'press: after the list was drawn again the focus is not on ' + id);
  }
  // m3: the one-draft screen when its draft was sent on the card
  link = 'connected';
  r.ctx.location.hash = '#screen=approval&id=d1&data=normal'; await r.advance(3000);
  const view = app.childNodes[0];
  const send = () => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n) === en['act.send'])[0];
  ok(send() && !find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === 'ap-ended').length, 'press: the draft screen shows an ended notice at once');
  ended = { id: 'd1', state: 'sent', outcome_at: Date.now() }; await emit('draft.outcome', 'd1');
  const notice = find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === 'ap-ended')[0];
  ok(app.childNodes[0] === view, 'press: the draft screen was drawn again when its draft ended elsewhere');
  ok(notice && textOf(notice).includes(en['out.sent.body']) && notice.getAttribute('role') === 'status', 'press: no notice says the draft was sent elsewhere: ' + (notice && textOf(notice)));
  ok(send() && send().getAttribute('aria-disabled') === 'true', 'press: Send is still on after the draft ended elsewhere');
  ended = null;

  // review-5 M1: as the real shell answers. Its list says "untold" while the daemon has not said how a draft ended
  // (or no longer holds it); the screen then asks the draft itself, and it never says that nothing was sent unless
  // that is what the daemon recorded (declined, removed).
  const noticeNow = () => find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === 'ap-ended')[0];
  const d1 = await r.ctx.HYDemo({ data: 'normal' }).draft('d1');
  const fresh = async () => {
    r.ctx.location.hash = '#screen=home&data=normal'; await r.advance(100);
    r.ctx.location.hash = '#screen=approval&id=d1&data=normal'; await r.advance(3000);
  };
  for (const [name, listed, opened, want] of [
    ['sent on the card', { state: 'untold' }, { state: 'sent' }, 'out.sent.body'],
    ['pressed on the card, still sending', { state: 'untold' }, { state: 'elsewhere' }, 'out.elsewhere.body'],
    ['declined on the card', { state: 'untold' }, { state: 'declined' }, 'out.declined.body'],
    ['replaced by the AI', { state: 'replaced' }, undefined, 'out.replaced.body'],
    ['expired', { state: 'expired' }, undefined, 'out.expired.body'],
    ['removed at a restart', { state: 'gone' }, undefined, 'out.gone.body'],
    ['a send whose end is not known', { state: 'unknown' }, undefined, 'out.unknown.body'],
    ['the daemon cannot say', { state: 'untold' }, { state: 'untold' }, 'out.untold.body'],
    ['not listed and gone by id', { hide: true }, null, 'out.untold.body'],
  ]) {
    await fresh();
    ended = { id: 'd1', outcome_at: Date.now(), ...listed };
    if (opened !== undefined) byId.set('d1', opened && { ...d1, ...opened, outcome_at: Date.now() });
    await emit('draft.outcome', 'd1');
    const n = noticeNow(), said = n ? textOf(n) : '';
    ok(said.includes(en[want]), 'press: ' + name + ': the notice does not say ' + want + ': ' + said);
    ok(!['out.sent.body', 'out.elsewhere.body', 'out.untold.body', 'out.unknown.body'].includes(want) || !/Nothing was sent/.test(said), 'press: ' + name + ': the notice says nothing was sent: ' + said);
    ok(send() && send().getAttribute('aria-disabled') === 'true', 'press: ' + name + ': Send is still on');
    ended = null; byId.clear();
  }
  // the list holds no outcome while the draft itself still waits: no notice
  await fresh();
  ended = { id: 'd1', hide: true }; await emit('draft.outcome', 'd1');
  ok(!noticeNow(), 'press: a notice for a draft that still waits');
  ended = null;

  // review-5 l4: changed on its card, then the screen shows the newer revision: the notice about the old one goes
  await fresh();
  const d1c = { ...d1, id: 'd1c', hash: 'c'.repeat(64), revision: 2, replaces: 'd1', edited: true, edited_by: 'card', text: 'The card changed this text.', shown_text: 'The card changed this text.' };
  ended = { id: 'd1', hide: true }; added = [d1c]; byId.set('d1c', d1c);
  await emit('draft.outcome', 'd1');
  ok(noticeNow() && textOf(noticeNow()).includes(en['ap.ended.changed']), 'press: no notice that the draft was changed on its card');
  await r.advance(2500);
  const note = find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === 'ap-hint')[0];
  ok(!noticeNow() && note && !textOf(note).includes(en['ap.ended.changed']), 'press: the changed-on-the-card notice stays over the newer revision the screen shows');
  ended = null; added = []; byId.clear();
}
// review-5 l4: the draft is sent on its card while the window is keeping the person's typing. The end is heard during
// the save, the save then finds the draft ended: the notice says how, the typing stays in the field, and the screen is
// not drawn again (the screen's own look at the end and the one held back from the save must not undo each other).
// Coming to the front (docs/APP_SHELL.md, front.*): the window's switch for opening at drafts the AI app cannot show,
// the list beside an open draft that follows new drafts without touching the draft, and the next draft after Send or
// Not now, never while the person presses.
async function frontScreens() {
  const all = (r) => textOf(r.dom.document.documentElement);
  const sw = (r) => find(r.dom, (n) => n.getAttribute('role') === 'switch' && n.getAttribute('aria-label') === en['front.set'])[0];
  // the switch: on by default, no question either way, the focus stays on it, a refused change says so
  const s = runRoute('#screen=settings'); await s.settle(200);
  ok(sw(s) && sw(s).getAttribute('aria-checked') === 'true' && all(s).includes(en['front.set.on']), 'front: the switch is not shown on by default');
  sw(s).click(); await s.advance(300);
  ok(!find(s.dom, (n) => n.tagName === 'DIALOG' && n.open).length, 'front: switching off asked a question');
  ok(sw(s).getAttribute('aria-checked') === 'false' && all(s).includes(en['front.set.off']) && s.dom.document.activeElement === sw(s), 'front: not off after a press, or the focus left the switch');
  ok(all(s).includes(en['front.said.off']), 'front: switching off was not announced');
  sw(s).click(); await s.advance(300);
  ok(sw(s).getAttribute('aria-checked') === 'true' && all(s).includes(en['front.set.on']), 'front: not on again after a second press');
  const off = runRoute('#screen=settings&state=front_off'); await off.settle(200);
  ok(sw(off) && sw(off).getAttribute('aria-checked') === 'false', 'front: switched off is not shown as off');
  const fails = runRoute('#screen=settings&state=front_fails'); await fails.settle(200);
  sw(fails).click(); await fails.advance(300);
  ok(sw(fails).getAttribute('aria-checked') === 'true' && all(fails).includes(en['front.failed']), 'front: a refused change is shown as done or not said');
  // a source without the setting (another window): no row at all
  const none = runRoute('#screen=settings');
  const realDemo = none.ctx.HYDemo;
  none.ctx.HYDemo = (o) => { const d = realDemo(o); delete d.front; delete d.setFront; return d; };
  none.ctx.location.hash = '#screen=settings&data=normal'; await none.advance(200);
  ok(!sw(none) && !all(none).includes(en['front.set']), 'front: a window without the setting shows a switch');
  for (const e of [s, off, fails, none]) ok(e.errors.length === 0, 'front threw: ' + e.errors.slice(0, 2).join(' | '));

  // the draft screen with drafts that arrive while it is open (added), and only one waiting draft (alone)
  const make = (hash) => {
    const r = runRoute('#screen=home');
    const box = { added: [], alone: false, hear: new Set() };
    const real = r.ctx.HYDemo;
    r.ctx.HYDemo = (o) => {
      const d = real(o), drafts = d.drafts, watch = d.watch;
      return Object.assign(d, {
        watch: (f) => { box.hear.add(f); const stop = watch.call(d, f); return () => { box.hear.delete(f); stop(); }; },
        drafts: async (...a) => {
          const l = await drafts.apply(d, a);
          return (box.alone ? l.filter((x) => x.id === 'd1' || x.state !== 'pending') : l).concat(box.added.map((x) => ({ ...x })));
        },
      });
    };
    r.ctx.location.hash = hash;
    return { r, box, emit: async (type, id) => { for (const f of [...box.hear]) f({ type, id }); await r.advance(400); } };
  };
  const seeAll = async (r) => {
    const b = find(r.dom, (n) => n.tagName === 'DIV' && (n.getAttribute('class') || '').includes('s-msgbox'))[0];
    b.scrollHeight = 10; b.clientHeight = 10; b.scrollTop = 0; b.dispatch('scroll');
    await r.advance(1100);
  };
  const button = (r, label) => find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === label)[0];
  const rowOf = (r, id) => find(r.dom, (n) => n.getAttribute('id') === 'also-' + id)[0];

  // a new draft while the person types in the open one: listed beside it; the draft, the field and the focus stay
  const t = make('#screen=approval&id=d1&data=normal'); await t.r.advance(200); await seeAll(t.r);
  button(t.r, en['ap.edit']).click(); await t.r.advance(50);
  const field = find(t.r.dom, (n) => n.tagName === 'TEXTAREA')[0];
  field.value = 'Typing right now.'; field.dispatch('input');
  const like = find(t.r.dom, (n) => /^also-/.test(n.getAttribute('id') || ''))[0];
  ok(!!like, 'front: the other waiting drafts have no rows with ids beside the open one');
  const sample = { id: 'd9', state: 'pending', to: { kind: 'person', name: 'Ola Newcomer', number: '+1 555 0177', name_source: 'contact' }, text: 'A new draft.', created_at: Date.now(), expires_at: Date.now() + 3600000 };
  t.box.added.push(sample);
  await t.emit('draft.new', 'd9');
  ok(!!rowOf(t.r, 'd9') && all(t.r).includes('Ola Newcomer'), 'front: a draft that arrived is not listed beside the open one');
  ok(/id=d1(&|$)/.test(t.r.ctx.location.hash) && t.r.dom.document.activeElement === field && field.value === 'Typing right now.' && find(t.r.dom, (n) => n.tagName === 'TEXTAREA')[0] === field,
    'front: a draft that arrived moved the screen, the text field or the focus');
  // the focus on a row of the list goes back to the same row when the list changes
  rowOf(t.r, 'd9').focus();
  t.box.added.push({ ...sample, id: 'd8', to: { ...sample.to, name: 'Pat Later' } });
  await t.emit('draft.new', 'd8');
  ok(rowOf(t.r, 'd8') && t.r.dom.document.activeElement === rowOf(t.r, 'd9'), 'front: the focus did not stay on its row of the list');
  ok(t.r.errors.length === 0, 'front (list) threw: ' + t.r.errors.slice(0, 2).join(' | '));

  // Send while the pointer is still down (the press is held): no jump, the outcome shows as before
  const p = make('#screen=approval&id=d1&data=normal'); await p.r.advance(200); await seeAll(p.r);
  p.r.fire('pointerdown');
  button(p.r, 'Send').click(); await p.r.advance(600);
  ok(/id=d1(&|$)/.test(p.r.ctx.location.hash) && /^Sent at/.test(find(p.r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '') && !told(p.r),
    'front: the next draft opened while the person was pressing');
  p.r.fire('pointerup'); await p.r.advance(50);
  // the only waiting draft: after Send the outcome shows as before, no line about a next one
  const o = make('#screen=approval&id=d1&data=normal'); o.box.alone = true; await o.r.advance(200); await seeAll(o.r);
  button(o.r, 'Send').click(); await o.r.advance(600);
  ok(/^Sent at/.test(find(o.r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '') && !told(o.r), 'front: with no other draft waiting, Send does not end on its outcome');
  // Not now with others waiting: the next one opens (the first in the list), with the line about the one set aside
  const n = make('#screen=approval&id=d1&data=normal'); await n.r.advance(200);
  button(n.r, en['act.not_now']).click(); await n.r.advance(400);
  ok(told(n.r).includes(en['front.next.declined'].replace('{name}', 'Ada Example')) && !/id=d1(&|$)/.test(n.r.ctx.location.hash), 'front: Not now did not open the next draft');
  for (const e of [p.r, o.r, n.r]) ok(e.errors.length === 0, 'front (next) threw: ' + e.errors.slice(0, 2).join(' | '));
}

async function endedDuringSave() {
  const r = runRoute('#screen=home');
  let sent = false, release = null, edits = 0; const hear = new Set();
  const real = r.ctx.HYDemo;
  r.ctx.HYDemo = (o) => {
    const d = real(o), drafts = d.drafts, watch = d.watch;
    return Object.assign(d, {
      watch: (f) => { hear.add(f); const off = watch.call(d, f); return () => { hear.delete(f); off(); }; },
      drafts: async (...a) => { const l = await drafts.apply(d, a); return sent ? l.map((x) => x.id === 'd1' ? { ...x, state: 'sent', outcome_at: Date.now() } : x) : l; },
      edit: () => { edits++; return new Promise((res) => { release = () => res({ ok: false, error: 'not_pending', reason: 'used' }); }); },
    });
  };
  r.ctx.location.hash = '#screen=approval&id=d1&data=normal'; await r.advance(100);
  const b = find(r.dom, (n) => n.tagName === 'DIV' && (n.getAttribute('class') || '').includes('s-msgbox'))[0];
  b.scrollHeight = 10; b.clientHeight = 10; b.scrollTop = 0; b.dispatch('scroll');
  await r.advance(1100);
  const edit = find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n).trim() === en['ap.edit'])[0];
  ok(!!edit, 'ended during save: no Edit button');
  if (!edit) return;
  edit.click(); await r.advance(10);
  const area = () => find(r.dom, (n) => n.tagName === 'TEXTAREA')[0];
  const typed = 'Typed while the card sent it.';
  area().value = typed; area().dispatch('input');
  await r.advance(800);                                       // the pause: the typing is being kept now
  ok(edits === 1 && !!release, 'ended during save: the typing was not being kept (' + edits + ')');
  sent = true;
  for (const f of [...hear]) f({ type: 'draft.outcome', id: 'd1' });
  await r.advance(400);                                       // heard while saving: held back
  if (release) release();
  await r.advance(1500);
  const notice = find(r.dom, (n) => n.getAttribute && n.getAttribute('id') === 'ap-ended')[0];
  const h1 = find(r.dom, (n) => n.tagName === 'H1').map(textOf)[0] || '';
  ok(area() && area().value === typed, 'ended during save: the typing is lost (field ' + (area() ? 'kept' : 'gone') + ', page title ' + h1 + ')');
  ok(notice && textOf(notice).includes(en['out.sent.body']), 'ended during save: no notice that the draft was sent: ' + (notice ? textOf(notice) : 'none'));
  const send = find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n) === en['act.send'])[0];
  ok(send && send.getAttribute('aria-disabled') === 'true', 'ended during save: Send is still on');
}
function findIn(root, el) { for (let n = el; n; n = n.parentNode) if (n === root) return true; return false; }
async function quickScreens() {
  const r = runRoute('#screen=home');
  let messages = 111111, statsCalls = 0, historyCalls = 0, draftCalls = 0, hold = false, down = false;
  const held = [], release = () => held.splice(0).forEach((f) => f());
  // a held answer: the page waits for it (the fake clock cannot run while a draw waits, so no settle() meanwhile)
  const spin = async () => { for (let i = 0; i < 30; i++) await new Promise((res) => setImmediate(res)); };
  const real = r.ctx.HYDemo;
  r.ctx.HYDemo = (o) => {
    const d = real(o), stats = d.stats, state = d.state, draft = d.draft;
    return Object.assign(d, {
      state: async () => { if (down) throw new Error('the daemon does not answer'); return state.call(d); },
      draft: async (...a) => { draftCalls++; return draft.apply(d, a); },
      stats: async () => { statsCalls++; const v = Object.assign(await stats.call(d), { messages }); if (hold) await new Promise((res) => held.push(res)); return v; },
      history: async () => { historyCalls++; return { state: 'loading', pct: 10, messages: 5, chats: 1, oldest_at: null }; },
    });
  };
  r.ctx.location.hash = '#screen=home&data=normal';
  await r.advance(100);
  const app = r.dom.app, text = () => textOf(app), stats = () => !!find(r.dom, (n) => n.getAttribute('id') === 'h-stats')[0];
  ok(stats() && text().includes('111,111'), 'quick: Home does not show the messages');
  r.ctx.location.hash = '#screen=chats&data=normal';
  await r.advance(100);
  messages = 222222; hold = true;
  const calls = statsCalls;
  r.ctx.location.hash = '#screen=home&data=normal';
  await r.advance(0);
  ok(stats() && text().includes('111,111'), 'quick: Home opened again waits for its answers instead of drawing the last known ones at once');
  ok(statsCalls === calls + 1, 'quick: Home opened again does not ask for its answers again behind the screen (' + (statsCalls - calls) + ' calls)');
  release(); await spin(); await r.advance(0);
  ok(text().includes('222,222') && !text().includes('111,111'), 'quick: Home is not drawn again when an answer changed');
  // a press: the next screen waits for fresh answers, never the remembered ones
  const pauseBtn = find(r.dom, (n) => n.tagName === 'BUTTON' && textOf(n) === en['act.pause'])[0];
  ok(!!pauseBtn, 'quick: no Pause button on Home');
  if (pauseBtn) {
    const before = app.childNodes[0];
    pauseBtn.click();
    await spin();
    ok(app.childNodes[0] === before, 'quick: after a press the screen was drawn from remembered answers');
    hold = false; release(); await spin(); await r.advance(0);
    ok(app.childNodes[0] !== before && text().includes(en['home.paused']), 'quick: after a press the screen is not drawn again');
  }
  hold = false;
  // the tab's mark moves at once on a press
  const tabs = find(r.dom, (n) => n.tagName === 'BUTTON' && n.parentNode && (n.parentNode.getAttribute('class') || '') === 's-nav');
  if (tabs.length > 2) { tabs[2].click(); ok(tabs[2].getAttribute('aria-current') === 'page' && tabs.filter((b) => b.getAttribute('aria-current')).length === 1, 'quick: the pressed tab is not marked at once'); }
  else ok(false, 'quick: no tabs');
  await r.advance(100);
  // hidden: the polls wait, and ask again when the window is shown (Home polls the history while it loads)
  r.ctx.location.hash = '#screen=home&data=normal';
  await r.advance(100);
  const doc = r.dom.document, ls = [];
  doc.addEventListener = (type, f) => { if (type === 'visibilitychange') ls.push(f); };
  doc.removeEventListener = (type, f) => { const k = ls.indexOf(f); if (k >= 0) ls.splice(k, 1); };
  const h0 = historyCalls;
  await r.advance(3500);
  ok(historyCalls > h0, 'quick: Home does not poll the history while it loads');
  doc.hidden = true;
  await r.advance(3500);
  const h1 = historyCalls;
  await r.advance(10000);
  ok(historyCalls === h1, 'quick: a hidden window keeps asking (' + (historyCalls - h1) + ' calls in 10 s)');
  doc.hidden = false;
  ls.slice().forEach((f) => f({ type: 'visibilitychange' }));
  await r.advance(0);
  ok(historyCalls > h1, 'quick: the window shown again does not ask at once');
  // the state asked again behind a remembered screen fails: the remembered "running" does not stay up
  r.ctx.location.hash = '#screen=chats&data=normal';
  await r.advance(100);
  down = true;
  r.ctx.location.hash = '#screen=home&data=normal';
  await r.advance(100);
  ok(!stats(), 'quick: a remembered screen stays up after its fresh state failed');
  down = false;
  // a draft opened after Home: drawn once from the remembered state and not drawn again when nothing changed, although
  // opening the draft (a call that is not a read) forgets the remembered answers while it draws
  r.ctx.location.hash = '#screen=home&data=normal';
  await r.advance(100);
  const d0 = draftCalls;
  r.ctx.location.hash = '#screen=approval&id=d1&data=normal';
  await r.advance(100); await spin(); await r.advance(100);
  // each draw of the draft screen asks for the draft once: a second call is a second draw
  ok(draftCalls === d0 + 1, 'quick: a draft opened after Home is drawn ' + (draftCalls - d0) + ' times');
  ok(r.errors.length === 0, 'quick threw: ' + r.errors.join(' | '));
}

async function rendered() {
  const B = require('./browser.js'), exe = B.find();
  if (!exe) { console.log('SKIP rendered layout and keyboard checks: no Chromium, Chrome or Edge found (set HALYARD_BROWSER)'); return 0; }
  const page = await B.open(exe);
  let runs = 0;
  const box = (sel) => `(() => { const e = document.querySelector(${JSON.stringify(sel)}); if (!e) return null; const b = e.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, h: b.height, sh: e.scrollHeight, ch: e.clientHeight }; })()`;
  try {
    // the chat step with 800 chats: title, search, filter, the count and Continue in view; the list scrolls in its own box;
    // the page itself never scrolls. The smallest window (360 x 520), the usual one, and 150 % text size, in every language.
    for (const [w, h, zoom] of [[360, 520, 1], [1120, 780, 1], [1120, 780, 1.5], [1920, 1040, 1]]) for (const lang of LANGS) {
      await page.show('#screen=setup&step=chats&fresh&data=many&lang=' + lang, { width: w, height: h, zoom });
      runs++;
      const where = 'layout ' + w + 'x' + h + (zoom !== 1 ? ' at ' + zoom * 100 + ' %' : '') + ' [' + lang + ']';
      const m = await page.eval(`({ vh: innerHeight, doc: document.scrollingElement.scrollHeight, card: ${box('.s-first .card')}, h1: ${box('.s-first h1')},
        find: ${box('.s-find label')}, seg: ${box('.s-find .s-seg')}, list: ${box('.s-list')}, more: ${box('.s-picker .s-more')}, next: ${box('.s-first .end .s-btn')},
        rows: document.querySelectorAll('.s-list [role=switch]').length })`);
      const inView = (b) => b && b.top >= -0.5 && b.bottom <= m.vh + 0.5, inCard = (b) => b && m.card && b.top >= m.card.top - 0.5 && b.bottom <= m.card.bottom + 0.5;
      ok(m.rows === 200, where + ': ' + m.rows + ' chats drawn, expected 200 of 800');
      ok(m.doc <= m.vh + 1, where + ': the page scrolls (' + Math.round(m.doc) + ' px in a ' + m.vh + ' px window)');
      ok(inView(m.next), where + ': Continue is outside the window');
      for (const k of ['h1', 'find', 'seg', 'more']) ok(inView(m[k]) && inCard(m[k]), where + ': ' + { h1: 'the title', find: 'the search', seg: 'the filter', more: 'the count' }[k] + ' is not in view');
      ok(m.list && m.list.ch >= 96 && m.list.sh > m.list.ch + 100 && inCard(m.list), where + ': the list does not scroll in its own box (' + (m.list && Math.round(m.list.ch)) + ' px high)');
    }
    // every first-run step at the smallest window: Continue stays in view, the page does not scroll
    for (const step of ['welcome', 'link', 'client', 'start', 'done']) for (const lang of ['en', 'de']) {
      await page.show('#screen=setup&step=' + step + '&fresh&lang=' + lang, { width: 360, height: 520 });
      runs++;
      const m = await page.eval(`({ vh: innerHeight, doc: document.scrollingElement.scrollHeight, next: ${box('.s-first .end .s-btn')} })`);
      ok(m.next && m.next.bottom <= m.vh + 0.5 && m.doc <= m.vh + 1, 'layout 360x520 [' + lang + ']: the ' + step + ' step pushes Continue out of the window');
    }

    // the first page on a small laptop: the tick box Continue waits for is in sight without scrolling, and scrolled to the
    // end nothing stays hidden behind it
    for (const [w, h] of [[1518, 732], [1366, 650], [360, 600]]) for (const lang of LANGS) {
      await page.show('#screen=setup&step=welcome&fresh&lang=' + lang, { width: w, height: h });
      runs++;
      const where = 'layout ' + w + 'x' + h + ' [' + lang + ']: the first page', at = `({ card: ${box('.s-first .card')}, tick: ${box('.s-first .s-check')}, last: ${box('.s-first .s-points li:last-child')} })`;
      const m = await page.eval(at);
      ok(m.tick && m.tick.top >= m.card.top && m.tick.bottom <= m.card.bottom + 0.5, where + ' hides its tick box');
      await page.eval(`(() => { const c = document.querySelector('.s-first .card'); c.scrollTop = c.scrollHeight; })()`);
      const e = await page.eval(at);
      ok(e.last.bottom <= e.tick.top + 0.5 && e.last.bottom > e.card.top, where + ' keeps its last line behind the tick box');
    }

    // the text changed and Send pressed straight from the open field, quickly and slowly (the text is kept meanwhile): one
    // press sends exactly what the field held, never the old text, and is never lost
    for (const ms of [0, 150, 900]) {
      await page.show('#screen=approval&id=d1&lang=en', { width: 1120, height: 780, settle: 1500 });
      runs++;
      await page.eval(`(() => { document.querySelector('.s-msgbox').click(); return true; })()`);
      const open = await page.until(`!!document.querySelector('textarea.s-msgedit')`, 3000);
      ok(open, 'window edit: the field does not open');
      if (!open) continue;
      await page.eval(`(() => { const a = document.querySelector('textarea.s-msgedit'); a.focus(); a.setSelectionRange(a.value.length, a.value.length); document.execCommand('insertText', false, ' changed now'); return true; })()`);
      const typed = await page.eval(`document.querySelector('textarea.s-msgedit').value`);
      const at = await page.eval(`(() => { const b = [...document.querySelectorAll('.s-decide button')].find((x) => x.textContent.trim() === 'Send').getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 }; })()`);
      await page.hold(at.x, at.y, ms);
      await page.until(`(window.HYDemoSent || []).length > 0`, 4000);
      const sent = await page.eval(`window.HYDemoSent || []`);
      ok(/ changed now$/.test(typed) && sent.length === 1 && sent[0] === typed, 'window edit: Send held ' + ms + ' ms from the open field sent ' + JSON.stringify(sent) + ' for ' + JSON.stringify(typed));
    }

    // the same for Send later: one press keeps the changed text and opens the dialog
    for (const ms of [0, 150]) {
      await page.show('#screen=approval&id=d1&lang=en', { width: 1120, height: 780, settle: 1500 });
      runs++;
      await page.eval(`(() => { document.querySelector('.s-msgbox').click(); return true; })()`);
      await page.until(`!!document.querySelector('textarea.s-msgedit')`, 3000);
      await page.eval(`(() => { const a = document.querySelector('textarea.s-msgedit'); a.focus(); a.setSelectionRange(a.value.length, a.value.length); document.execCommand('insertText', false, ' changed now'); return true; })()`);
      const at = await page.eval(`(() => { const b = document.getElementById('send-later').getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 }; })()`);
      await page.hold(at.x, at.y, ms);
      ok(await page.until(`!!document.getElementById('sl-go')`, 4000) && (await page.eval(`!document.querySelector('textarea.s-msgedit') && / changed now/.test(document.querySelector('.s-msgbox').textContent)`)), 'window edit: Send later held ' + ms + ' ms from the open field did not open for the changed text');
    }

    // Connect your AI with no app found and with apps found, Settings with none: at the smallest, the usual and the
    // maximized window, in a long language and right to left: nothing wider than the window, every "Get it" (and every
    // Add Halyard) inside the window's width, Continue in view and the page itself not scrolling on the step
    const GETS = `[...document.querySelectorAll('button[id^="get-"], button[id^="cl-"]')].filter((b) => b.offsetParent).map((b) => { const r = b.getBoundingClientRect(); return { l: r.left, r: r.right, h: r.height }; })`;
    for (const [w, h] of [[360, 520], [1120, 780], [1920, 1040]]) for (const lang of ['en', 'de', 'ar']) for (const [name, hash] of [['connect none', '#screen=setup&step=client&state=no_clients&fresh'],
      ['connect found', '#screen=setup&step=client&fresh'], ['settings none', '#screen=settings&state=no_clients']]) {
      await page.show(hash + '&lang=' + lang, { width: w, height: h });
      runs++;
      const where = 'layout ' + w + 'x' + h + ' ' + name + ' [' + lang + ']';
      const m = await page.eval(`({ vw: innerWidth, vh: innerHeight, wide: document.scrollingElement.scrollWidth > innerWidth + 1, doc: document.scrollingElement.scrollHeight, next: ${box('.s-first .end .s-btn')}, b: ${GETS} })`);
      ok(!m.wide, where + ': the page is wider than the window');
      ok(m.b.length >= (name === 'connect found' ? 4 : 3) && m.b.every((x) => x.l >= -0.5 && x.r <= m.vw + 0.5 && x.h >= 32), where + ': a "Get it" or Add Halyard button is cut or missing (' + JSON.stringify(m.b) + ')');
      if (name !== 'settings none') ok(m.next && m.next.bottom <= m.vh + 0.5 && m.doc <= m.vh + 1, where + ': Continue is pushed out of the window');
    }
    // the keyboard with no app found: Tab from the title reaches the three "Get it" with a visible ring, Enter asks for that
    // page; with an app found, Enter on "Use ... on the website?" opens the fold and Tab reaches its "Get it"
    {
      await page.show('#screen=setup&step=client&state=no_clients&fresh&lang=en', { width: 1120, height: 780 });
      runs++;
      const stop = `(() => { const a = document.activeElement; if (!a || a === document.body) return null; const s = getComputedStyle(a);
        return { id: a.id, tag: a.tagName, ring: (s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 2) || /rgb/.test(s.boxShadow) }; })()`;
      const seen = [];
      for (let k = 0; k < 12; k++) { await page.key('Tab'); const f = await page.eval(stop); if (!f) break; seen.push(f); if (f.id === 'get-antigravity') break; }
      const ids = seen.filter((f) => /^get-/.test(f.id));
      ok(ids.map((f) => f.id).join() === 'get-claude-desktop,get-chatgpt,get-antigravity' && ids.every((f) => f.ring), 'keyboard: Tab does not reach the three "Get it" in order with a visible ring: ' + seen.map((f) => f.id || f.tag).join(' > '));
      await page.eval(`window.HYDemoOpened = []`);
      await page.key('Enter');
      ok((await page.eval(`(window.HYDemoOpened || []).join()`)) === 'antigravity', 'keyboard: Enter on "Get it" did not ask for that page');
      await page.show('#screen=setup&step=client&fresh&lang=en', { width: 1120, height: 780 });
      runs++;
      await page.eval(`document.getElementById('fold-get').focus()`);
      await page.key('Enter');
      await page.key('Tab');
      const f = await page.eval(stop);
      ok(f && f.id === 'get-claude-desktop' && f.ring, 'keyboard: the folded "Get it" does not open with Enter or is not the next Tab stop: ' + JSON.stringify(f));
    }
    // the list looks again by itself in a real page: Claude Desktop is "installed" about 6 s in and appears with Add Halyard
    await page.show('#screen=setup&step=client&state=installs&fresh&lang=en', { width: 1120, height: 780 });
    runs++;
    ok(!(await page.eval(`!!document.getElementById('cl-claude-desktop')`)) && await page.until(`!!document.getElementById('cl-claude-desktop')`, 9000),
      'browser: the freshly installed app does not appear by itself');
    ok((await page.eval(`(() => { const d = document.querySelector('details[data-fold="get"]'); return !!d && !d.open && document.querySelectorAll('details[data-fold="get"] button[id^="get-"]').length === 3; })()`)),
      'browser: "Get it" is not folded once an app appeared');

    // the keyboard path on the chat step: Tab from the title reaches Continue in a few presses, the 200 chats are one stop,
    // every stop shows its focus, the arrow keys move inside the list and Space switches
    await page.show('#screen=setup&step=chats&fresh&data=many&lang=en', { width: 1120, height: 780 });
    runs++;
    const focusNow = `(() => { const a = document.activeElement; if (!a || a === document.body) return null;
      const ring = (e) => { const s = getComputedStyle(e); return (s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 2) || /rgb/.test(s.boxShadow); };
      const lab = a.closest('label');
      return { tag: a.tagName, text: (a.getAttribute('aria-label') || a.textContent || '').trim().slice(0, 40), role: a.getAttribute('role'), cls: a.className && a.className.baseVal === undefined ? a.className : '',
        ring: ring(a) || (lab ? ring(lab) : false), inList: !!a.closest('.s-list'), end: !!a.closest('.s-first .end') && a.classList.contains('s-btn') }; })()`;
    const path = [];
    for (let k = 0; k < 14; k++) {
      await page.key('Tab');
      const f = await page.eval(focusNow);
      if (!f) break;
      path.push(f);
      if (f.end) break;
    }
    const names = path.map((f) => f.inList ? '[chat]' : f.text || f.tag).join(' > ');
    ok(path.length && path[path.length - 1].end && path.length <= 9, 'keyboard: Tab from the title does not reach Continue in 9 presses: ' + names);
    ok(path.filter((f) => f.inList).length === 1, 'keyboard: the chat list is not one Tab stop: ' + names);
    ok(path.every((f) => f.ring), 'keyboard: a stop without a visible focus ring: ' + path.filter((f) => !f.ring).map((f) => f.text || f.tag).join(' | '));
    // back into the list: arrow down twice, Space switches that chat, the label of Continue follows
    for (let k = 0; k < 14; k++) { const f = await page.eval(focusNow); if (f && f.inList) break; await page.key('Tab', true); }
    await page.key('ArrowDown'); await page.key('ArrowDown');
    const third = await page.eval(`(() => { const rows = [...document.querySelectorAll('.s-list [role=switch]')]; return rows.indexOf(document.activeElement); })()`);
    ok(third === 2, 'keyboard: ArrowDown twice from the first chat is on chat ' + (third + 1) + ', not 3');
    await page.key(' ');
    const sw = await page.eval(`({ on: document.activeElement.getAttribute('aria-checked'), next: document.querySelector('.s-first .end .s-btn').textContent })`);
    ok(sw.on === 'true' && sw.next === 'Allow one chat', 'keyboard: Space did not switch the chat on (' + JSON.stringify(sw) + ')');
    await page.key('End');
    const last = await page.eval(`(() => { const rows = [...document.querySelectorAll('.s-list [role=switch]')], a = document.activeElement, l = document.querySelector('.s-list').getBoundingClientRect(), b = a.getBoundingClientRect();
      return { at: rows.indexOf(a), of: rows.length, seen: b.top >= l.top - 1 && b.bottom <= l.bottom + 1 }; })()`);
    ok(last.at === last.of - 1 && last.seen, 'keyboard: End does not move to the last chat in view (' + JSON.stringify(last) + ')');

    // one draft: Not now before Send, both reachable by Tab; Send is reachable while inactive (aria-disabled, not disabled)
    await page.show('#screen=approval&id=d3&lang=en', { width: 1120, height: 780 });
    runs++;
    const ap = [];
    for (let k = 0; k < 20; k++) { await page.key('Tab'); const f = await page.eval(focusNow); if (!f) break; ap.push(f); if (f.text === 'Send') break; }
    const iNot = ap.findIndex((f) => f.text === 'Not now'), iSend = ap.findIndex((f) => f.text === 'Send');
    ok(iNot >= 0 && iSend > iNot, 'keyboard: on a draft Not now and then Send are not both reachable by Tab: ' + ap.map((f) => f.text || f.tag).join(' > '));
    ok(ap.every((f) => f.ring), 'keyboard: a stop on the draft without a visible focus ring: ' + ap.filter((f) => !f.ring).map((f) => f.text || f.tag).join(' | '));
    // Send stays inactive until the whole text was seen: whenever Send is active, the end of the message box is on the
    // screen and nothing lies over it. Tried with the mouse wheel over the top of the box, with Send (which focuses the
    // box) and End, and at the end by scrolling the page down, which must still let Send become active. A long draft
    // (d3), the usual window and the smallest. (Seen in review on 26 Dec: a floating Send bar covered the end of the
    // box while Send turned active.)
    const state = `(() => { const b = document.querySelector('.s-msgbox'), r = b.getBoundingClientRect(), send = [...document.querySelectorAll('button')].find((x) => x.textContent.trim() === 'Send');
      const x = r.left + r.width / 2, y = r.bottom - 3, hit = y > 0 && y < innerHeight ? document.elementFromPoint(x, y) : null;
      return { active: send.getAttribute('aria-disabled') === 'false', bottom: Math.round(r.bottom), vh: innerHeight, seenEnd: !!hit && b.contains(hit), top: r.top, left: r.left, w: r.width,
        sx: Math.round(send.getBoundingClientRect().left + 10), sy: Math.round(send.getBoundingClientRect().top + 10) }; })()`;
    for (const [w, h] of [[1120, 780], [360, 520]]) {
      const where = 'send ' + w + 'x' + h;
      const ok1 = (s, how) => ok(!s.active || s.seenEnd, where + ': Send is active after ' + how + ' while the end of the text is off screen or covered (box ends at ' + s.bottom + ' px in a ' + s.vh + ' px window)');
      await page.show('#screen=approval&id=d3&lang=en', { width: w, height: h, settle: 1200 });
      runs++;
      let s = await page.eval(state);
      for (let k = 0; k < 40 && !s.active; k++) { await page.wheel(Math.round(s.left + s.w / 2), Math.max(5, Math.round(s.top + 20)), 120); s = await page.eval(state); }
      ok1(s, 'the mouse wheel over the box');
      await page.show('#screen=approval&id=d3&lang=en', { width: w, height: h, settle: 1200 });
      s = await page.eval(state);
      await page.eval(`window.scrollTo(0, 0)`);
      s = await page.eval(state);
      if (s.sy > 0 && s.sy < s.vh) await page.click(s.sx, s.sy); else await page.eval(`document.querySelector('.s-msgbox').focus()`);
      await page.key('End');
      s = await page.eval(state);
      ok1(s, 'Send and End');
      // reading on to the end of the page arms Send: the rule is not stricter than "the whole text was seen"
      for (let k = 0; k < 40 && !s.active; k++) { await page.eval(`window.scrollBy(0, 200); document.querySelector('.s-msgbox').scrollTop += 400`); await new Promise((r) => setTimeout(r, 60)); s = await page.eval(state); }
      ok(s.active && s.seenEnd, where + ': Send never became active after the whole text and its end were on screen');
    }
    // The window opens maximized: 1920 x 1040 (a 1080 screen less the taskbar and title bar). Every main screen in both
    // looks, in English, German (long texts) and Arabic (right to left): text contrast measured in the page (4.5:1, 3:1
    // for large text), nothing wider than the window, the shipped font in use, and the content reaching well into the
    // lower half of the window (owner, 26 Dec: "the lower half of Settings, Chats and the waiting message is empty").
    const AUDIT = `(() => {
      const rgb = (s) => { const m = s.match(/[\\d.]+/g) || [0, 0, 0, 0]; return [+m[0], +m[1], +m[2], m[3] === undefined ? 1 : +m[3]]; };
      const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }; return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]); };
      const mix = (top, under) => { const a = top[3]; return [top[0] * a + under[0] * (1 - a), top[1] * a + under[1] * (1 - a), top[2] * a + under[2] * (1 - a), 1]; };
      const bgOf = (el) => { const stack = []; for (let e = el; e; e = e.parentElement) { const c = rgb(getComputedStyle(e).backgroundColor); if (c[3] > 0) { stack.push(c); if (c[3] >= 1) break; } }
        let c = [255, 255, 255, 1]; for (let i = stack.length - 1; i >= 0; i--) c = mix(stack[i], c); return c; };
      const low = [];
      for (const el of document.querySelectorAll('#app *')) {
        if (el.closest('[aria-hidden="true"], .s-vh, svg, [aria-disabled="true"], .s-qr')) continue;
        const own = [...el.childNodes].filter((n) => n.nodeType === 3 && n.textContent.trim()).map((n) => n.textContent.trim()).join(' ');
        if (!own) continue;
        const r = el.getBoundingClientRect(), cs = getComputedStyle(el);
        if (!r.width || !r.height || cs.visibility === 'hidden' || r.bottom < 0 || r.top > innerHeight) continue;
        let fg = rgb(cs.color); const bg = bgOf(el); if (fg[3] < 1) fg = mix(fg, bg);
        const L1 = lum(fg), L2 = lum(bg), ratio = (Math.max(L1, L2) + 0.05) / (Math.min(L1, L2) + 0.05);
        const size = parseFloat(cs.fontSize), large = size >= 24 || (size >= 18.6 && +cs.fontWeight >= 700);
        if (ratio < (large ? 3 : 4.5)) low.push(own.slice(0, 30) + ' ' + ratio.toFixed(2));
      }
      const sheet = document.querySelector('.s-sheet') || document.querySelector('.s-first');
      const bottom = sheet ? Math.max(0, ...[...sheet.querySelectorAll(':scope > *')].map((k) => k.getBoundingClientRect().bottom)) : 0;
      return { low: [...new Set(low)], wide: document.scrollingElement.scrollWidth > innerWidth + 1, vh: innerHeight, bottom,
        font: getComputedStyle(document.querySelector('h1') || document.body).fontFamily, figtree: document.fonts.check('16px Figtree') };
    })()`;
    // Not now left, Send right, in one row at every size and language (right to left mirrored)
    for (const [w, h] of [[360, 520], [820, 700], [1120, 780], [1360, 900], [1920, 1040]]) for (const lang of LANGS) {
      await page.show('#screen=approval&id=d1&lang=' + lang, { width: w, height: h });
      const r = await page.eval(`(() => { const [n, s] = ['.s-decide > .s-btn2', '.s-decide > .s-btn'].map((q) => document.querySelector(q).getBoundingClientRect()); return { row: Math.abs(n.top - s.top) < 2, ltr: n.right <= s.left, rtl: s.right <= n.left }; })()`);
      ok(r.row && (lang === 'ar' ? r.rtl : r.ltr), 'browser: Not now and Send are not start and end of one row at ' + w + 'x' + h + ' [' + lang + ']');
    }
    const WIDE = [['home', '#screen=home', 0.75], ['approvals', '#screen=approvals', 0], ['approval', '#screen=approval&id=d1', 0.6], ['approval file', '#screen=approval&id=d2', 0.6],
      ['chats', '#screen=chats', 0.85], ['reads', '#screen=reads', 0], ['settings', '#screen=settings', 0.6], ['setup welcome', '#screen=setup&step=welcome&fresh', 0],
      ['setup chats', '#screen=setup&step=chats&fresh', 0.85], ['setup done', '#screen=setup&step=done', 0], ['setup connect none', '#screen=setup&step=client&state=no_clients&fresh', 0], ['setup connect found', '#screen=setup&step=client&fresh', 0], ['settings none', '#screen=settings&state=no_clients', 0], ['stopped', '#state=stopped', 0]];
    for (const [name, hash, fill] of WIDE) for (const theme of ['light', 'dark']) for (const lang of ['en', 'de', 'ar']) {
      await page.show(hash + '&lang=' + lang + '&theme=' + theme, { width: 1920, height: 1040, settle: 300 });
      runs++;
      const where = '1920x1040 ' + name + ' [' + lang + ', ' + theme + ']', m = await page.eval(AUDIT);
      ok(m.low.length === 0, where + ': text below its contrast: ' + m.low.slice(0, 3).join(' | '));
      ok(!m.wide, where + ': the page is wider than the window');
      ok(m.figtree && /Figtree/.test(m.font), where + ': the shipped font is not in use (' + m.font + ')');
      if (fill) ok(m.bottom >= m.vh * fill, where + ': the content ends at ' + Math.round(m.bottom) + ' px of ' + m.vh + ': the lower part of the window stays empty');
    }
    // the Chats screen with 800 chats, maximized and at the usual size: the title and the search stay, both lists' headings
    // are in view, each list scrolls in its own box, the page itself does not scroll
    for (const [w, h] of [[1920, 1040], [1120, 780]]) {
      await page.show('#screen=chats&data=many&lang=en', { width: w, height: h });
      runs++;
      const m = await page.eval(`({ vh: innerHeight, doc: document.scrollingElement.scrollHeight, h1: ${box('.s-sheet h1')}, find: ${box('.s-head .s-search')},
        lists: [...document.querySelectorAll('.s-bucket > .s-list')].map((e) => { const b = e.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, sh: e.scrollHeight, ch: e.clientHeight }; }),
        heads: [...document.querySelectorAll('.s-bucket > h2')].map((e) => e.getBoundingClientRect().bottom) })`);
      const where = 'chats ' + w + 'x' + h + ' with 800 chats';
      ok(m.doc <= m.vh + 1, where + ': the page scrolls (' + m.doc + ' px)');
      ok(m.h1 && m.h1.top >= 0 && m.find && m.find.bottom <= m.vh, where + ': the title or the search is not in view');
      ok(m.lists.length === 2 && m.heads.every((b) => b <= m.vh), where + ': two lists with their headings are not in view');
      ok(m.lists.some((l) => l.sh > l.ch + 100) && m.lists.every((l) => l.bottom <= m.vh + 0.5), where + ': a list does not scroll in its own box inside the window');
    }
    // the first run's blue side shows from 1100 px on, with the step's drawing and the five steps; narrower it is not there
    for (const [w, h, shown] of [[1920, 1040, true], [1120, 780, true], [1000, 700, false]]) {
      await page.show('#screen=setup&step=link&fresh&lang=en', { width: w, height: h });
      runs++;
      const m = await page.eval(`(() => { const s = document.querySelector('.s-sea'), b = s && s.getBoundingClientRect(); return { w: b ? b.width : 0, art: !!document.querySelector('.s-sea .s-art'),
        now: (document.querySelector('.s-path [aria-current=step]') || {}).textContent || '', head: getComputedStyle(document.querySelector('.s-first .head')).display }; })()`);
      ok(shown ? m.w > 300 && m.art && m.now === en['setup.s.link'] && m.head === 'none' : m.w === 0 && m.head !== 'none', 'setup ' + w + 'x' + h + ': the blue side is ' + (shown ? 'missing' : 'shown') + ' (' + JSON.stringify(m) + ')');
    }
    ok(page.errors.length === 0, 'rendered pages threw: ' + page.errors.slice(0, 3).join(' | '));
  } finally { await page.close(); }
  return runs;
}

(async () => {
  hiddenTable();
  const renders = await renderAll();
  await hostileNames();
  await approvalFlow();
  await editFlow();
  await signedFacts();
  await setupChats();
  await privateReading();
  await aroundTheCore();
  await firstOpen();
  await languages();
  await arrivingScreens();
  await liveScreens();
  await pressScreens();
  await frontScreens();
  await endedDuringSave();
  await quickScreens();
  await firstRun();
  const real = await rendered();
  if (factWidth) console.log('narrowest fact value column: ' + factWidth.chars + ' characters (' + factWidth.where + ' at ' + factWidth.w + ' px)');
  console.log('lowest text contrast: ' + lowest.slice(0, 3).map(([r, w]) => r.toFixed(2) + ' (' + w + ')').join(', '));
  console.log('rendered ' + renders + ' screen states in the fake DOM and ' + real + ' in a real browser; ' + passed + ' checks passed, ' + failed + ' failed');
  process.exit(failed ? 1 : 0);
})();
