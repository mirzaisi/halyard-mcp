// The hidden-character rule every Halyard card draws text with (the Send card's message and names, the chooser's
// chat names): the lines between the markers are app/ui/core.js's, unchanged (internal/card's tests compare them).
// halyard-mcp puts this file into a page where it says so (internal/card), inside the page's own script: one source,
// no build step.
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
  // Every character the rule above does not leave alone is drawn as a box with its code point, exactly as in
  // Halyard's window; the daemon refuses the worst ones outright (internal/draft.Refused).
  function boxes(s) { let n = 0; for (const m of String(s).matchAll(HIDDEN)) if (!benign(m.input, m.index, m[0])) n++; return n; }
  function render(el, s) {
    s = String(s); el.textContent = ""; let last = 0;
    for (const m of s.matchAll(HIDDEN)) {
      if (benign(s, m.index, m[0])) continue;
      if (m.index > last) el.append(s.slice(last, m.index));
      const b = document.createElement("span"); b.className = "cc";
      b.textContent = "U+" + m[0].codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
      el.append(b); last = m.index + m[0].length;
    }
    if (last < s.length) el.append(s.slice(last));
  }
  // render(), added after what el already holds
  function renderMore(el, s) { const t = document.createElement("span"); render(t, s); el.append(...t.childNodes); }
