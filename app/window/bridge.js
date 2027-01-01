/* Halyard window bridge: the page's source (window.HYBridge) over the toolkit's message channel.
 * It is served by the window program only, right before start.js. Each call is one message to the native side
 * (internal/appshell), which talks to the daemon; the page never sees the pipe or a draft's one-time value.
 * Calls that the daemon cannot answer yet fall back to the page's empty states. No network, no HTML strings. */
(function () {
  'use strict';
  const wv = window.chrome && window.chrome.webview;
  if (!wv) return; // not inside the window: no source, the page does not start

  const MIN = 60000;
  let next = 0, watching = false;
  const waiting = new Map();
  const listeners = new Set();

  const reply = (r) => {
    if (!r || typeof r.id !== 'number') return;
    const w = waiting.get(r.id);
    if (w) { waiting.delete(r.id); w(r); }
  };
  const event = (e) => { for (const f of listeners) { try { f(e); } catch (err) { /* one listener must not stop the others */ } } };
  Object.defineProperty(window, '__hyReply', { value: reply });
  Object.defineProperty(window, '__hyEvent', { value: event });

  // One call; the native side always answers {id, ok, data | error}.
  const call = (op, params) => new Promise((resolve) => {
    const id = ++next;
    waiting.set(id, resolve);
    wv.postMessage(JSON.stringify({ id, op, params: params || {} }));
  });
  const data = (op, params, empty) => call(op, params).then((r) => (r.ok && r.data !== undefined && r.data !== null ? r.data : empty));
  const done = (op, params) => call(op, params).then((r) => (r.ok ? r.data : { ok: false, error: (r.error && r.error.code) || 'internal' }));

  const stopped = () => ({
    daemon: { state: 'stopped', version: '' }, link: { state: 'connecting' }, reading: { paused: false, since: null, private: true, private_since: null, hide_codes: true, hide_codes_since: null },
    sending: { on: false, why: 'not_linked' },
    drafts_paused_until: null, setup: { done: true }, account: { number: '' }, pending: 0,
    autostart: { available: false, on: null }, config: { state: 'unknown' },
  });
  const noStats = () => ({ messages: 0, chats: 0, readable: 0, reads_today: 0, approved_7d: 0, declined_7d: 0, expired_7d: 0, unknown_7d: 0, store_bytes: 0, since: Date.now() - MIN });

  const src = {
    kind: 'window',
    state: () => data('state', {}, stopped()),
    drafts: () => data('drafts', {}, []),
    draft: (id) => data('draft', { id }, null),
    decline: (id) => done('decline', { id }),
    /** The press on Send: the draft's id and the hash of what the page showed. The native side adds the one-time
     * value it got when it opened the draft; the daemon checks all three. */
    send: (id, hash) => done('send', { id, hash }),
    /** The person's change of a waiting draft's text: change is {text} (the whole text as the page shows it) or
     * {restore: 'ai' | an earlier revision's id}. The native side adds the one-time value; the daemon checks it like a
     * press and keeps the change as a new revision. Result {ok, outcome, draft, notice} or {ok: false, error, reason}. */
    edit: (id, hash, change) => done('edit', Object.assign({ id, hash }, change || {})),
    /** An owner action the person confirmed in the page's dialog: the native side asks for it and presses it. */
    confirm: (action, params) => done('confirm', { action, params: params || {} }),
    chats: () => data('chats', {}, []),
    narrow: (remove) => done('narrow', { remove }),
    pause: () => done('pause', {}),
    /** Private reading back on: no confirmation (it only stops read receipts). Switching it off is confirm('reading.private_off'). */
    privateOn: () => done('privateOn', {}),
    /** Codes and card numbers hidden from the AI again: no confirmation (it only shows the AI less). Showing them is confirm('hiding.off'). */
    hidingOn: () => done('hidingOn', {}),
    /** What your AI read: group '' (every record, newest first), 'chat' or 'client'; jid or client narrow it. */
    aiReads: (q) => data('aiReads', q || {}, { group: (q && q.group) || '', total: 0, since: null, entries: [], chats: [], clients: [], more: false }),
    stats: () => data('stats', {}, noStats()),
    clients: () => data('clients', {}, []),
    register: (id) => done('register', { id }),
    unregister: (id) => done('unregister', { id }),
    snippet: () => data('snippet', {}, { text: '' }),
    /** "Get it": the native side opens a maker's download page in the person's browser. The page names only an id
     * (claude-desktop, chatgpt, antigravity, release: Halyard's own release page, setup: the newest Halyard-Setup.exe at
     * its fixed address); the addresses live on the native side,
     * an unknown id opens nothing. */
    openPage: (id) => done('openPage', { id }),
    startDaemon: () => done('startDaemon', {}),
    /** Start at sign-in, done in the window's own process (the same task as `halyard setup --autostart`). */
    setAutostart: (on) => done('setAutostart', { on: !!on }),
    /** The Send card in the chat (the daemon's card.get): {available, on, default, since}; switching it is setCard (card.set). */
    card: () => data('card', {}, { available: false, on: false, default: false, since: null }),
    setCard: (on) => done('setCard', { on: !!on }),
    /** "Open Halyard's window when my AI app cannot show the card", the window's own setting: {available, on}. */
    front: () => data('front', {}, { available: false, on: true }),
    setFront: (on) => done('setFront', { on: !!on }),
    /** A new version (the daemon's update.get): {on, current, last_ok, version, notes, size, way, later, phase, fail,
     * got, total, updated, from, old_apps}; null when the daemon has no update side or does not answer. Asking GitHub
     * and the download are the daemon's; the page names no address (openPage('setup') or openPage('release')). */
    update: () => data('update', {}, null),
    updateCheck: () => done('updateCheck', {}),
    updateSet: (on) => done('updateSet', { on: !!on }),
    updateLater: () => done('updateLater', {}),
    /** One press: the daemon downloads, checks and starts the setup; update() follows it. */
    updateInstall: () => done('updateInstall', {}),
    updateSeen: () => done('updateSeen', {}),
    /** Linking: the native side opens the daemon's pairing session on a connection of its own and sends only the QR
     * grid (pair.code events); the code text never reaches the page. pairCancel ends the session. */
    pairStart: () => done('pairStart', {}),
    pairCancel: () => done('pairCancel', {}),
    history: () => data('history', {}, { state: 'loading', pct: 0, messages: 0, chats: 0, oldest_at: null }),
    /** Send later (docs/APP_UI.md): the stored schedules; a day and time read as moments in the computer's zone, and
     * for a message (about: {id} a draft this window opened, {schedule, clock} a stored one) the way each moment takes:
     * "whatsapp" (handed to WhatsApp, the computer can be off) or "clock" (Halyard's clock); the press on a draft (its
     * hash, the moment and the way shown); a new time for a stored one (clock: "Use Halyard's clock"), Send now and
     * Cancel. The native side keeps every one-time value and presses only the way shown; the daemon checks each press. */
    scheduled: () => data('scheduled', {}, []),
    scheduleResolve: (date, time, about) => data('scheduleResolve', { date: String(date || ''), time: String(time || ''),
      id: String((about && about.id) || ''), schedule: String((about && about.schedule) || ''), clock: !!(about && about.clock) }, { choices: [], gap: false, twice: false }),
    scheduleSet: (id, hash, at, way) => done('scheduleSet', { id, hash, at, way }),
    scheduleChange: (id, hash, at, way, clock) => done('scheduleChange', { id, hash, at, way, clock: !!clock }),
    scheduleCancel: (id) => done('scheduleCancel', { id }),
    scheduleSendNow: (id, hash) => done('scheduleSendNow', { id, hash }),
    testRead: (jid) => done('testRead', { jid }),
    watch(f) {
      listeners.add(f);
      if (!watching) { watching = true; call('watch', {}); }
      return () => listeners.delete(f);
    },
  };
  window.HYBridge = () => src;

  // A file dropped on the window must not make the web view open it.
  for (const t of ['dragover', 'drop']) window.addEventListener(t, (e) => e.preventDefault(), true);

  // Coming to the front (app/window/front.go). A window the AI app started is hidden until the page has drawn the
  // asked screen: once #app holds it, the line "Opening Halyard…" goes and the native side hears 'halyard:drawn'
  // (once). A hidden web view may not paint or run animation frames, so the report waits only for the content, not
  // for a frame; the native side comes up after 2 seconds anyway.
  const doc = typeof document !== 'undefined' ? document : null;
  const app = doc && doc.getElementById('app');
  let drawnTold = false;
  const drawn = () => {
    if (drawnTold) return;
    drawnTold = true;
    const line = doc.getElementById('hy-opening');
    if (line) line.remove();
    wv.postMessage('halyard:drawn');
  };
  if (app && typeof MutationObserver === 'function') {
    const mo = new MutationObserver(() => { if (app.childElementCount) { mo.disconnect(); setTimeout(drawn, 0); } });
    mo.observe(app, { childList: true });
  }

  // A draft the AI app could not show on a card, handed to the open window (front.go handover): the window goes to
  // it, except while the person types or presses in the window (last input under BUSY_MS ago, or a text field has the
  // focus), and except when a draft that still waits is open: that one stays, the new one waits in the list.
  const BUSY_MS = 3000, DRAFT_ID = /^[0-9a-f]{32}$/;
  let lastInput = 0;
  for (const t of ['pointerdown', 'keydown', 'wheel', 'compositionstart']) window.addEventListener(t, () => { lastInput = Date.now(); }, true);
  const busy = () => {
    if (Date.now() - lastInput < BUSY_MS) return true;
    const a = doc && doc.activeElement;
    return !!a && (a.tagName === 'TEXTAREA' || (a.tagName === 'INPUT' && a.type !== 'checkbox' && a.type !== 'radio') || a.isContentEditable === true);
  };
  const route = () => {
    const o = {};
    for (const part of String(location.hash).replace(/^#/, '').split('&')) {
      const i = part.indexOf('=');
      if (i > 0) o[part.slice(0, i)] = part.slice(i + 1);
    }
    return o;
  };
  const openDraft = async (id) => {
    if (typeof id !== 'string' || !DRAFT_ID.test(id) || busy()) return 'stay';
    const r = route();
    if (r.screen === 'approval' && r.id === id) return 'there';
    if (r.screen === 'approval' && r.id) {
      const ds = await data('drafts', {}, null);
      if (!Array.isArray(ds) || ds.some((d) => d && d.id === r.id && d.state === 'pending')) return 'stay';
      if (busy() || route().id !== r.id) return 'stay';
    }
    location.hash = 'screen=approval&id=' + id;
    return 'opened';
  };
  Object.defineProperty(window, '__hyOpen', { value: openDraft });

  // The toolkit holds every script it runs in the page until the page says it is ready.
  wv.postMessage('wails:runtime:ready');
})();
