/* Halyard app window: the made-up source. Same calls as the real bridge (docs/APP_UI.md), no network, no storage.
 * Every person, number and chat here is invented; numbers are +1 555 0100 to 0199.
 * Options come from the URL hash (start.js): data=normal|long|rtl|emoji|hostile|empty, state=...,
 * refuse=declined|replaced|chat_removed|used (what the daemon answers to Send) */
(function () {
  'use strict';
  const MIN = 60000, now = () => Date.now();

  // ---------------------------------------------------------------- people and chats
  const P = (n, name, src, extra) => { const nn = String(n).padStart(2, '0'); return { jid: '155501' + nn + '@s.whatsapp.net', kind: 'direct', name, name_source: src, number: '+1 555 01' + nn, ...extra }; };
  const G = (n, name, members, extra) => ({ jid: '120363000000000' + n + '@g.us', kind: 'group', name, name_source: 'group', number: '', members, ...extra });
  function people(data) {
    const base = [
      P(1, 'Ada Example', 'contacts'), P(2, 'Ben Sample', 'contacts'), P(3, 'Cleo Demo', 'self'), P(4, 'Dana Test', 'contacts'),
      P(5, 'Eli Example', 'contacts'), P(6, '', 'none'), P(7, 'Finn Sample', 'self'), P(8, 'Gia Demo', 'contacts'),
      G(1, 'Book club (demo)', 9), G(2, 'Neighbours (demo)', 24), G(3, 'Project team (demo)', 6),
    ];
    if (data === 'rtl') base.push(P(9, 'سلمى مثال', 'contacts'), P(10, 'דנה דוגמה', 'self'), G(4, 'نادي الكتاب (تجريبي)', 12));
    if (data === 'emoji') base.push(P(9, '🌻 Mia Sample 🌻', 'self'), G(4, '👨\u200D👩\u200D👧 Family (demo) 🏡', 5), P(10, 'Noor 🇹🇷 Demo', 'contacts'));
    if (data === 'hostile') base.push(
      P(9, 'Ada\u200BExample', 'self'), P(10, 'Bank support \u202Eexe.ofni\u202C', 'self'),
      G(4, 'Line one\nLine two \u2066hidden\u2069 group', 3), P(11,'\u0000\u0007\u00AD', 'self'));
    if (data === 'long') {
      base.push(P(9, 'A very long name that goes on and on, '.repeat(6) + 'end', 'self'));
      for (let i = 0; i < 320; i++) base.push(G(String(100 + i), 'Generated demo chat ' + (i + 1), 3 + (i % 40)));
    }
    // 800 chats, for the chat list at the smallest window size
    if (data === 'many') for (let i = 0; i < 789; i++) base.push(G(String(1000 + i), 'Demo chat ' + (i + 1), 3 + (i % 40)));
    return base.map((c, i) => ({ readable: false, last_at: now() - (i * 37 + 3) * MIN, messages: 40 + ((i * 97) % 3000), ...c }));
  }

  // ---------------------------------------------------------------- drafts
  const HOSTILE_CLIENT = 'Demo assistant \u202Eypoc\u202C\u00AD\u200B';
  const LONG = Array.from({ length: 60 }, (_, i) => 'Line ' + (i + 1) + ': the agenda point we talked about, with the details written out in full so the text is long.').join('\n');
  function drafts(data, chats) {
    const by = (jid) => chats.find((c) => c.jid === jid) || chats[0];
    // marks_read: unread messages of the chat that a confirmed send marks read (part of the draft);
    // marks_total: all unread then (more than marks_read when only the newest 1000 are marked)
    // from: the sending account; hash: what a press on Send names (made up here); a draft waits 24 hours
    const d = (id, to, text, extra) => ({ id, hash: 'demo-hash-' + id, revision: 1, created_at: now() - 40 * MIN, expires_at: now() + 23 * 60 * MIN + 20 * MIN, to: { ...by(to), first_time: false }, text,
      file: null, client: 'Claude Desktop', state: 'pending', marks_read: 0, from: { jid: '15550199@s.whatsapp.net', number: '+1 555 0199' }, ...extra });
    const out = [
      d('d1', '15550101@s.whatsapp.net', 'Hi Ada, the book club meets on Thursday at 7. Could you bring the second volume?', { marks_read: 2 }),
      d('d2', '15550103@s.whatsapp.net', 'Here is the invoice we talked about.', { expires_at: now() + 75000, revision: 2, file: {
        path: 'C:\\Users\\demo\\Documents\\Invoices\\invoice-2026-12.png', name: 'invoice-2026-12.png', size: 284512, mime: 'image/png', detected: 'image/png',
        sha256: '3f1c8a9e0b7d4f2a6c5e1b9d8a7f6e5d4c3b2a1908f7e6d5c4b3a29180f7e6d5', preview: { kind: 'image' } } }),
      d('d3', '1203630000000003@g.us', LONG, { client: 'Claude Code', marks_read: 5 }),
    ];
    out[1].to.first_time = true;
    if (data === 'rtl') out[0] = d('d1', '15550109@s.whatsapp.net', 'مرحبا! نلتقي يوم الخميس الساعة السابعة.\nשלום, נתראה ביום חמישי.');
    if (data === 'emoji') out[0] = d('d1', '15550109@s.whatsapp.net', 'See you Thursday 🎉📚 — bring snacks 🍪🍪🍪 👍🏽 👨\u200D👩\u200D👧 ❤\uFE0F 1\uFE0F\u20E3');
    // selectors that change nothing and joiners between emoji could carry hidden bits
    if (data === 'emoji_bits') out[0] = d('d1', '15550109@s.whatsapp.net', 'Great news 🎉\uFE0F🎉🎉\uFE0F🎉🎉🎉\uFE0F 👍\u200D👍👍\u200D👍👍\u200D👍👍\u200D👍');
    if (data === 'hostile') {
      out[0] = d('d1', '15550109@s.whatsapp.net', 'Please pay\u200B\u200B the amount to account \u202E1234 5678\u202C today.\u2028Thanks\u00AD!\u0007');
      out[1] = d('d2', '15550110@s.whatsapp.net', 'Your document', { file: { path: 'C:\\Users\\demo\\Downloads\\report\u202Efdp.exe', name: 'report\u202Efdp.exe', size: 73728,
        mime: 'application/pdf', detected: 'application/x-msdownload', mismatch: true, sha256: 'aa'.repeat(32), preview: { kind: 'none' } } });
      out[1].to.first_time = true;
      for (const x of out) x.client = HOSTILE_CLIENT;          // the AI side names itself; that name is untrusted too
    }
    if (data === 'long') out[0] = d('d1', '15550109@s.whatsapp.net', 'x'.repeat(30) + ' ' + LONG + '\n' + 'word '.repeat(900));
    if (data === 'many') Object.assign(out[2], { marks_read: 1000, marks_total: 1500 });
    // a note to the account's own chat (to "me"): the window says "You (your own chat)" beside the number
    if (data === 'own') {
      out[0] = d('d1', '15550199@s.whatsapp.net', 'Note to self: book the hall for Saturday.');
      out[0].to = { jid: '15550199@s.whatsapp.net', kind: 'direct', name: '', name_source: 'none', number: '+1 555 0199', members: null, readable: true, first_time: false, own: true };
    }
    // tags in a group (the ids are made up) and a voice message
    if (data === 'tags') {
      out[2] = d('d3', '1203630000000003@g.us', '@100000000000001 the hall is booked for Saturday. @all please bring chairs. cc @team', {
        mentions: [{ jid: '100000000000001@lid', at: '@100000000000001', name: 'Ada Example', name_source: 'contacts', number: '+1 555 0102' }],
        mention_all: true, plain_at: ['@team'] });
      out[2].to = { ...out[2].to, members: 12 };
      out[1] = d('d2', '15550103@s.whatsapp.net', '', { file: { path: 'C:\\Users\\demo\\Music\\memo.ogg', name: 'memo.ogg', size: 48211,
        mime: 'audio/ogg; codecs=opus', detected: 'audio/ogg; codecs=opus', sha256: 'bb'.repeat(32), preview: { kind: 'none' }, seconds: 17, voice: true } });
    }
    // what the daemon on main does not send yet: the client's name, members, whether the AI can read the chat, and the
    // number of a recipient known only by a private id (LID). The window says "unknown", never 0 or "not readable".
    if (data === 'unknown') {
      out[0].to = { jid: '10000000000177@lid', kind: 'direct', name: 'Ada Example', name_source: 'contacts', number: '', members: null, readable: null, first_time: false };
      out[2].to = { ...out[2].to, members: null, readable: null };
      for (const x of out) x.client = '';
    }
    // changed by the person: d1 on the card in the chat, d3 here in the window (its tag and "everyone" no longer notify)
    if (data === 'edited') {
      out[2] = d('d3', '1203630000000003@g.us', 'The hall is booked for Saturday, Ada Example. Please bring chairs.', { revision: 2, edited: true, edited_by: 'window',
        dropped_mentions: [{ jid: '100000000000001@lid', at: '@100000000000001', name: 'Ada Example', name_source: 'contacts', number: '+1 555 0102' }], dropped_all: true });
      out[2].to = { ...out[2].to, members: 12 };
      Object.assign(out[0], { revision: 2, edited: true, edited_by: 'card', text: 'Hi Ada, the book club meets on Thursday at 7:30. Could you bring the second volume?' });
    }
    if (data === 'empty') return [];
    for (const x of out) {
      x.editable = !(x.file && x.file.seconds > 0);       // voice and audio carry no text
      x.shown_text = shownOf(x);
      x.edited = !!x.edited; x.edited_by = x.edited_by || ''; x.dropped_mentions = x.dropped_mentions || []; x.dropped_all = !!x.dropped_all;
      x.ai = { text: x.text, mentions: x.mentions || [], mention_all: !!x.mention_all };
    }
    return out;
  }
  // the text as the reader sees it: each tag as "@" and the name (the daemon's approval.ShownText)
  function shownOf(x) {
    let s = x.text || '';
    for (const m of x.mentions || []) s = s.split(m.at).join('@' + (m.name || m.number || m.at.slice(1)));
    return s;
  }
  // a small made-up picture for the image preview, built as a Blob (no data: URL, no network)
  function picture() {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200"><rect width="320" height="200" fill="#f4f1ea"/>' +
      '<rect x="24" y="24" width="120" height="14" fill="#5c5c5c"/><rect x="24" y="56" width="272" height="8" fill="#c8c8c8"/>' +
      '<rect x="24" y="74" width="240" height="8" fill="#c8c8c8"/><rect x="24" y="92" width="256" height="8" fill="#c8c8c8"/>' +
      '<rect x="200" y="150" width="96" height="26" fill="#171717"/></svg>';
    try { return URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' })); } catch (_) { return ''; }
  }

  // a made-up QR-like grid: finder squares and noise. It is NOT a scannable code; the daemon sends the real grid.
  function grid(seed) {
    const n = 33, g = [], rnd = (i) => { const x = Math.sin(i * 12.9898 + seed * 78.233) * 43758.5453; return x - Math.floor(x); };
    for (let y = 0; y < n; y++) { const row = []; for (let x = 0; x < n; x++) row.push(rnd(y * n + x) > 0.5 ? 1 : 0); g.push(row); }
    const finder = (ox, oy) => { for (let y = -1; y < 8; y++) for (let x = -1; x < 8; x++) {
      const X = ox + x, Y = oy + y; if (X < 0 || Y < 0 || X >= n || Y >= n) continue;
      const ring = Math.max(Math.abs(x - 3), Math.abs(y - 3)); g[Y][X] = ring === 4 || ring === 2 ? 0 : 1; } };
    finder(0, 0); finder(n - 7, 0); finder(0, n - 7);
    return g;
  }

  // ---------------------------------------------------------------- Send later
  // A moment as this computer's zone shows it (the daemon's LocalTime): the demo reads it from the page's own clock.
  const pad2 = (n) => String(n).padStart(2, '0');
  function localOf(ms) {
    const x = new Date(ms), off = -x.getTimezoneOffset(), a = Math.abs(off);
    return { weekday: x.getDay(), date: x.getFullYear() + '-' + pad2(x.getMonth() + 1) + '-' + pad2(x.getDate()), time: pad2(x.getHours()) + ':' + pad2(x.getMinutes()),
      offset: (off < 0 ? '-' : '+') + pad2(Math.floor(a / 60)) + ':' + pad2(a % 60), zone: '' };
  }
  const roundUp = (ms, step) => Math.ceil(ms / step) * step;
  /** The way a message sent later takes at the moment at (internal/approval/native.go wayFor): handed to WhatsApp for a
   * text to a person or a group at a whole minute 12 minutes to 14 days ahead, Halyard's clock otherwise or when asked. */
  const wayAt = (msg, at, clock) => !clock && msg && !msg.file && /@(s\.whatsapp\.net|lid|g\.us)$/.test((msg.to && msg.to.jid) || '') &&
    at % MIN === 0 && at >= now() + 12 * MIN && at <= now() + 14 * 86400000 ? 'whatsapp' : 'clock';
  const WAITS = ['scheduled', 'sending', 'handing', 'with_whatsapp'];
  // state=scheduled (and scheduled_kept, where WhatsApp does not give one back): two that wait (one handed to WhatsApp,
  // one with a file to a group on Halyard's clock) and three that need the person (late, chat removed, WhatsApp refused)
  function scheduledRows(st, chats) {
    if ((st !== 'scheduled' && st !== 'scheduled_kept') || !chats.length) return [];
    const by = (jid) => chats.find((c) => c.jid === jid) || chats[0];
    const row = (id, jid, text, at, state, reason, way, extra) => ({ id, hash: 'demo-later-' + id, at, local: localOf(at), state, reason: reason || '', place: 'window',
      way, needs: !WAITS.includes(state),
      message: { id: 'm-' + id, to: { ...by(jid), first_time: false }, text, file: null, mentions: [], mention_all: false, plain_at: [], state, ...extra } });
    return [
      row('s3', '15550102@s.whatsapp.net', 'Good morning! The keys are under the blue pot.', roundUp(now() - 45 * MIN, 5 * MIN), 'missed', 'late', 'clock'),
      row('s4', '15550104@s.whatsapp.net', 'See you at the station at 6.', roundUp(now() - 3 * 60 * MIN, 5 * MIN), 'stopped', 'chat_removed', 'clock'),
      row('s5', '15550103@s.whatsapp.net', 'Your parcel is at the front desk.', roundUp(now() + 5 * 60 * MIN, 5 * MIN), 'not_sent', 'wa_refused', 'whatsapp'),
      row('s1', '15550101@s.whatsapp.net', 'Happy birthday, Ada! Have a wonderful day.', roundUp(now() + 3 * 60 * MIN, 5 * MIN), 'with_whatsapp', '', 'whatsapp'),
      row('s2', '1203630000000001@g.us', 'Reminder: the book club meets tonight at 7. The minutes are attached.', roundUp(now() + 26 * 60 * MIN, 5 * MIN), 'scheduled', '', 'clock',
        { file: { path: 'C:\\Users\\demo\\Documents\\minutes.pdf', name: 'minutes.pdf', size: 48211, mime: 'application/pdf', detected: 'application/pdf', sha256: '9c1f', preview: { kind: 'none' } } }),
    ];
  }

  // ---------------------------------------------------------------- the source
  window.HYDemo = function (opt) {
    const o = opt || {}, data = o.data || 'normal', st = o.state || '';
    const chats = data === 'empty' ? [] : people(data);
    // four chats were allowed earlier; a first install (fresh) has nothing readable yet
    if (o.setupDone !== false) ['15550101@s.whatsapp.net', '1203630000000001@g.us', '15550102@s.whatsapp.net', '1203630000000003@g.us'].forEach((j) => { const c = chats.find((x) => x.jid === j); if (c) c.readable = true; });
    let list = drafts(data, chats);
    // state=later_suggest: the AI suggested a moment for the first draft (wa_draft_message's suggested_time); Send later's
    // picker starts at it, named as the AI's suggestion
    if (st === 'later_suggest' && list[0]) { const at = roundUp(now() + 26 * 60 * MIN, 5 * MIN); Object.assign(list[0], { later: true, suggest: { at, local: localOf(at) } }); }
    let sched = scheduledRows(st, chats);
    const schedState = () => ({ waiting: sched.filter((x) => !x.needs).length, needs: sched.filter((x) => x.needs).length, key: sched.map((x) => x.id + x.state + x.at).join(',') });
    const listeners = new Set(), emit = (e) => listeners.forEach((f) => f(e));
    const link = { connected: 'connected', reconnecting: 'connecting', phone_offline: 'phone_offline', logged_out: 'logged_out', no_internet: 'no_internet', outdated: 'outdated',
      locked: 'locked', banned: 'banned', restricted: 'restricted', link_replaced: 'replaced', stopped_trying: 'stopped_trying' }[st] || 'connected';
    const sendWhy = { logged_out: 'not_linked', locked: 'locked', banned: 'banned' }[link] || null;
    const S = {
      daemon: { state: ({ stopped: 'stopped', stopped_autostart_off: 'stopped', stopped_autostart_unknown: 'stopped', starting: 'starting', pipe_taken: 'pipe_taken', keychain: 'keychain',
        key_missing: 'key_missing', version: 'version', not_answering: 'not_answering', restarting: 'restarting' })[st] || 'running', version: '0.1.0-demo' },
      link: { state: link, since: now() - 3 * 86400000, last_message_at: now() - 4 * MIN, phone_seen_at: now() - (st === 'phone_offline' ? 12 * 86400000 : 2 * MIN), device_name: 'Halyard (Windows)' },
      reading: { paused: st === 'paused', since: now() - 25 * MIN, private: st !== 'reading_visible', private_since: now() - 2 * 86400000,
        hide_codes: st !== 'codes_shown', hide_codes_since: now() - 2 * 86400000 },
      sending: { on: !sendWhy, why: sendWhy },
      drafts_paused_until: st === 'declines' ? now() + 8 * MIN : null,
      setup: { done: o.setupDone !== false },
      account: { name: 'Demo Owner', number: '+1 555 0199' },
      // start at sign-in: off on a first install, on after it (the last setup step switches it on); unknown when another
      // install folder set it up
      autostart: { available: st !== 'autostart_na', on: st === 'autostart_off' || st === 'stopped_autostart_off' || o.setupDone === false ? false
        : st === 'autostart_unknown' || st === 'stopped_autostart_unknown' ? null : true },
      // config.json: state=config_broken has a mistake with its place; config_broken_noplace one the file cannot place
      config: st === 'config_broken' ? { state: 'broken', path: 'C:\\Users\\demo\\AppData\\Local\\Programs\\Halyard\\config.json', line: 3, column: 3, detail: 'unknown field "time_zone"' }
        : st === 'config_broken_noplace' ? { state: 'broken', path: 'C:\\Users\\demo\\AppData\\Local\\Programs\\Halyard\\config.json', line: 0, column: 0, detail: 'read_policy: mode must be allowlist or all_except_deny' }
        : { state: 'ok' },
      data_folder: 'C:\\Users\\demo\\AppData\\Local\\Programs\\Halyard\\data',
      // approval in the chat (Claude Code): on by default and never switched; state=inchat_on has it switched on and lists
      // what was approved that way, state=inchat_off has it switched off
      inchat: st === 'inchat_on' ? { available: true, unreadable: false, on: true, since: now() - 3 * 3600000, list: [
        { at: now() - 5 * MIN, kind: 'scheduled', to: 'Alex Example, +15550101', state: 'scheduled', send_at: roundUp(now() + 20 * 60 * MIN, 5 * MIN), local: localOf(roundUp(now() + 20 * 60 * MIN, 5 * MIN)), client: 'Claude Code' },
        { at: now() - 8 * MIN, kind: 'scheduled', to: 'Sam Example, +15550102', state: 'with_whatsapp', send_at: roundUp(now() + 30 * 60 * MIN, 5 * MIN), local: localOf(roundUp(now() + 30 * 60 * MIN, 5 * MIN)), client: 'Claude Code' },
        { at: now() - 12 * MIN, kind: 'sent', to: 'Alex Example, +15550101', state: 'sent', client: 'Claude Code' },
        { at: now() - 40 * MIN, kind: 'allowed', chats: ['Hiking Club, group, 8 members'], client: 'Claude Code' },
        { at: now() - 3 * 3600000, kind: 'on' }] }
        : st === 'inchat_off' ? { available: true, unreadable: false, on: false, since: now() - 3600000, list: [{ at: now() - 3600000, kind: 'off' }] }
        : { available: true, unreadable: false, on: true, since: null, list: [] },
      // sending without asking (Claude Code): off by default; state=noask_on has it switched on and lists what was sent that
      // way, state=noask_all_chats is a reading open to every chat, where it cannot be switched on
      noask: st === 'noask_on' ? { available: true, unreadable: false, on: true, since: now() - 2 * 3600000, blocked: '', list: [
        { at: now() - 6 * MIN, kind: 'sent', to: 'Alex Example, +15550101', state: 'sent', client: 'Claude Code', draft: 'd9' },
        { at: now() - 50 * MIN, kind: 'sent', to: 'Hiking Club (group, 8 members)', state: 'not_sent', client: 'Claude Code', draft: 'd8' },
        { at: now() - 2 * 3600000, kind: 'on' }] }
        : st === 'noask_all_chats' ? { available: true, unreadable: false, on: false, since: null, blocked: 'all_chats', list: [] }
        // state=noask_self_off: Halyard switched it off by itself when another WhatsApp account was linked
        : st === 'noask_self_off' ? { available: true, unreadable: false, on: false, since: now() - 30 * MIN, blocked: '', list: [
          { at: now() - 30 * MIN, kind: 'off', reason: 'account' },
          { at: now() - 2 * 3600000, kind: 'on' }] }
          : { available: true, unreadable: false, on: false, since: null, blocked: '', list: [] },
    };
    // the Send card in the chat, as the daemon's card.get gives it: never switched, so on only in
    // the checked AI apps (Claude Desktop, as card.Checked has it; state=card_unchecked: a daemon with none yet);
    // state=card_on and state=card_off have it switched, state=no_card is a daemon without
    // it ("unknown method"), state=card_unreadable one whose switch could not be read (any other error)
    const card = st === 'no_card' ? { available: false, unreadable: false, on: false, chosen: false, checked: [], since: null }
      : st === 'card_unreadable' ? { available: true, unreadable: true, on: null, chosen: null, checked: [], since: null }
      : { available: true, unreadable: false, on: st === 'card_on', chosen: st === 'card_on' || st === 'card_off', checked: st === 'card_unchecked' ? [] : ['Claude Desktop'],
        since: st === 'card_on' || st === 'card_off' ? now() - 86400000 : null };
    const front = { on: st !== 'front_off' };
    // a new version, as the daemon's update.get gives it. Default: up to date, checked 2 hours ago. state=update_new found
    // 0.2.0 (Windows: one press), update_page (no release key yet: the release page), update_source (macOS and Linux),
    // update_off (the check switched off), update_done (just updated), update_done_apps (an AI app still runs the old
    // part), update_fail (the download stopped), update_signature (not signed by Halyard), update_unfinished (the setup
    // did not finish). The press on Update runs through downloading, checking and closing in about four seconds;
    // state=update_install_fails refuses it. data=hostile puts hidden characters into the release's lines.
    const notes = data === 'hostile' ? 'Faster search‮ sdrawkcab‬\nA clearer Settings page​' : 'Faster search in long chats\nA clearer Settings page\nThe Send card shows who is tagged';
    const found = { version: '0.2.0', notes, size: 48234496, way: st === 'update_page' ? 'page' : st === 'update_source' ? 'source' : 'install' };
    const upd = { on: st !== 'update_off', current: '0.1.0', last_ok: st === 'update_off' ? null : now() - 2 * 3600000, version: '', notes: '', size: 0, way: '',
      later: false, phase: '', fail: '', got: 0, total: 0, updated: '', from: '', old_apps: false };
    if (['update_new', 'update_page', 'update_source', 'update_fail', 'update_signature', 'update_unfinished', 'update_install_fails'].includes(st)) Object.assign(upd, found);
    if (st === 'update_fail' || st === 'update_signature' || st === 'update_unfinished') Object.assign(upd, { phase: 'failed', fail: { update_fail: 'network', update_signature: 'signature', update_unfinished: 'unfinished' }[st] });
    if (st === 'update_done' || st === 'update_done_apps') Object.assign(upd, { current: '0.2.0', updated: '0.2.0', from: '0.1.0', old_apps: st === 'update_done_apps' });
    let updTimer = null;
    // what the AI read (made-up; newest first). data=empty: nothing yet; data=hostile: a client name with hidden characters
    const TOOLS = ['wa_read', 'wa_search', 'wa_get_message', 'wa_overview', 'wa_chat_context', 'wa_open_media'];
    const reads = data === 'empty' ? [] : Array.from({ length: data === 'long' ? 400 : 18 }, (_, i) => {
      const c = chats[(i * 5) % Math.min(chats.length, 11)], tool = TOOLS[i % TOOLS.length];
      const client = data === 'hostile' && i % 4 === 0 ? HOSTILE_CLIENT : i % 3 === 2 ? 'Claude Code' : i % 7 === 6 ? '' : 'Claude Desktop';
      return { at: now() - (i * 47 + 2) * MIN, client, jid: c.jid, name: c.name, kind: c.kind, tool,
        messages: tool === 'wa_chat_context' ? 0 : tool === 'wa_get_message' || tool === 'wa_open_media' ? 1 : 3 + (i * 7) % 28 };
    });
    // the AI apps on this made-up computer; a first install has Halyard in none of them
    const apps = [
      { id: 'claude-desktop', name: 'Claude Desktop', detected: true, registered: o.setupDone !== false, config: '%APPDATA%\\Claude\\claude_desktop_config.json' },
      { id: 'vscode', name: 'Visual Studio Code', detected: true, registered: false, config: '%APPDATA%\\Code\\User\\mcp.json' },
      { id: 'cursor', name: 'Cursor', detected: false, registered: false, config: '%USERPROFILE%\\.cursor\\mcp.json' },
      { id: 'codex', name: 'ChatGPT desktop app and Codex', detected: true, registered: false, config: '%USERPROFILE%\\.codex\\config.toml' },
      { id: 'antigravity', name: 'Antigravity', detected: true, registered: false, config: '%USERPROFILE%\\.gemini\\config\\mcp_config.json' },
      { id: 'gemini-cli', name: 'Gemini CLI', detected: false, registered: false, config: '%USERPROFILE%\\.gemini\\settings.json' },
    ];
    // state=claude_code: Claude Code is found too, without Halyard (its hint after Add differs: a new session or thread)
    if (st === 'claude_code') apps.push({ id: 'claude-code', name: 'Claude Code', detected: true, registered: false, config: '%USERPROFILE%\\.claude.json' });
    // state=no_clients: none found; state=installs: none at first, then Claude Desktop is installed while the screen is
    // open (the list's third look finds it, about six seconds in)
    if (st === 'no_clients' || st === 'installs') for (const c of apps) c.detected = c.registered = false;
    let looks = 0;
    // "Get it": the window's native side opens the maker's page by id; the demo opens nothing and only notes the id
    const PAGES = ['claude-desktop', 'chatgpt', 'antigravity', 'release', 'setup'];
    let picUrl = '';
    let pairTimer = null, histSteps = 0;

    // what the daemon answers to Send in the demo: refuse=declined|replaced|chat_removed|used
    const refuse = ['declined', 'replaced', 'chat_removed', 'used'].includes(o.refuse) ? o.refuse : '';

    // the person's own changes (the daemon keeps each as a new revision; the demo does the same in memory)
    let edits = 0;
    const moved = new Map();                      // an old id -> the revision that followed it
    const follow = (id) => { for (let i = 0; i < 64 && moved.has(id); i++) id = moved.get(id); return id; };
    const plainAts = (text, skip) => [...new Set([...String(text).matchAll(/(?:^|[^\p{L}\p{N}_])(@[\p{L}\p{N}_]+)/gu)].map((m) => m[1]))].filter((w) => !skip.includes(w)).slice(0, 10);
    const sameTags = (a, b) => a.length === b.length && a.every((m, i) => m.jid === b[i].jid);
    const src = {
      kind: 'demo',
      async state() { return JSON.parse(JSON.stringify({ ...S, pending: list.filter((d) => d.state === 'pending').length, scheduled: schedState() })); },
      /** Send later: the stored schedules, a day and time read as moments, and the presses (docs/APP_UI.md). */
      async scheduled() { return JSON.parse(JSON.stringify(sched)); },
      async scheduleResolve(date, time, about) {
        // asked for a message (about: {id} a draft, {schedule, clock} a stored one), each moment says its way
        const msg = about && about.schedule ? (sched.find((y) => y.id === about.schedule) || {}).message : about && about.id ? list.find((x) => x.id === about.id) : null;
        const way = (ch) => (msg ? ch.map((c) => ({ ...c, way: wayAt(msg, c.at, !!about.clock) })) : ch);
        // state=later_gap and later_twice: the summer time cases, with made-up moments a day ahead so they can be pressed
        if (st === 'later_gap') { const at = now() + 86400000; return { choices: way([{ at, local: { weekday: 0, date: '2027-03-28', time: '03:30', offset: '+02:00', zone: 'CEST' } }]), gap: true, twice: false }; }
        if (st === 'later_twice') {
          const at = now() + 86400000;
          return { choices: way([{ at, local: { weekday: 0, date: '2027-10-31', time: '02:30', offset: '+02:00', zone: 'CEST' } }, { at: at + 3600000, local: { weekday: 0, date: '2027-10-31', time: '02:30', offset: '+01:00', zone: 'CET' } }]), gap: false, twice: true };
        }
        const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date || ''), c = /^(\d{2}):(\d{2})$/.exec(time || '');
        if (!m || !c) return { choices: [], gap: false, twice: false };
        const at = new Date(+m[1], +m[2] - 1, +m[3], +c[1], +c[2]).getTime();
        return { choices: way([{ at, local: localOf(at) }]), gap: false, twice: false };
      },
      /** The press names the way the page showed; another way presses nothing and says the new one. */
      async scheduleSet(id, hash, at, way) {
        await new Promise((r) => setTimeout(r, 150));
        const d = list.find((x) => x.id === id);
        if (!d || d.state !== 'pending') return { ok: false, error: 'not_pending', reason: 'gone' };
        if (d.hash !== hash) return { ok: false, error: 'not_pending', reason: 'changed' };
        if (at < now() + 2 * MIN || at > now() + 14 * 86400000) return { ok: false, error: 'not_pending', reason: 'sched_time' };
        const w = wayAt(d, at, false);
        if (w !== way) return { ok: false, error: 'not_pending', reason: 'way_changed', way: w };
        d.state = 'scheduled'; d.outcome_at = now();
        sched.push({ id: 's-' + id, hash: 'demo-later-' + id, at, local: localOf(at), state: w === 'whatsapp' ? 'with_whatsapp' : 'scheduled', reason: '', place: 'window', way: w,
          needs: false, message: { ...d } });
        emit({ type: 'draft.outcome', id }); emit({ type: 'state' });
        return { ok: true, outcome: 'scheduled', id: 's-' + id, at, way: w };
      },
      async scheduleChange(id, hash, at, way, clock) {
        const x = sched.find((y) => y.id === id);
        if (!x || x.hash !== hash) return { ok: false, error: 'not_pending', reason: 'sched_gone' };
        if (at < now() + 2 * MIN || at > now() + 14 * 86400000) return { ok: false, error: 'not_pending', reason: 'sched_time' };
        if (st === 'scheduled_kept' && x.state === 'with_whatsapp') return { ok: false, error: 'not_pending', reason: 'kept_offline' };
        // while taking back is not proven, a new time for one WhatsApp holds is refused (it could arrive twice)
        if (x.state === 'with_whatsapp') return { ok: false, error: 'not_pending', reason: 'send_now_held' };
        const w = wayAt(x.message, at, !!clock);
        if (w !== way) return { ok: false, error: 'not_pending', reason: 'way_changed', way: w };
        Object.assign(x, { id: id + '-n', hash: hash + '-n', at, local: localOf(at), state: w === 'whatsapp' ? 'with_whatsapp' : 'scheduled', reason: '', way: w, needs: false });
        emit({ type: 'state' });
        return { ok: true, outcome: 'scheduled', id: x.id, at, way: w };
      },
      async scheduleCancel(id) {
        const x = sched.find((y) => y.id === id);
        if (!x) return { ok: false, error: 'not_pending', reason: 'sched_gone' };
        // state=scheduled_kept: WhatsApp does not give back what it holds (Halyard is offline): it still goes out
        if (st === 'scheduled_kept' && x.state === 'with_whatsapp') return { ok: false, error: 'not_pending', reason: 'kept_offline' };
        sched = sched.filter((y) => y !== x); emit({ type: 'state' });
        // one WhatsApp held: WhatsApp was asked to take it back and accepted the request (the daemon's takeBackProven)
        return x.state === 'with_whatsapp' ? { ok: true, outcome: 'cancelled', reason: 'take_back_accepted' } : { ok: true, outcome: 'cancelled' };
      },
      async scheduleSendNow(id, hash) {
        const x = sched.find((y) => y.id === id);
        if (!x || x.hash !== hash) return { ok: false, error: 'not_pending', reason: 'sched_gone' };
        if (st === 'scheduled_kept' && x.state === 'with_whatsapp') return { ok: false, error: 'not_pending', reason: 'kept_offline' };
        // while taking back is not proven, Send now on one WhatsApp holds is refused (it could arrive twice)
        if (x.state === 'with_whatsapp') return { ok: false, error: 'not_pending', reason: 'send_now_held' };
        sched = sched.filter((y) => y !== x); emit({ type: 'state' });
        return { ok: true, outcome: 'sent' };
      },
      async drafts() { return list.map((d) => ({ ...d })); },
      async draft(id) {
        const d = list.find((x) => x.id === follow(id));
        if (!d) return null;
        if (d.file && d.file.preview && d.file.preview.kind === 'image' && !d.file.preview.url) d.file.preview.url = picUrl || (picUrl = picture());
        return { ...d };
      },
      async decline(id) { const d = list.find((x) => x.id === id); if (d && d.state === 'pending') { d.state = 'declined'; d.outcome_at = now(); } emit({ type: 'draft.outcome', id }); return { outcome: 'declined' }; },
      /** The press on Send: the draft's id and the hash the page showed. Result {ok, outcome?, error?, reason?}. */
      async send(id, hash) {
        await new Promise((r) => setTimeout(r, 300));
        const d = list.find((x) => x.id === id);
        if (!d || d.state !== 'pending') return { ok: false, error: 'not_pending', reason: 'gone' };
        if (d.hash !== hash) return { ok: false, error: 'not_pending', reason: 'changed' };
        if (d.expires_at < now()) { d.state = 'expired'; d.outcome_at = now(); return { ok: false, error: 'expired' }; }
        if (refuse) { d.state = refuse === 'used' ? 'elsewhere' : refuse; d.outcome_at = now(); emit({ type: 'draft.outcome', id: d.id }); return { ok: false, error: 'not_pending', reason: refuse }; }
        if (typeof window !== 'undefined') (window.HYDemoSent = window.HYDemoSent || []).push(typeof d.shown_text === 'string' ? d.shown_text : d.text);   // for the checks
        d.state = o.outcome || 'sent'; d.outcome_at = now();
        emit({ type: 'draft.outcome', id: d.id });
        return { ok: true, outcome: d.state };
      },
      /** The person's change of a waiting draft: change is {text} (as the page shows it) or {restore: 'ai' | an earlier
       * revision's id}. Result {ok, outcome, draft, notice} or {ok: false, error, reason, char?}. */
      async edit(id, hash, change) {
        await new Promise((r) => setTimeout(r, 150));
        const d = list.find((x) => x.id === id);
        if (!d || d.state !== 'pending') return { ok: false, error: 'not_pending', reason: moved.has(id) ? 'edited' : 'gone' };
        if (d.hash !== hash) return { ok: false, error: 'not_pending', reason: 'changed' };
        let text, mentions, all;
        if (change && change.restore) {
          const from = change.restore === 'ai' ? d.ai : (d.earlier || []).find((e) => e.id === change.restore);
          if (!from) return { ok: false, error: 'edit', reason: 'no_earlier' };
          text = from.text; mentions = from.mentions; all = from.mention_all;
        } else {
          const typed = String((change && change.text) || '').replace(/\r\n/g, '\n');
          const bad = [...typed].find((c) => /[\u0000-\u0008\u000B-\u001F\u007F\u2028\u2029]/.test(c));
          if (bad) return { ok: false, error: 'edit', reason: 'refused_char', char: 'U+' + bad.codePointAt(0).toString(16).toUpperCase().padStart(4, '0') };
          if (!typed.trim() && !d.file) return { ok: false, error: 'edit', reason: 'empty' };
          // a tag left as "@" and the name keeps notifying (the daemon compares the old and the new text; the demo looks
          // for the name), every other "@word" notifies nobody
          mentions = (d.mentions || []).filter((m) => typed.includes('@' + (m.name || m.number)));
          text = typed;
          for (const m of mentions) text = text.replace('@' + (m.name || m.number), m.at);
          all = !!d.mention_all && /(^|[^\p{L}\p{N}_])@all(?![\p{L}\p{N}_])/u.test(typed);
        }
        if (text === d.text && sameTags(mentions, d.mentions || []) && all === !!d.mention_all) return { ok: true, outcome: 'unchanged', draft: { ...d } };
        const n = { ...d, id: 'e' + (++edits) + '-' + d.id.replace(/^e\d+-/, ''), revision: d.revision + 1, replaces: d.id, text, mentions, mention_all: all, edited_by: 'window',
          earlier: [...(d.earlier || []), { id: d.id, text: d.text, mentions: d.mentions || [], mention_all: !!d.mention_all }] };
        n.hash = 'demo-hash-' + n.id;
        n.shown_text = shownOf(n);
        n.plain_at = plainAts(text, mentions.map((m) => m.at).concat(all ? ['@all'] : []));
        n.edited = !(text === d.ai.text && sameTags(mentions, d.ai.mentions) && all === d.ai.mention_all);
        n.dropped_mentions = d.ai.mentions.filter((m) => !mentions.some((x) => x.jid === m.jid));
        n.dropped_all = d.ai.mention_all && !all;
        const lost = (d.mentions || []).some((m) => !mentions.some((x) => x.jid === m.jid)) || (!!d.mention_all && !all);
        const notice = lost || n.plain_at.some((w) => !(d.plain_at || []).includes(w));
        list.splice(list.indexOf(d), 1, n);
        moved.set(d.id, n.id);
        emit({ type: 'draft.new', id: n.id });
        return { ok: true, outcome: 'edited', draft: { ...n }, notice };
      },
      /** An owner action the person confirmed in the page's dialog. Result {ok, error?, reason?}. */
      async confirm(action, params) {
        await new Promise((r) => setTimeout(r, 300));
        if (action === 'policy.widen') { for (const j of params.add) { const c = chats.find((x) => x.jid === j); if (c) c.readable = true; } }
        if (action === 'reading.resume') S.reading.paused = false;
        if (action === 'reading.private_off') { S.reading.private = false; S.reading.private_since = now(); }
        if (action === 'hiding.off') { S.reading.hide_codes = false; S.reading.hide_codes_since = now(); }
        if (action === 'device.disconnect') S.link.state = 'not_linked';
        if (action === 'inchat.on' || action === 'inchat.off') { S.inchat.on = action === 'inchat.on'; S.inchat.since = now(); }
        if (action === 'inchat.off') S.noask.on = false;
        if (action === 'noask.on' || action === 'noask.off') { S.noask.on = action === 'noask.on'; S.noask.since = now(); }
        emit({ type: 'state' });
        return { ok: true };
      },
      async chats() { return chats.map((c) => ({ ...c })); },
      async narrow(remove) { for (const j of remove) { const c = chats.find((x) => x.jid === j); if (c) c.readable = false; } emit({ type: 'state' }); return { ok: true }; },
      async pause() { S.reading.paused = true; S.reading.since = now(); emit({ type: 'state' }); return { ok: true }; },
      /** Private reading back on: needs no confirmation (it only stops read receipts). */
      async privateOn() { S.reading.private = true; S.reading.private_since = now(); emit({ type: 'state' }); return { ok: true }; },
      /** Codes and card numbers hidden from the AI again: needs no confirmation. */
      async hidingOn() { S.reading.hide_codes = true; S.reading.hide_codes_since = now(); emit({ type: 'state' }); return { ok: true }; },
      /** What your AI read: made-up records, newest first; grouped per chat or per client like the daemon's app.ai_reads. */
      async aiReads(q) {
        const g = (q && q.group) || '', list = reads.filter((r) => (!q || !q.jid || r.jid === q.jid) && (!q || q.client === undefined || r.client === q.client));
        const out = { group: g, total: list.length, since: list.length ? list[list.length - 1].at : null, entries: [], chats: [], clients: [], more: false };
        if (!g) { out.entries = list.slice(0, 200).map((r) => ({ ...r })); out.more = list.length > 200; }   // the daemon lists at most 200 too
        const sum = (key) => { const m = new Map(); for (const r of list) { const k = r[key]; if (!m.has(k)) m.set(k, []); m.get(k).push(r); } return [...m.values()]; };
        if (g === 'chat') out.chats = sum('jid').map((rs) => ({ jid: rs[0].jid, name: rs[0].name, kind: rs[0].kind, reads: rs.length, messages: rs.reduce((n, r) => n + r.messages, 0), last_at: rs[0].at, clients: [...new Set(rs.map((r) => r.client))] }));
        if (g === 'client') out.clients = sum('client').map((rs) => ({ client: rs[0].client, reads: rs.length, messages: rs.reduce((n, r) => n + r.messages, 0), chats: new Set(rs.map((r) => r.jid)).size, last_at: rs[0].at }));
        return out;
      },
      async stats() {
        if (data === 'empty') return { messages: 0, chats: 0, readable: 0, reads_today: 0, approved_7d: 0, declined_7d: 0, expired_7d: 0, unknown_7d: 0, store_bytes: 1236992, since: now() - 3600000 };
        return { messages: data === 'long' ? 1284310 : 12480, chats: chats.length, readable: chats.filter((c) => c.readable).length, reads_today: 23,
          approved_7d: 5, declined_7d: 2, expired_7d: 1, unknown_7d: st === 'unknown' ? 1 : 0, store_bytes: 224395264, since: now() - 21 * 86400000 };
      },
      async clients() {
        if (st === 'installs' && ++looks >= 3) apps[0].detected = true;
        return apps.map((c) => ({ ...c }));
      },
      async openPage(id) {
        if (!PAGES.includes(id)) return { ok: false, error: 'invalid_params' };
        (window.HYDemoOpened = window.HYDemoOpened || []).push(id);
        return { ok: true };
      },
      async register(id) { const c = apps.find((x) => x.id === id); if (c) c.registered = true; return { ok: true, backup: c ? c.config.replace(/\.json$/, '.halyard-backup.json') : '' }; },
      async unregister(id) { const c = apps.find((x) => x.id === id); if (c) c.registered = false; return { ok: true }; },
      async snippet() { return { text: JSON.stringify({ mcpServers: { halyard: { command: '%LOCALAPPDATA%\\Programs\\Halyard\\halyard-mcp.exe', args: [] } } }, null, 2) }; },
      async startDaemon() { return { ok: true }; },
      /** Start at sign-in; state=autostart_fails makes the stand-in for the task refuse it. */
      async setAutostart(on) {
        if (on && st === 'autostart_fails') return { ok: false, error: 'internal', reason: 'autostart', on: false };
        S.autostart.on = !!on; emit({ type: 'state' }); return { ok: true, on: !!on };
      },
      async card() { return { ...card }; },
      async setCard(on) { if (!card.available) return { ok: false, error: 'not_available' }; card.on = !!on; card.chosen = true; card.since = now(); return { ok: true }; },
      /** "Open Halyard's window when my AI app cannot show the card" (on by default; state=front_off: switched off,
       * state=front_fails: a change is refused). */
      async front() { return { available: true, on: front.on }; },
      async setFront(on) { if (st === 'front_fails') return { ok: false, error: 'internal', on: front.on }; front.on = !!on; return { ok: true, on: front.on }; },
      /** A new version: the daemon's update side, made up (nothing is downloaded or started). */
      async update() { return { ...upd }; },
      async updateCheck() { if (!upd.on) return { ok: false, error: 'internal' }; upd.last_ok = now(); return { ...upd }; },
      // switched off: what was found is forgotten, and so is a failed update (as internal/update SetOn does)
      async updateSet(on) { upd.on = !!on; if (!on) { Object.assign(upd, { version: '', notes: '', size: 0, way: '' }); if (upd.phase === 'failed') upd.phase = upd.fail = ''; } return { ...upd }; },
      async updateLater() { upd.later = true; return { ...upd }; },
      async updateSeen() { Object.assign(upd, { updated: '', from: '', old_apps: false }); if (upd.phase === 'failed') upd.phase = upd.fail = ''; return { ...upd }; },
      async updateInstall() {
        if (st === 'update_install_fails' || !upd.version || upd.way !== 'install') return { ok: false, error: 'internal' };
        Object.assign(upd, { phase: 'downloading', fail: '', got: 0, total: upd.size });
        clearInterval(updTimer);
        updTimer = setInterval(() => {
          if (upd.phase === 'downloading') { upd.got = Math.min(upd.total, upd.got + Math.round(upd.total / 4)); if (upd.got >= upd.total) upd.phase = 'checking'; }
          else if (upd.phase === 'checking') upd.phase = 'starting';
          else { upd.phase = 'started'; clearInterval(updTimer); }
        }, 700);
        return { ...upd };
      },
      async pairStart() {
        let n = 0;
        const fail = { expired: 0, no_internet: 1, outdated: 1, too_many: 1, phone_offline: 1, refused: 1, keychain: 1, busy: 1, passkey: 1, blocked: 1 }[st];
        clearInterval(pairTimer);
        if (fail === 1) { setTimeout(() => emit({ type: 'pair.error', code: st }), 10); return { ok: true }; }
        if (st === 'expired') { setTimeout(() => emit({ type: 'pair.error', code: 'expired' }), 10); return { ok: true }; }
        const code = () => { n++; emit({ type: 'pair.code', grid: grid(n), expires_at: now() + (n === 1 ? 60000 : 20000), n }); };
        setTimeout(code, 10);
        pairTimer = setInterval(() => { if (n >= 6) { clearInterval(pairTimer); emit({ type: 'pair.error', code: 'expired' }); } else code(); }, 20000);
        if (st === 'success') setTimeout(() => { clearInterval(pairTimer); emit({ type: 'pair.success' }); }, 2500);
        return { ok: true };
      },
      async pairCancel() { clearInterval(pairTimer); return { ok: true }; },
      async history() {
        if (st === 'history_done') return { state: 'done', pct: 100, messages: 12480, chats: chats.length, oldest_at: now() - 400 * 86400000 };
        if (st === 'history_wait') return { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null };
        // right after linking the phone's history is still coming: on the setup steps after Link, and on any screen with
        // state=history_loading; history_slow keeps it coming for a long time (persona: 800 chats, a slow phone)
        const syncing = st === 'history_loading' || st === 'history_slow' || (/screen=setup/.test(location.hash) && !/step=(welcome|link)\b/.test(location.hash));
        if (!syncing) return { state: 'done', pct: 100, messages: 12480, chats: chats.length, oldest_at: now() - 400 * 86400000 };
        const pct = Math.min(st === 'history_slow' ? 99 : 100, 38 + (st === 'history_slow' ? 0.2 : 7) * histSteps++);
        return { state: pct >= 100 ? 'done' : 'loading', pct: Math.round(pct), messages: Math.round(4120 + pct * 80), chats: 61 + Math.round(pct / 4), oldest_at: now() - (90 + pct * 3) * 86400000 };
      },
      async testRead(jid) {
        setTimeout(() => emit({ type: 'client.read', jid, client: data === 'hostile' ? HOSTILE_CLIENT : 'Claude Desktop', count: 3, at: now() }), st === 'test_wait' ? 600000 : 3000);
        return { ok: true };
      },
      watch(f) { listeners.add(f); return () => listeners.delete(f); },
    };
    if (['sent', 'declined', 'expired', 'unknown', 'untold', 'failed', 'changed', 'gone', 'replaced', 'chat_removed', 'member_left', 'elsewhere', 'scheduled'].includes(st)) {
      for (const d of list) { d.state = st; d.outcome_at = now() - 20000; if (st === 'failed') d.error = 'WhatsApp did not accept the message (server error 500).'; }
    }
    return src;
  };
})();
