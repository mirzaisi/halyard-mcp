#!/usr/bin/env node
/* Checks the translation files in locales/. Node only, no packages, no network.
 *   node locales/check.js        (from the repo root)
 * app/<lang>.json  window texts, i18next v4 keys: plural forms are key_<CLDR category>, chosen by Intl.PluralRules
 * go/<lang>.json   daemon, MCP, setup and doctor texts: short keys, Go fmt verbs; internal/i18n embeds these files
 * Checks: same keys, same placeholders (app {name}, Go %verbs in the same order), every plural form the language needs
 * and no other, no empty text, no hidden or direction-changing character, same leading and trailing spaces and line breaks (Go), tool and parameter names kept (Go),
 * each file's review status (_status) and the machine-written note, app/ui/text.js still the copy of app/ (made by
 * app/ui/tools/texts.js), the critical texts (critical.json) complete in
 * every language, and the critical-text table with back-translations in docs/LANGUAGES.md matches the files.
 * The languages are the files found in app/ and go/: adding one needs no change here. */
'use strict';
const fs = require('fs'), path = require('path'), vm = require('vm');
const ROOT = path.resolve(__dirname, '..'), LOC = __dirname;
const listed = (part) => fs.readdirSync(path.join(LOC, part)).filter((f) => /^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*\.json$/.test(f)).map((f) => f.slice(0, -5)).sort();
const LANGS = ['en'].concat(listed('app').filter((l) => l !== 'en'));
const NOTE = '_note', META = ['_name', '_dir', '_status', NOTE];   // keys that describe the file, not texts
const STATUS = ['source', 'project', 'machine'];   // English source text; written by the project; machine-written, not reviewed
let failed = 0, passed = 0;
const ok = (cond, what) => { if (cond) passed++; else { failed++; console.log('FAIL ' + what); } };
const load = (rel) => {
  try { return JSON.parse(fs.readFileSync(path.join(LOC, rel), 'utf8')); } catch (e) { ok(false, rel + ': ' + e.message); return {}; }
};
const sameList = (a, b) => a.length === b.length && a.every((x, i) => x === b[i]);
const body = (o) => Object.fromEntries(Object.entries(o).filter(([k]) => !k.startsWith('_')));
{
  const a = listed('app'), g = listed('go').filter((l) => l !== 'keys');
  ok(sameList(a, g), 'app/ and go/ hold different languages: ' + a.join(',') + ' / ' + g.join(','));
  ok(a.includes('en'), 'app/en.json is missing: English is the source and the fallback');
}
let MACHINE = [];

// ---------------------------------------------------------------- every file: strings, note
const files = {};
for (const part of ['app', 'go']) for (const lang of LANGS) {
  const rel = part + '/' + lang + '.json', o = load(rel); files[rel] = o;
  for (const [k, v] of Object.entries(o)) {
    ok(typeof v === 'string', rel + ': not a string: ' + k);
    // the window shows such characters as warnings in drafts; its own texts must never contain them
    ok(!/[​-‏‪-‮⁠-⁩﻿؜]/.test(v), rel + ': hidden or direction-changing character in ' + k);
  }
  for (const k of Object.keys(o)) if (k.startsWith('_')) ok(META.includes(k) && (part === 'app' || k === '_status' || k === NOTE), rel + ': unknown file key ' + k);
  ok(STATUS.includes(o._status), rel + ': _status must be one of ' + STATUS.join(', '));
  ok((o._status === 'source') === (lang === 'en'), rel + ': only English is the source text');
  if (part === 'app') {
    ok(typeof o._name === 'string' && o._name.trim() !== '', rel + ': _name (the language in its own name) is missing');
    const loc = new Intl.Locale(lang), dir = (loc.getTextInfo ? loc.getTextInfo() : loc.textInfo || {}).direction || o._dir;
    ok(['ltr', 'rtl'].includes(o._dir) && o._dir === dir, rel + ': _dir is not the direction of the language (' + dir + ')');
    if (o._status === 'machine' && !MACHINE.includes(lang)) MACHINE.push(lang);
  } else ok(o._status === (files['app/' + lang + '.json'] || {})._status, rel + ': _status differs from app/' + lang + '.json');
  if (o._status === 'machine') ok(/machine-written/i.test(o[NOTE] || '') && /not reviewed/i.test(o[NOTE] || ''), rel + ': lacks the machine-written note');
  else ok(!(NOTE in o), rel + ': ' + NOTE + ' is only for machine-written files');
}

