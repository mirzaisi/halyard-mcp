/* Halyard app window: small helpers. Adapted from the Studio design's studio-core.js.
 *   HY.h / HY.svg / HY.ic   make elements (textContent only, never HTML strings)
 *   HY.t(key, values)       text in the chosen language (text.js, the copy of locales/app), English as the fallback
 *   HY.plural / HY.num / HY.day / HY.clock / HY.ago / HY.list   counts, numbers and dates with the platform's Intl
 *   HY.shown(text)          untrusted text -> nodes, hidden and direction-changing characters made visible
 * No network, no storage, no innerHTML. */
(function () {
  'use strict';
  const HY = window.HY = { lang: 'en', now: () => Date.now() };
  const SVG = 'http://www.w3.org/2000/svg';

  // ---------------------------------------------------------------- elements
  function put(el, kids) {
    for (const k of kids) {
      if (k === null || k === undefined || k === false) continue;
      if (Array.isArray(k)) put(el, k); else el.append(k.nodeType ? k : String(k));
    }
    return el;
  }
  function make(el, attrs, kids) {
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === null || v === undefined || (v === false && !k.startsWith('aria-'))) continue;
      if (k.startsWith('aria-')) el.setAttribute(k, String(v));
      else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'vars') for (const [n, x] of Object.entries(v)) el.style.setProperty(n, x);
      else el.setAttribute(k, v === true ? '' : v);
    }
    return put(el, kids);
  }
  HY.h = (tag, attrs, ...kids) => make(document.createElement(tag), attrs, kids);
  HY.svg = (tag, attrs, ...kids) => make(document.createElementNS(SVG, tag), attrs, kids);

  // Lucide icons (ISC), 24 x 24, the same set style as the Studio design
  const ICON = {
    you: 'M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413-.998a2 2 0 0 1 1.099.092 10 10 0 1 0-4.777-4.719M9 9.5a3 2.5 0 0 1 6 0c0 2-2 2-3 3.5M12 17h.01',
    stop: 'm21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3M12 9v4M12 17h.01',
    done: 'M20 6 9 17l-5-5', idle: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20',
    unknown: 'M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20M9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3M12 17h.01',
    pause: 'M8 5v14M16 5v14', play: 'm7 4 13 8-13 8Z', chev: 'm9 18 6-6-6-6', back: 'm15 18-6-6 6-6',
    file: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8ZM14 2v6h6', group: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8M22 21v-2a4 4 0 0 0-3-3.9M16 3.1a4 4 0 0 1 0 7.8',
    person: 'M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8', search: 'm21 21-4.3-4.3M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16',
    phone: 'M8 2h8a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2M12 18h.01', copy: 'M8 8h12v12H8ZM4 16V4h12',
    link: 'M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7', plug: 'M12 22v-5M9 8V2M15 8V2M18 8v5a6 6 0 0 1-12 0V8Z',
    // Lucide v1.96 (the redesign, 26 Dec): circles and rectangles written as paths, so every icon is one path
    eye: 'M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0M9 12a3 3 0 1 0 6 0 3 3 0 1 0-6 0',
    hidden: 'M10.733 5.076a10.744 10.744 0 0 1 11.205 6.575 1 1 0 0 1 0 .696 10.8 10.8 0 0 1-1.444 2.49M14.084 14.158a3 3 0 0 1-4.242-4.242M17.479 17.499a10.75 10.75 0 0 1-15.417-5.151 1 1 0 0 1 0-.696 10.75 10.75 0 0 1 4.446-5.143M2 2l20 20',
    shield: 'M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1zM9 12l2 2 4-4',
    sliders: 'M10 5H3M12 19H3M14 3v4M16 17v4M21 12h-9M21 19h-5M21 5h-7M8 10v4M8 12H3',
    wrench: 'M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.106-3.105c.32-.322.863-.22.983.218a6 6 0 0 1-8.259 7.057l-7.91 7.91a1 1 0 0 1-2.999-3l7.91-7.91a6 6 0 0 1 7.057-8.259c.438.12.54.662.219.984z',
    clock: 'M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0M12 6v6l4 2',
    bot: 'M12 8V4H8M6 8h12a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2M2 14h2M20 14h2M15 13v2M9 13v2',
    send: 'M10.03 15.76a3 3 0 0 0-1.8-1.8l-5.71-2.08a1 1 0 0 1 .1-1.8l17-7a1 1 0 0 1 1.3 1.3l-7 17a1 1 0 0 1-1.86-.04zM20.7 3.3 9.34 14.66',
    marks: 'M18 6 7 17l-5-5M22 10l-7.5 7.5L13 16', down: 'm6 9 6 6 6-6',
    // pencil: the person's own change of a draft's text
    edit: 'M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497zM15 5l4 4',
    // download and external-link: a desktop app to get, and a page that opens in the browser (not in this window)
    get: 'M12 15V3M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M7 10l5 5 5-5', out: 'M15 3h6v6M10 14 21 3M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6',
    sync: 'M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8M21 3v5h-5M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16M8 16H3v5',
    info: 'M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0M12 16v-4M12 8h.01', power: 'M12 2v10M18.4 6.6a9 9 0 1 1-12.77.04',
    ok: 'M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0M16 9l-5.5 5.5L8 12', history: 'M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8M3 3v5h5M12 7v5l4 2',
    message: 'M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2zM7 11h10M7 15h6M7 7h8',
  };
  HY.ic = (name, cls) => HY.svg('svg', { class: 's-ic ' + name + (cls ? ' ' + cls : ''), viewBox: '0 0 24 24', 'aria-hidden': 'true' }, HY.svg('path', { d: ICON[name] || ICON.idle }));
  // Halyard's logo in its own colours: assets/logo.svg, path for path (a Go test in app/window compares them)
  HY.mark = () => HY.svg('svg', { class: 's-mark', viewBox: '0 0 128 128', 'aria-hidden': 'true', fill: 'none' },
    HY.svg('path', { fill: '#E5383B', d: 'M58 10 L58 88 L14 88 C36 70 50 44 58 10 Z' }),
    HY.svg('path', { fill: '#2F7BE5', d: 'M70 24 C92 40 108 62 114 88 L70 88 Z' }),
    HY.svg('path', { stroke: '#2F7BE5', 'stroke-width': '8', 'stroke-linecap': 'round', d: 'M14 104 C32 118 50 118 64 106 C78 94 98 96 114 108' }));

  // ---------------------------------------------------------------- texts
  // window.HY_LOCALES is the copy of locales/app/*.json (text.js, made by tools/texts.js): i18next JSON v4, flat keys,
  // plural forms key_<CLDR category>, placeholders {name}. Keys starting with "_" describe the file (_name, _dir,
  // _status, _note). English is the fallback. A text that is missing, empty or has other placeholders than the English
  // one is never shown: the English text is, and for a critical text (window.HY_CRITICAL) with a visible note, so a
  // warning or a confirmation is never empty, never a key and never silently in another language.
  const L = window.HY_LOCALES || { en: {} }, EN = L.en || {};
  const CRIT = new Set(window.HY_CRITICAL || []);
  const PLURAL = /_(zero|one|two|few|many|other)$/;
  /** The languages found in locales/app, English first: { code, name (in its own language), dir, status }. */
  HY.langs = Object.keys(L).map((code) => ({ code, name: L[code]._name || code, dir: L[code]._dir === 'rtl' ? 'rtl' : 'ltr', status: L[code]._status || 'machine' }));
  HY.info = (code) => HY.langs.find((l) => l.code === code) || HY.langs[0];
  /** The language to use for a list of wanted BCP 47 tags (the system's), in their order: for each, an exact match,
   * then the same language in another region (pt-PT -> pt-BR); English when none fits. */
  HY.pickLang = (wanted) => {
    const tags = (wanted || []).filter((w) => typeof w === 'string' && w);
    for (const w of tags) {
      const hit = HY.langs.find((l) => l.code.toLowerCase() === w.toLowerCase()) || HY.langs.find((l) => l.code.split('-')[0].toLowerCase() === w.split('-')[0].toLowerCase());
      if (hit) return hit.code;
    }
    return 'en';
  };
  /** The system's languages, most wanted first. */
  HY.systemLangs = () => { const n = window.navigator || {}; return n.languages && n.languages.length ? [...n.languages] : [n.language]; };
  /** Sets the language: a code from HY.langs, or anything else for "like the system". Returns the code in use. */
  HY.useLang = (pref, system) => { HY.lang = pref && L[pref] ? pref : HY.pickLang(system); return HY.lang; };
  const holes = (s) => [...String(s).matchAll(/\{(\w+)\}/g)].map((m) => m[1]);
  // a plural form may leave out {n} (English "One message"); every other placeholder must be the English one's
  const fits = (own, en, key) => {
    const a = holes(own), b = holes(en), plural = PLURAL.test(key);
    if (a.some((h) => !b.includes(h) && !(plural && h === 'n'))) return false;
    return b.every((h) => a.includes(h) || (plural && h === 'n'));
  };
  const critical = (key) => CRIT.has(key) || CRIT.has(key.replace(PLURAL, '_other'));
  const good = (s) => typeof s === 'string' && s.trim() !== '';
  /** The text for a key in the chosen language, before placeholders are filled. */
  HY.raw = (key) => {
    // a plural form English does not have (Arabic "few") is compared with, and falls back to, English "other"
    const en = EN[key] ?? (PLURAL.test(key) ? EN[key.replace(PLURAL, '_other')] : undefined);
    if (HY.lang !== 'en') {
      const own = (L[HY.lang] || {})[key];
      if (good(own) && (typeof en !== 'string' || fits(own, en, key))) return own;
      if (typeof en === 'string' && critical(key)) {
        const note = (L[HY.lang] || {})['lang.fallback'];
        return en + ' ' + (good(note) && !holes(note).length ? note : EN['lang.fallback']);
      }
    }
    return typeof en === 'string' ? en : key;     // tools/check.js proves every used key has an English text
  };
  HY.t = (key, p) => {
    const s = HY.raw(key);
    return p ? s.replace(/\{(\w+)\}/g, (_, k) => (p[k] ?? '')) : s;
  };
  /** Like HY.t, but a value may be nodes (from HY.shown / HY.line): returns a list to append, never an HTML string. */
  HY.tn = (key, p) => {
    const s = HY.raw(key), out = []; let last = 0;
    s.replace(/\{(\w+)\}/g, (m, k, i) => { if (i > last) out.push(s.slice(last, i)); out.push(p[k] ?? ''); last = i + m.length; return m; });
    if (last < s.length) out.push(s.slice(last));
    return out;
  };
  // Intl objects are made once per language and options
  const made = new Map();
  const intl = (Kind, opts) => {
    const id = Kind.name + ' ' + HY.lang + ' ' + JSON.stringify(opts);
    if (!made.has(id)) { let x; try { x = new Kind(HY.lang, opts); } catch (e) { x = new Kind('en', opts); } made.set(id, x); }
    return made.get(id);
  };
  /** The plural form of key for n in the chosen language (Intl.PluralRules); English's form when the file lacks it. */
  HY.pkey = (key, n) => {
    const own = key + '_' + intl(Intl.PluralRules, {}).select(n);
    if (HY.lang === 'en' || ((L[HY.lang] || {})[own] !== undefined)) return own;
    return key + '_' + new Intl.PluralRules('en').select(n);
  };
  HY.plural = (key, n, p) => HY.t(HY.pkey(key, n), { n: HY.num(n), ...p });
  HY.pluraln = (key, n, p) => HY.tn(HY.pkey(key, n), { n: HY.num(n), ...p });
  // Digits are Latin in every language, Arabic included, so counts look like the phone numbers, ids and codes
  // around them and like the daemon's own texts.
  const LATN = { numberingSystem: 'latn' };
  HY.num = (n, o) => intl(Intl.NumberFormat, { ...LATN, ...o }).format(Number(n));
  HY.clock = (ms) => intl(Intl.DateTimeFormat, { ...LATN, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(ms));
  HY.day = (ms) => intl(Intl.DateTimeFormat, { ...LATN, day: 'numeric', month: 'long', year: 'numeric' }).format(new Date(ms));
  HY.ago = (ms) => {
    const m = Math.max(0, Math.round((HY.now() - ms) / 60000)), H = Math.floor(m / 60), d = Math.floor(H / 24);
    if (m < 1) return HY.t('time.now');
    if (typeof Intl.RelativeTimeFormat === 'function') {     // correct plural forms in every language ("1 day ago")
      const r = intl(Intl.RelativeTimeFormat, { ...LATN, numeric: 'always', style: 'long' });
      return H < 1 ? r.format(-m, 'minute') : d < 1 ? r.format(-H, 'hour') : r.format(-d, 'day');
    }
    if (H < 1) return HY.t('time.m_ago', { n: HY.num(m) });
    if (d < 1) return HY.t('time.h_ago', { n: HY.num(H) });
    return HY.t('time.d_ago', { n: HY.num(d) });
  };
  /** A list of names (nodes or strings) joined the way the language joins them ("A, B and C"), never as HTML. */
  HY.list = (items, more) => {
    const marks = items.map((_, i) => '\u0000' + i + '\u0000');
    let parts;
    try { parts = intl(Intl.ListFormat, more ? { type: 'unit', style: 'short' } : { type: 'conjunction' }).formatToParts(marks); }
    catch (e) { parts = marks.flatMap((m, i) => (i ? [{ type: 'literal', value: ', ' }] : []).concat([{ type: 'element', value: m }])); }
    const out = parts.map((p) => { const i = p.type === 'element' ? /^\u0000(\d+)\u0000$/.exec(p.value) : null; return i ? items[+i[1]] : p.value; });
    if (more) out.push(' …');
    return out;
  };
  HY.mmss = (sec) => { const s = Math.max(0, Math.ceil(sec)); return HY.num(Math.floor(s / 60)) + ':' + String(s % 60).padStart(2, '0'); };
  /** Time left: hours and minutes while an hour or more is left (a draft waits a day), else minutes and seconds. */
  HY.left = (sec) => {
    const s = Math.max(0, Math.ceil(sec));
    return s >= 3600 ? HY.t('time.h_m', { h: HY.num(Math.floor(s / 3600)), m: HY.num(Math.floor((s % 3600) / 60)) }) : HY.mmss(s);
  };
  HY.bytes = (n) => {
    if (n < 1024) return HY.t('size.b', { n: HY.num(n) });
    const u = ['size.kb', 'size.mb', 'size.gb']; let v = n / 1024, i = 0;
    while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
    return HY.t(u[i], { n: HY.num(v, { maximumFractionDigits: v < 10 ? 1 : 0 }) });
  };

  // ---------------------------------------------------------------- untrusted text, shown honestly
  // ---- hidden-character rule: begin
  // internal/card/draft-card.html carries these lines unchanged (internal/card's tests compare them), and
  // internal/draft.Boxed is the same rule in Go. Both are tested against internal/draft/testdata/shown.json, and
  // tools/check.js compares HIDDEN with tools/hidden-ranges.txt (HiddenRune). Tab and line feed are left to the caller.
  const HIDDEN = /[\u{0000}-\u{0008}\u{000B}-\u{001F}\u{007F}-\u{009F}\p{Cf}\p{Zl}\p{Zp}\u{034F}\u{115F}\u{1160}\u{17B4}\u{17B5}\u{180B}-\u{180F}\u{2800}\u{3164}\u{FFA0}\u{FE00}-\u{FE0F}\u{FFF0}-\u{FFFB}\u{E0000}-\u{E0FFF}]/gu;
  const PICTO = /\p{Extended_Pictographic}|\p{Emoji_Modifier}|\p{Regional_Indicator}|\u{20E3}/u;
  const EPRES = /\p{Emoji_Presentation}/u;
  // letters of the scripts whose words use the zero-width non-joiner or joiner (Persian, Urdu, Hindi, other Indian scripts)
  const LETTER = /^[\p{L}\p{M}]$/u;
  const JOINING = [/\p{sc=Arabic}/u, /\p{sc=Devanagari}/u, /\p{sc=Bengali}/u, /\p{sc=Gurmukhi}/u, /\p{sc=Gujarati}/u, /\p{sc=Oriya}/u,
    /\p{sc=Tamil}/u, /\p{sc=Telugu}/u, /\p{sc=Kannada}/u, /\p{sc=Malayalam}/u, /\p{sc=Sinhala}/u];
  // the England, Scotland and Wales flags: a black flag and tag characters, the only tags a chat message needs
  const FLAGS = ['\u{1F3F4}\u{E0067}\u{E0062}\u{E0065}\u{E006E}\u{E0067}\u{E007F}', '\u{1F3F4}\u{E0067}\u{E0062}\u{E0073}\u{E0063}\u{E0074}\u{E007F}',
    '\u{1F3F4}\u{E0067}\u{E0062}\u{E0077}\u{E006C}\u{E0073}\u{E007F}'];
  const before = (s, i) => [...s.slice(Math.max(0, i - 2), i)].pop() || '';
  const after = (s, i) => (i < s.length ? String.fromCodePoint(s.codePointAt(i)) : '');
  // Characters that are invisible or change the direction of the text around them are shown as boxes with their code
  // point. Only these are left alone, because they change how the text looks: a variation selector that makes a
  // text-style character an emoji (U+2764 U+FE0F) or a keycap (1 U+FE0F U+20E3), the text selector U+FE0E after an
  // emoji-style one, a zero-width joiner between two pictographs (family and profession emoji), a zero-width joiner or
  // non-joiner between two letters of one of the scripts above, and the tags of the three flags. A selector that changes
  // nothing could carry hidden bits, so it is shown.
  function benign(s, i, ch) {
    const c = ch.codePointAt(0), b = before(s, i), a = after(s, i + ch.length);
    if (c >= 0xE0020 && c <= 0xE007F) return FLAGS.some((f) => { const k = s.lastIndexOf(f, i); return k >= 0 && i < k + f.length; });
    if (c === 0x200D && PICTO.test(b === '\u{FE0F}' ? before(s, i - 1) : b) && PICTO.test(a)) return true;
    if (c === 0x200C || c === 0x200D) return LETTER.test(b) && LETTER.test(a) && JOINING.some((re) => re.test(b) && re.test(a));
    if (c === 0xFE0E) return PICTO.test(b) && EPRES.test(b);
    if (c === 0xFE0F) return (PICTO.test(b) && !EPRES.test(b)) || (/^[0-9#*]$/.test(b) && a === '\u{20E3}');
    return false;
  }
  // The zero-width joiners and non-joiners left alone above: between letters, in all (emoji joiners included), and the
  // visible characters (neither white space nor hidden). A joiner changes nothing on screen where the letters join
  // anyway, or cannot join, or where two emoji have no joined form, so many of them could carry hidden bits. Among n visible characters, more than 2 + n/10 between letters, or more than 3 + n/40 between emoji, are
  // too many: the window warns and the Send card leaves Send to the window. Emoji get the tighter budget because a
  // joiner between any two of them is left alone, also where they have no joined form (a family emoji needs 3; short
  // texts keep the older warning above 3). internal/draft.Joiners and ManyJoiners are the same in Go.
  const ONE = new RegExp('^' + HIDDEN.source + '$', 'u');
  function joiners(s) {
    s = String(s ?? ''); const j = { letters: 0, all: 0, visible: 0 };
    for (const m of s.matchAll(/\S/gu)) {
      const ch = m[0];
      if (!ONE.test(ch)) j.visible++;
      else if ((ch === '\u200C' || ch === '\u200D') && benign(s, m.index, ch)) {
        j.all++;
        if (ch === '\u200C' || !PICTO.test(after(s, m.index + 1))) j.letters++;
      }
    }
    return j;
  }
  function manyJoiners(s) { const j = joiners(s); return j.letters > 2 + Math.floor(j.visible / 10) || j.all - j.letters > 3 + Math.floor(j.visible / 40); }
  // ---- hidden-character rule: end
  const cp = (ch) => 'U+' + ch.codePointAt(0).toString(16).toUpperCase().padStart(4, '0');
  /** Counts the characters shown as boxes. */
  HY.hiddenCount = (s) => { let n = 0; String(s ?? '').replace(HIDDEN, (ch, i, all) => { if (!benign(all, i, ch)) n++; return ch; }); return n; };
  /** Counts the zero-width joiners and non-joiners left alone (inside emoji and words). */
  HY.joiners = (s) => joiners(s).all;
  /** More joiners than text people write needs (see manyJoiners). */
  HY.manyJoiners = (s) => manyJoiners(s);
  /** Untrusted text -> a <bdi> (it cannot reorder the screen around it). opts.lines: keep line breaks. opts.ltr: always
   * left to right (phone numbers, ids, paths, hashes, versions), also inside a right-to-left language. */
  HY.shown = (text, opts) => {
    const s = String(text ?? '').replace(/\r\n/g, '\n'), out = HY.h('bdi', { class: 's-u' + (opts && opts.lines ? ' lines' : '') + (opts && opts.ltr ? ' ltr' : ''), dir: opts && opts.ltr ? 'ltr' : 'auto' });
    let last = 0;
    s.replace(HIDDEN, (ch, i) => {
      if (benign(s, i, ch)) return ch;
      if (i > last) out.append(s.slice(last, i));
      const code = cp(ch);
      out.append(HY.h('span', { class: 's-cc', role: 'img', 'aria-label': HY.t('cc.label', { code }) }, code));
      last = i + ch.length;
      return ch;
    });
    if (last < s.length) out.append(s.slice(last));
    return out;
  };
  /** Plain-text form of untrusted text, for places that take no elements (an <option>): every hidden or
   * direction-changing character is written as its code point in brackets, for example [U+202E], and line breaks
   * become a visible return sign. The caller isolates it (dir="auto"). */
  HY.plain = (text) => {
    const s = String(text ?? '').replace(/\r\n|\r|\n/g, ' ⏎ ');
    return s.replace(HIDDEN, (ch, i) => (benign(s, i, ch) ? ch : '[' + cp(ch) + ']'));
  };
  /** One-line form for lists: line breaks become a visible return sign. */
  HY.line = (text) => HY.shown(String(text ?? '').replace(/\r\n|\r|\n/g, ' ⏎ '));
})();