// ---------------------------------------------------------------- app
const holes = (s) => [...String(s).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
const appEn = body(files['app/en.json']);
const bases = new Set(Object.keys(appEn).filter((k) => k.endsWith('_one') && (k.slice(0, -4) + '_other') in appEn).map((k) => k.slice(0, -4)));
const plain = Object.keys(appEn).filter((k) => ![...bases].some((b) => k === b + '_one' || k === b + '_other'));
const appCounts = {};
for (const lang of LANGS) {
  const rel = 'app/' + lang + '.json', o = body(files[rel]);
  const rules = new Intl.PluralRules(lang), cats = rules.resolvedOptions().pluralCategories;
  // a form may spell the number out (and leave out {n}) only when a single whole number falls in its category:
  // English 'one' is only 1, but Brazilian Portuguese 'one' is 0 and 1, so "uma conversa" would also show for 0
  const hits = {}; for (let i = 0; i <= 200; i++) { const c = rules.select(i); hits[c] = (hits[c] || 0) + 1; }
  const single = new Set(cats.filter((c) => hits[c] === 1));
  const want = new Set(plain.concat([...bases].flatMap((b) => cats.map((c) => b + '_' + c))));
  for (const k of want) ok(k in o, rel + ': missing ' + k);
  for (const k of Object.keys(o)) ok(want.has(k), rel + ': unexpected key ' + k);
  for (const k of plain) if (k in o) {
    ok(sameList(holes(o[k]), holes(appEn[k])), rel + ': placeholders differ for ' + k + ': ' + holes(appEn[k]) + ' / ' + holes(o[k]));
    ok(o[k].trim() !== '' || appEn[k] === '', rel + ': empty text ' + k);
  }
  for (const b of bases) {
    const ref = holes(appEn[b + '_other']), refNoN = ref.filter((h) => h !== 'n');
    for (const c of cats) {
      const k = b + '_' + c; if (!(k in o)) continue;
      const h = holes(o[k]);
      ok(sameList(h.filter((x) => x !== 'n'), refNoN), rel + ': placeholders differ for ' + k + ': ' + ref + ' / ' + h);
      ok(h.filter((x) => x === 'n').length <= 1, rel + ': {n} twice in ' + k);
      if (ref.includes('n') && !single.has(c)) ok(h.includes('n'), rel + ': ' + k + ' must show the number {n} (its plural category covers more than one number)');
      ok(o[k].trim() !== '', rel + ': empty text ' + k);
    }
  }
  appCounts[lang] = Object.keys(o).length;
}
// the window loads app/ui/text.js, which must be the copy of these files
{
  let same = false;
  try { same = require(path.join(ROOT, 'app/ui/tools/texts.js')).upToDate(); } catch (e) { ok(false, 'app/ui/tools/texts.js: ' + e.message); }
  ok(same, 'app/ui/text.js is not the copy of locales/app: run node app/ui/tools/texts.js');
  const ctx = { window: {} }; vm.runInNewContext(fs.readFileSync(path.join(ROOT, 'app/ui/text.js'), 'utf8'), ctx);
  ok(sameList(Object.keys(ctx.window.HY_LOCALES || {}), LANGS), 'app/ui/text.js does not hold every language');
}

// ---------------------------------------------------------------- go
const verbs = (s) => [...String(s).matchAll(/%(?:\[\d+\])?[-+# 0]*\d*(?:\.\d+)?[a-zA-Z%]/g)].map((m) => m[0]);
const tokens = (s) => [...String(s).matchAll(/wa_[a-z_]+|[a-z_]+=[^\s,;)\]]*|limits\.[a-z_]+|config\.json|read_policy|store_policy/g)].map((m) => m[0]).sort();
const edge = (s) => [/^\s*/.exec(s)[0], /\s*$/.exec(s)[0], (s.match(/\n/g) || []).length].join('|');
const goEn = body(files['go/en.json']);
const goCounts = {};
for (const lang of LANGS) {
  const rel = 'go/' + lang + '.json', o = body(files[rel]);
  for (const k of Object.keys(goEn)) ok(k in o, rel + ': missing ' + k);
  for (const k of Object.keys(o)) ok(k in goEn, rel + ': unexpected key ' + k);
  for (const k of Object.keys(goEn)) if (k in o) {
    const v = o[k], e = goEn[k];
    ok(v.trim() !== '', rel + ': empty text ' + k);
    ok(sameList(verbs(v), verbs(e)), rel + ': verbs differ for ' + k + ': ' + verbs(e) + ' / ' + verbs(v));
    ok(edge(v) === edge(e), rel + ': leading or trailing space or line breaks differ for ' + k);
    ok(sameList(tokens(v), tokens(e)), rel + ': tool or parameter names differ for ' + k + ': ' + tokens(e) + ' / ' + tokens(v));
    if (k.startsWith('layout.')) ok(/01/.test(v) && /02/.test(v) && (k !== 'layout.date' || /2006/.test(v)), rel + ': not a Go date layout: ' + k);
  }
  goCounts[lang] = Object.keys(o).length;
}
// go/<lang>.json are the only copy of the Go texts: internal/i18n embeds them (locales/locales.go), and the Go tests
// check that every key the code uses has an English text. go/keys.json (the old English-text-to-key table) is no
// longer read by anything; while it is still there it must not hold a key that is gone.
if (fs.existsSync(path.join(LOC, 'go/keys.json'))) {
  for (const [text, key] of Object.entries(load('go/keys.json'))) ok(key in goEn, 'go/keys.json names a key that is not in go/en.json: ' + key + ' (' + JSON.stringify(text) + ')');
}

// ---------------------------------------------------------------- critical texts (critical.json) and back-translations (docs/LANGUAGES.md)
const CRIT = load('critical.json');
for (const part of ['app', 'go']) {
  const keys = CRIT[part] || [];
  ok(keys.length > 0 && new Set(keys).size === keys.length, 'critical.json: ' + part + ' list is empty or names a key twice');
  for (const lang of LANGS) {
    const o = files[part + '/' + lang + '.json'] || {}, cats = new Intl.PluralRules(lang).resolvedOptions().pluralCategories;
    for (const k of keys) {
      const base = part === 'app' && /_other$/.test(k) ? k.slice(0, -6) : null;
      const forms = base ? cats.map((c) => base + '_' + c) : [k];
      for (const x of forms) {
        const v = o[x], e = (files[part + '/en.json'] || {})[base ? base + '_other' : k];
        ok(typeof v === 'string' && v.trim() !== '', 'critical ' + part + '/' + lang + ' ' + x + ': missing or empty');
        if (typeof v !== 'string' || typeof e !== 'string') continue;
        if (part === 'app') ok(sameList(holes(v).filter((h) => !base || h !== 'n'), holes(e).filter((h) => !base || h !== 'n')), 'critical app/' + lang + ' ' + x + ': placeholders differ');
        else ok(sameList(verbs(v), verbs(e)), 'critical go/' + lang + ' ' + x + ': verbs differ');
        ok(!/\b(TODO|FIXME|XXX|TBD)\b|\?\?\?/.test(v), 'critical ' + part + '/' + lang + ' ' + x + ': a placeholder instead of a text');
      }
    }
  }
}
{
  let doc = '';
  try { doc = fs.readFileSync(path.join(ROOT, 'docs/LANGUAGES.md'), 'utf8').replace(/\r\n/g, '\n'); } catch (e) { ok(false, 'docs/LANGUAGES.md: ' + e.message); }
  const cell = (s) => s.trim().replace(/^`(.*)`$/, '$1').replace(/\\\|/g, '|');
  const rows = (heading) => {
    const at = doc.indexOf('\n### ' + heading + '\n'); if (at < 0) return null;
    const end = doc.indexOf('\n#', at + 5), part = doc.slice(at, end < 0 ? undefined : end);
    return part.split('\n').filter((l) => /^\| `/.test(l)).map((l) => l.slice(1, -1).split(/(?<!\\)\|/).map(cell));
  };
  const crit = rows('Critical keys');
  ok(crit && crit.length > 0, 'docs/LANGUAGES.md lacks the table "### Critical keys"');
  for (const [part, key, en] of crit || []) {
    const src = files[part + '/en.json'] || {};
    // a table cell holds no line break: a text that starts or ends one (the Go draft answer) is quoted without it
    ok(typeof src[key] === 'string' && src[key].trim() === en, 'critical ' + part + ' ' + key + ': English in docs/LANGUAGES.md is not the file text');
  }
  const inDoc = (crit || []).map(([p, k]) => p + ' ' + k).sort(), inList = ['app', 'go'].flatMap((p) => (CRIT[p] || []).map((k) => p + ' ' + k)).sort();
  ok(sameList(inDoc, inList), 'docs/LANGUAGES.md "Critical keys" is not the list in critical.json: ' + inList.filter((x) => !inDoc.includes(x)).concat(inDoc.filter((x) => !inList.includes(x))).join(', '));
  for (const lang of MACHINE) {
    const got = rows('Back-translations: ' + lang);
    ok(got && got.length > 0, 'docs/LANGUAGES.md lacks "### Back-translations: ' + lang + '"');
    const byKey = new Map((got || []).map((r) => [r[0] + ' ' + r[1], r]));
    for (const [part, key] of crit || []) {
      const r = byKey.get(part + ' ' + key), v = (files[part + '/' + lang + '.json'] || {})[key];
      ok(!!r, lang + ': no back-translation for ' + part + ' ' + key);
      if (r) { ok(typeof v === 'string' && r[2] === v.trim(), lang + ': ' + part + ' ' + key + ' in docs/LANGUAGES.md is not the file text'); ok((r[3] || '').length > 0, lang + ': empty back-translation for ' + key); }
    }
  }
}

console.log('texts per language (app / go): ' + LANGS.map((l) => l + ' ' + appCounts[l] + '/' + goCounts[l]).join(', '));
console.log((failed ? 'FAILED: ' + failed + ' of ' : 'ok: all ') + (passed + failed) + ' checks' + (failed ? '' : ' passed'));
process.exit(failed ? 1 : 0);
