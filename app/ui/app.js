/* Halyard app window: the screens. Talks only to a source (demo.js, or the bridge the window toolkit provides;
 * docs/APP_UI.md). The window holds no session and decides nothing: every press is checked by the daemon.
 * Untrusted text (names, message text, file names, paths) goes in only through HY.shown / HY.line. */
(function () {
  'use strict';
  const { h } = window.HY, HY = window.HY, t = (k, p) => HY.t(k, p);
  const App = window.HYApp = {};
  // The first run. Messages arriving is not a step: from linking on, the sync strip sits above every later step.
  const SETUP = ['welcome', 'link', 'client', 'chats', 'start'];
  const SYNC_FROM = SETUP.indexOf('client');
  const ARM_MS = 1000;                       // Send stays inactive at least this long after a draft is shown
  const LIST_CAP = 200;                      // rows drawn at once in a chat list; search finds the rest

  let src = null, root = null, route = {}, go = () => {}, timers = [], offs = [], renderId = 0, live = null, setupMem = {};
  // AI apps Halyard was added to while this window is open: each keeps saying "close it and open it again"
  const added = new Map();
  /** Runs f now and again ms after it ended, as long as it returns true and the screen is still there. While the
   * window is hidden it waits, and asks again as soon as the window is shown. */
  const poll = (f, ms) => {
    let off = false, id = 0, wake = null;
    const run = async () => { const more = await f(); if (more && !off) id = setTimeout(() => (hidden() ? sleep() : run()), ms); };
    const sleep = () => {
      wake = () => { if (hidden()) return; document.removeEventListener('visibilitychange', wake); wake = null; if (!off) run(); };
      document.addEventListener('visibilitychange', wake);
    };
    timers.push(() => { off = true; clearTimeout(id); if (wake) document.removeEventListener('visibilitychange', wake); });
    return run();
  };
  const hidden = () => typeof document !== 'undefined' && document.hidden === true;
  // clocks and countdowns: nothing to redraw while the window is hidden
  const every = (f, ms) => { const id = setInterval(() => { if (!hidden()) f(); }, ms); timers.push(() => clearInterval(id)); return id; };
  const later = (f, ms) => { const id = setTimeout(f, ms); timers.push(() => clearTimeout(id)); return id; };
  const stopAll = () => { timers.forEach((f) => f()); timers = []; offs.forEach((f) => f()); offs = []; };
  // dialogs, toasts and the announcer live in #layer: themed like the screen, but not replaced when a screen redraws
  const layer = () => document.getElementById('layer') || document.body;
  const say = (text) => { if (live) { live.textContent = ''; later(() => { live.textContent = text; }, 30); } };
  // why a press did not go through, in plain words: the daemon's reason when the page has a text for it
  const WHY = ['declined', 'replaced', 'used', 'chat_removed', 'member_left', 'members_unknown', 'gone', 'changed', 'edited', 'not_opened', 'not_linked', 'account_changed', 'not_paused', 'already', 'policy_damaged', 'noask_blocked',
    'scheduled', 'sched_time', 'sched_too_close', 'sched_gone', 'sched_sending', 'sched_sent', 'sched_full', 'sched_made_again',
    'way_changed', 'native_too_close', 'handing', 'kept', 'kept_offline', 'kept_refused', 'kept_account', 'not_known',
    'send_now_held', 'change_taken_back'];
  const ERRS = ['expired', 'not_pending', 'not_available', 'too_many_pending', 'drafts_paused', 'stopped', 'slow', 'invalid_params', 'internal'];
  // (an update's setup is about to close Halyard: nothing was done, and what waits ends with the update)
  const why = (r) => r && r.reason === 'updating' ? t('why.updating') : r && WHY.includes(r.reason) ? t('why.' + r.reason)
    : t('press.err.' + (r && ERRS.includes(r.error) ? r.error : 'internal'));
  // phone numbers, ids, paths, hashes and versions read left to right in every language, Arabic included
  const ltr = (s) => HY.shown(s, { ltr: true });
  const nameOf = (c) => c.name ? HY.line(c.name) : ltr(c.number || c.jid);
  // a value the daemon does not send (yet) says "unknown", never 0 or an empty text
  const known = (v, show) => v === null || v === undefined || v === '' ? h('span', { class: 's-dim' }, t('ap.unknown')) : show(v);
  // the AI client that drafted it: untrusted text, or "unknown" while the daemon does not name it
  const clientOf = (d) => d.client ? HY.line(d.client) : t('ap.client_unknown');
  // the signed sending account: its number, else its id; the State's account number only as a fallback
  const fromOf = (d, st) => d.from && (d.from.number || d.from.jid) ? ltr(d.from.number || d.from.jid) : known(st.account.number, ltr);
  // why sending is off, in plain words: a locked or banned account is never told to link again
  const sendOff = (st) => t(st.sending.why === 'locked' ? 'send.off.locked' : st.sending.why === 'banned' ? 'send.off.banned' : 'send.off.not_linked');
  // start at sign-in: true, false, or null when not known (the page then claims neither)
  const auto = (st) => (st.autostart && st.autostart.available ? st.autostart.on : undefined);
  const autoText = (on) => t(on === true ? 'home.autostart_on' : on === false ? 'home.autostart_off' : 'home.autostart_unknown');
  async function setAuto(on, focus) {
    const r = await src.setAutostart(on);
    if (r.ok) say(t(on ? 'said.autostart_on' : 'said.autostart_off')); else toast(t('as.failed'));
    App.show(src, { ...route, keep: true, focus });
    return r;
  }
  const DATA_FOLDER = '%LOCALAPPDATA%\\Programs\\Halyard\\data';
  /** The language choice (a native select: keyboard, screen reader and 360 px work without extra code). */
  function langPick() {
    const cur = route.lang || '', sys = HY.info(HY.pickLang(HY.systemLangs())).name;
    const sel = h('select', { class: 's-select s-langpick', 'aria-label': t('set.lang'), onchange: () => go({ lang: sel.value || '' }) },
      h('option', { value: '', selected: !cur }, t('set.lang.system', { lang: sys })),
      HY.langs.map((l) => h('option', { value: l.code, lang: l.code, dir: l.dir, selected: cur === l.code }, l.name)));
    sel.value = cur;
    return sel;
  }

  // The last answer of each read a screen waits for. A screen opened again is drawn at once from them and the same
  // reads are asked again behind it; when an answer differs, the screen is drawn again from the new ones. Every other
  // call (a press, opening a draft, linking) and every event forgets them all, so what follows a press is always
  // asked fresh: the last known answers are on screen only until the new ones are in.
  const READS = ['state', 'drafts', 'stats', 'chats', 'aiReads', 'clients', 'snippet', 'card'];
  // the history's progress is asked by its own poll, never awaited by a draw: always fresh, and it forgets nothing
  const PASS = ['history'];
  const memo = { raw: null, src: null, on: false, seen: new Map(), used: new Map() };
  function remembering(raw) {
    if (memo.raw === raw || memo.src === raw) return memo.src;
    const out = {}, forget = () => memo.seen.clear();
    for (const k of Object.keys(raw)) {
      const f = raw[k];
      if (typeof f !== 'function') out[k] = f;
      else if (PASS.includes(k)) out[k] = (...a) => f.apply(raw, a);
      else if (k === 'watch') out[k] = (g) => f.call(raw, (e) => { forget(); g(e); });
      else if (READS.includes(k)) {
        out[k] = (...a) => {
          const key = k + JSON.stringify(a);
          if (memo.on && memo.seen.has(key)) { const was = memo.seen.get(key); memo.used.set(key, [k, a, was]); return Promise.resolve(JSON.parse(was)); }
          return Promise.resolve(f.apply(raw, a)).then((v) => { if (v !== undefined) memo.seen.set(key, JSON.stringify(v)); return v; });
        };
      } else out[k] = (...a) => { forget(); return Promise.resolve(f.apply(raw, a)).finally(forget); };
    }
    memo.seen.clear(); memo.raw = raw; memo.src = out;
    return out;
  }
  /** Asks again what a screen was drawn from; true when any answer differs from the one the screen was drawn with
   * (kept in used, since a call the screen made while drawing, such as opening a draft, forgets the remembered ones).
   * A read that fails now forgets its last answer and counts as changed: the screen is drawn again and meets the
   * failure itself, so a remembered state, draft or chat list never stays up because the daemon stopped answering. */
  async function changed(used) {
    const diff = await Promise.all([...used].map(([key, [k, a, was]]) => src[k](...a).then(
      (v) => v === undefined || JSON.stringify(v) !== was,
      () => { memo.seen.delete(key); return true; })));
    return diff.some(Boolean);
  }

  /** Show a route: {screen, step, id, state}. nav(params) changes the hash (start.js keeps the demo options). */
  App.show = async (source, r, nav, checked) => {
    src = remembering(source); route = r || {}; go = nav || go;
    const my = ++renderId; stopAll(); listen(); ended = null;
    memo.on = true; memo.used = new Map();
    try { await draw(my); } finally { if (my === renderId) memo.on = false; }
    // drawn from last known answers: ask them again behind the screen, and draw again only when something changed
    if (!checked && my === renderId && memo.used.size) recheck(my, memo.used, source, nav);
  };
  async function recheck(my, used, source, nav) {
    if (!(await changed(used)) || my !== renderId) return;
    const a = document.activeElement, onHead = a && a.tagName === 'H1';
    App.show(source, { ...route, keep: !onHead, focus: (a && a.id) || route.focus }, nav, true);
  }

  // What happens while the window is open shows by itself: the connection, a draft the AI just wrote, a draft sent on
  // a card. The connection and the number of waiting drafts in the bar follow on every screen. Home, the list of
  // drafts and the "not running" page are also drawn again, when something on them changed. The other screens hold
  // what the person is doing (typing, ticking, paging), so they are never drawn again by an event.
  const EVENTS = ['state', 'draft.new', 'draft.outcome'], REDRAWN = ['home', 'approvals'], SOON = 120;
  // pressed: when a press began (a pointer down, or Space or Enter down on the keyboard; 0 when none). A press that
  // never ended (its release went outside the window) holds redraws back for PRESS_MAX at most.
  let heard = null, due = 0, shown = { st: null, drafts: null, fault: false, setup: false }, pressed = 0, pressHeard = false, ended = null;
  const PRESS_MAX = 3000, PRESS_KEYS = [' ', 'Spacebar', 'Enter'];
  const held = () => pressed !== 0 && Date.now() - pressed < PRESS_MAX;
  // several events at once are one refresh, and none falls between the two halves of a click
  const soon = () => { clearTimeout(due); due = setTimeout(() => { if (held()) { soon(); return; } due = 0; refresh(); }, SOON); };
  function listen() {
    if (heard === src || typeof src.watch !== 'function') return;
    heard = src;
    const mine = src;
    mine.watch((e) => {
      if (mine !== src || !EVENTS.includes(e.type)) return;
      // the one-draft screen is never drawn again, but it says when its draft ended elsewhere
      if (e.type === 'draft.outcome' && ended) ended(e.id);
      if (!due) soon();
    });
    if (pressHeard || typeof window === 'undefined' || !window.addEventListener) return;
    pressHeard = true;
    const up = () => setTimeout(() => { pressed = 0; }, 0);
    window.addEventListener('pointerdown', () => { pressed = Date.now(); }, true);
    for (const type of ['pointerup', 'pointercancel']) window.addEventListener(type, up, true);
    // only the window's own blur (the person went to another program) ends a press: in the capture phase every
    // element's blur passes here too, and a click on one button moves the focus away from another (review-5 m1)
    window.addEventListener('blur', (e) => { if (e.target === window) up(); }, true);
    window.addEventListener('keydown', (e) => { if (PRESS_KEYS.includes(e.key)) pressed = Date.now(); }, true);
    window.addEventListener('keyup', (e) => { if (PRESS_KEYS.includes(e.key)) up(); }, true);
  }
  // what of the state the screens show in words; the times of the last message and of the phone change all the time
  const facts = (st) => st ? JSON.stringify({ ...st, link: { ...st.link, last_message_at: 0, phone_seen_at: 0 } }) : '';
  const listed = (ds) => ds ? JSON.stringify(ds.map((d) => [d.id, d.state])) : '';
  async function refresh() {
    const my = renderId, was = shown, screen = route.screen || 'home';
    let st = null, ds = null;
    try { st = await src.state(); } catch (_) { st = null; }
    if (my !== renderId || shown !== was) return;
    const runs = !!st && st.daemon.state === 'running';
    // a press that began while the answers were on their way: the redraw waits until it ended (review-4 m1)
    // also a change between the "not there" screens (not running, starting, not answering, ...) is drawn at once
    const moved = was.fault && !!st && !!was.st && st.daemon.state !== was.st.daemon.state;
    if (was.fault ? runs || moved || !!st !== !!was.st : false) { if (held()) soon(); else App.show(src, route); return; }
    if (was.fault || was.setup || !was.st) return;
    if (REDRAWN.includes(screen)) {
      if (was.drafts) { try { ds = await src.drafts(); } catch (_) { ds = null; } }
      if (my !== renderId || shown !== was) return;
      if (facts(st) !== facts(was.st) || (ds && listed(ds) !== listed(was.drafts))) {
        if (held()) { soon(); return; }
        // focus goes back by id: the buttons on these two screens have ids that stay the same (review-4 m2)
        const a = document.activeElement;
        App.show(src, { ...route, keep: true, focus: (a && a.id) || route.focus }, null, true);
      }
      return;
    }
    if (st && bar) bar(st);
    if (relist) relist();
  }
  let bar = null; // draws the changing part of the bar again
  // the one-draft screen: lists the other waiting drafts beside it again, without touching the draft itself (front.*)
  let relist = null;
  async function draw(my) {
    if (!root) {
      root = document.getElementById('app');
      live = h('div', { class: 's-vh', 'aria-live': 'polite', 'aria-atomic': 'true' });
      layer().append(live);
    }
    let st;
    try { st = await src.state(); } catch (_) { st = null; }
    if (my !== renderId) return;
    // the first look of this opening of the window: a background program that is simply not there (stopped, no
    // reason) is started once, the same way as Start Halyard, with "Halyard is starting" on the screen meanwhile
    const startNow = !looked && !!st && st.daemon.state === 'stopped';
    looked = true;
    if (startNow) selfStart = true;
    // until that start returns, a redraw that reads "stopped" (a moment before the program is launched) still says
    // starting: never a flash of "not running"
    if (selfStart && st && st.daemon.state === 'stopped') st = { ...st, daemon: { ...st.daemon, state: 'starting' } };
    const view = h('div');
    bar = null; relist = null; shown = { st, drafts: null, fault: !st || st.daemon.state !== 'running', setup: true };
    if (shown.fault) await fault(view, st);
    else if (route.screen === 'setup' || (!st.setup.done && !route.screen) || st.link.state === 'not_linked' && route.screen !== 'settings') {
      let step = route.step || (st.link.state === 'not_linked' ? 'link' : 'welcome');
      // the first run begins with what Halyard is and the risk note: before its box is ticked in this window, no later
      // step opens for a computer that is not linked (the link step starts linking, the first connection to WhatsApp)
      if (!st.setup.done && !setupMem.accepted && st.link.state === 'not_linked' && step !== 'welcome') {
        // an address that asked for a later step moves to the first one, so its Continue leads on to linking
        if (route.step) go({ screen: 'setup', step: 'welcome' });
        step = 'welcome';
      }
      await setup(view, st, step, my);
    } else { shown.setup = false; await frame(view, st, route.screen || 'home', my); }
    if (my !== renderId) return;
    root.replaceChildren(view);
    // after a press that redraws the screen, focus goes back to what the press changed (route.focus is an element id)
    const head = findEl(view, (e) => e.tagName === 'H1'), back = route.focus && findEl(view, (e) => e.getAttribute && e.getAttribute('id') === route.focus);
    if (back) back.focus(); else if (head && !route.keep) head.focus();
    if (startNow) startOnce();
  };
  function findEl(el, f) {
    if (f(el)) return el;
    for (const k of el.children || []) { const x = findEl(k, f); if (x) return x; }
    return null;
  }
  const title = (...kids) => h('h1', { tabindex: '-1' }, ...kids);
  // approval in the chat may be on (or its state unknown): then the texts about sending name Allow too
  const chatOn = (st) => !!(st && st.inchat && (st.inchat.on || st.inchat.unreadable));
  // sending without asking is on (or its state unknown): then every text that says nothing is sent without a press is
  // followed by the sentence that says the exception
  const noAskOn = (st) => !!(st && st.noask && st.noask.available && (st.noask.on || st.noask.unreadable));
  const except = (st) => noAskOn(st) ? ' ' + t('noask.except') : '';
  // A person's or a group's round mark: up to two initials, taken only from the letters and digits of the name (so no
  // hidden character and no markup can reach it), a tint from the chat id; a group or a chat without a name gets an
  // icon. Decorative: the name is always written next to it.
  function avatar(c, big) {
    const group = c && c.kind === 'group';
    const first = String((c && c.name) || '').normalize('NFKC').split(/\s+/).map((w) => (w.match(/[\p{L}\p{N}]/u) || [''])[0]).filter(Boolean);
    const label = group || !first.length ? '' : (first[0] + (first.length > 1 ? first[first.length - 1] : '')).toLocaleUpperCase(HY.lang);
    const tint = 't' + ([...String((c && (c.jid || c.number)) || '')].reduce((a, ch) => (a * 31 + ch.codePointAt(0)) % 9973, 7) % 6);
    return h('span', { class: 's-av ' + (label || group ? tint : 'none') + (big ? ' big' : ''), 'aria-hidden': 'true' }, label || HY.ic(group ? 'group' : 'person'));
  }

  // ---------------------------------------------------------------- the frame: the bar with the tabs, and the page
  async function frame(view, st, screen, my) {
    const main = h('main', { class: 's-sheet', id: 'main' });
    // a press moves the tab's mark at once; the screen follows when its answers are in
    const waiting = (n) => n ? h('span', { class: 'n' }, HY.num(n), h('span', { class: 's-vh' }, ' ' + t('nav.waiting'))) : null;
    const nav = (id, label, n) => {
      const b = h('button', { type: 'button', id: 'nav-' + id, 'aria-current': screen === id || (id === 'approvals' && screen === 'approval') ? 'page' : null,
        onclick: () => { for (const x of b.parentNode.children) x.removeAttribute('aria-current'); b.setAttribute('aria-current', 'page'); go({ screen: id }); } },
      h('span', { class: 'lb' }, label), waiting(n));
      return b;
    };
    // how the connection is, always in view: green when linked and reading, the signal colour otherwise
    const pill = h('p');
    const conn = (s) => {
      const link = linkWords(s);
      pill.setAttribute('class', 's-conn' + (link.hot || s.reading.paused ? ' hot' : ''));
      pill.replaceChildren(...[h('i', { 'aria-hidden': 'true' }), h('b', null, link.title), s.reading.paused ? h('span', null, t('conn.paused')) : null].filter(Boolean));
    };
    conn(st);
    const drafts = nav('approvals', t('nav.approvals'), needsYou(st));
    bar = (s) => {
      conn(s);
      drafts.replaceChildren(...[h('span', { class: 'lb' }, t('nav.approvals')), waiting(needsYou(s))].filter(Boolean));
    };
    view.append(h('div', { class: 's-app' },
      h('header', { class: 's-bar' },
        h('div', { class: 's-brand' }, HY.mark(), h('span', null, 'Halyard')),
        h('nav', { class: 's-nav', 'aria-label': t('nav.label') },
          nav('home', t('nav.home')), drafts, nav('chats', t('nav.chats')), nav('reads', t('nav.reads')), nav('settings', t('nav.settings'))),
        pill),
      main));
    if (st.config && st.config.state === 'broken') main.append(configProblem(st.config));
    const screens = { home, approvals, approval, chats, reads, settings };
    await (screens[screen] || home)(main, st, my);
  }
  // config.json has a mistake: archiving goes on, reading is blocked; the file, line and column say where
  function configProblem(c) {
    return h('div', { class: 's-err', role: 'status' }, h('h2', null, t('cfg.title')),
      h('p', null, c.line ? t('cfg.body', { line: HY.num(c.line), column: HY.num(c.column) }) : t('cfg.body_noplace')),
      c.path ? h('p', { class: 's-mono' }, ltr(c.path)) : null,
      c.detail ? h('p', { class: 's-mono' }, HY.shown(c.detail)) : null,
      h('p', null, t('cfg.next')));
  }
  function linkWords(st) {
    const s = st.link.state;
    const hot = s !== 'connected';
    return { hot, title: t('link.' + s), body: t('link.' + s + '.body', { ago: HY.ago(st.link.phone_seen_at || HY.now()) }) };
  }

  // ---------------------------------------------------------------- home
  async function home(main, st, my) {
    const [drafts, stats, reads, up, sched] = await Promise.all([src.drafts(), src.stats(), src.aiReads({ group: 'client' }), upOf(), scheduledOf()]);
    if (my !== renderId) return;
    shown.drafts = drafts;
    const pending = drafts.filter((d) => d.state === 'pending'), missed = sched.filter((x) => x.needs);
    const link = linkWords(st);
    const status = st.reading.paused ? t('home.paused') : link.hot ? link.title + '.' : HY.plural('home.reading', stats.readable);
    if (!link.hot) {
      const strip = syncStrip(); main.append(strip.el);
      poll(async () => strip.draw(await src.history()), 3000);
    }
    const need = pending.length + missed.length;
    main.append(h('div', { class: 's-top' }, title(need ? HY.plural('home.need', need) : t('home.none'), ' ', h('span', { class: 's-dim' }, status))));
    if (link.hot) main.append(problem(link.title, link.body, st.link.state === 'logged_out' ? [t('act.link_again'), () => go({ screen: 'setup', step: 'link' }), 'home-link'] : null));
    // two columns on a wide window: what waits and the numbers on the left, how things are now on the right
    const left = h('div', { class: 's-stack' }), right = h('div', { class: 's-stack' });
    main.append(h('div', { class: 's-home' }, left, right));
    // a scheduled message that was not sent by itself needs the person: on top, with the way to it
    if (missed.length) left.append(laterSection(missed, true, 'home'));
    if (pending.length) {
      left.append(h('section', { class: 's-sec', 'aria-labelledby': 'h-wait' }, h('h2', { id: 'h-wait' }, HY.plural('ap.list.waiting', pending.length)),
        h('div', { class: 's-asks' }, pending.map((d) => {
          const clock = h('span', { class: 's-clock' });
          const tick = () => { const left = (d.expires_at - HY.now()) / 1000; clock.textContent = t('ap.left', { t: HY.left(left) }); clock.setAttribute('class', 's-clock' + (left <= 300 ? ' s-hot' : '')); };
          tick(); every(tick, 1000);
          return h('article', { class: 's-ask' },
            h('div', { class: 'who' }, avatar(d.to), h('div', null, h('h3', null, t('home.to'), ' ', nameOf(d.to)), h('p', { class: 'from' }, HY.tn('home.from', { client: clientOf(d) })))),
            h('p', { class: 'in' }, d.file ? [HY.line(d.file.name), ' · '] : null, HY.line(d.text || '')),
            h('div', { class: 'end' }, clock, h('button', { type: 'button', id: 'review-' + d.id, class: 's-btn', onclick: () => go({ screen: 'approval', id: d.id }) }, t('act.review'))));
        }))));
    }
    // connection and reading
    const rows = [
      row(HY.ic('phone'), t('home.phone'), link.hot ? h('p', { class: 's-hot' }, link.title) : h('p', null, t('home.phone_ok', { device: st.link.device_name })),
        h('div', { class: 'side' }, h('b', null, known(st.account.number, ltr)), t('home.last_msg', { ago: HY.ago(st.link.last_message_at) }))),
      row(HY.ic(st.reading.paused ? 'pause' : 'play'), t('home.reading_row'), h('p', { class: st.reading.paused ? 's-hot' : null }, st.reading.paused ? t('home.reading_paused', { ago: HY.ago(st.reading.since) }) : HY.plural('home.reading_on', stats.readable)),
        st.reading.paused ? h('button', { type: 'button', id: 'home-reading', class: 's-btn', onclick: () => resume() }, t('act.resume')) : h('button', { type: 'button', id: 'home-reading', class: 's-btn2', onclick: () => pause() }, t('act.pause'))),
      row(HY.ic('you'), t('home.sending'), h('p', { class: st.sending.on && !st.drafts_paused_until ? null : 's-hot' }, !st.sending.on ? sendOff(st)
        : st.drafts_paused_until ? t('ap.paused.body', { at: HY.clock(st.drafts_paused_until) }) : t(chatOn(st) ? 'home.sending_on_chat' : 'home.sending_on') + except(st)),
        h('span')),
    ];
    // whether an AI app has used Halyard yet (the daemon's read log); until then the sentence to ask, checked again
    // every few seconds so the first read shows by itself
    const aiRow = h('div', { class: 's-row wrap' });
    const drawAi = (r) => {
      // the apps by the names they gave; one that gave none is named only when no other read anything
      const named = (r.clients || []).filter((c) => c.client), names = named.length ? named.map((c) => HY.line(c.client)) : [t('reads.client_unknown')];
      aiRow.replaceChildren(h('span', { class: 'av' }, HY.ic('plug')), h('div', null, h('h3', null, t('home.ai')),
        h('p', null, r.total ? HY.tn('home.ai_used', { clients: h('span', null, HY.list(names.slice(0, 2), names.length > 2)), ago: HY.ago(r.since) }) : t('home.ai_none', { ask: t('d.ask') }))),
        r.total ? h('button', { type: 'button', id: 'home-ai', class: 's-btn2', onclick: () => go({ screen: 'reads' }) }, t('home.ai_see')) : copyButton(t('d.ask'), 'home-ai'));
      return !r.total;
    };
    rows.splice(2, 0, aiRow);
    // sending without asking: a calm line while it is on, with the one press that switches it off
    if (st.noask && st.noask.available && st.noask.on) rows.push(row(HY.ic('you'), t('noask.set'), h('p', null, t('noask.home')),
      h('button', { type: 'button', id: 'home-noask-off', class: 's-btn2', onclick: () => noAskOff('home-noask-off') }, t('act.switch_off'))));
    const sentNoAsk = noAskList(st.noask, 'home');
    if (sentNoAsk) left.append(sentNoAsk);
    if (drawAi(reads)) later(() => poll(async () => { const r = await src.aiReads({ group: 'client' }); return my === renderId && drawAi(r); }, 5000), 5000);
    // start at sign-in: what is true now, and a way to switch it on
    if (auto(st) !== undefined) rows.push(row(HY.ic('play'), t('home.autostart'), h('p', { class: auto(st) === true ? null : 's-hot' }, autoText(auto(st))),
      auto(st) === true ? h('span') : h('button', { type: 'button', id: 'home-autostart', class: 's-btn2', onclick: () => setAuto(true) }, t('act.switch_on'))));
    // a new version: a calm line at the top of what is true now (Later puts it off for a week; Settings still has it)
    if (upHome(up)) rows.unshift(updatePart(up, true));
    right.append(h('section', { class: 's-sec', 'aria-labelledby': 'h-conn' }, h('h2', { id: 'h-conn' }, t('home.now')), h('div', { class: 's-box' }, rows)));
    left.append(statsSection(stats));
  }
  function row(icon, head, line, side) {
    return h('div', { class: 's-row wrap' }, h('span', { class: 'av' }, icon), h('div', null, h('h3', null, head), line), side);
  }
  function problem(head, body, action) {
    return h('div', { class: 's-err', role: 'status' }, h('h2', null, head), h('p', null, body),
      action ? h('button', { type: 'button', id: action[2] || null, class: 's-btn', onclick: action[1] }, action[0]) : null);
  }
  function statsSection(s) {
    const item = (k, v) => h('div', null, h('dt', null, t('stat.' + k)), h('dd', null, v));
    return h('section', { class: 's-sec', 'aria-labelledby': 'h-stats' }, h('h2', { id: 'h-stats' }, t('stat.title')),
      h('p', null, t('stat.note', { since: HY.day(s.since) })),
      h('dl', { class: 's-stats' },
        item('messages', HY.num(s.messages)), item('chats', HY.num(s.chats)), item('readable', HY.num(s.readable)), item('reads', HY.num(s.reads_today)),
        item('approved', HY.num(s.approved_7d)), item('declined', HY.num(s.declined_7d)), item('expired', HY.num(s.expired_7d)),
        s.unknown_7d ? item('unknown', HY.num(s.unknown_7d)) : null, item('size', HY.bytes(s.store_bytes))));
  }
  async function pause() { await src.pause(); say(t('said.paused')); App.show(src, route); }
  // an owner action: one plain confirmation, then one press the daemon checks
  async function confirmed(head, body, yes, action, said, focus) {
    if (!await ask(head, body, yes)) return false;
    const r = await src.confirm(action, {});
    if (r.ok) say(said); else toast(why(r));
    App.show(src, focus ? { ...route, keep: true, focus } : route);
    return r.ok;
  }
  const resume = () => confirmed(t('ask.resume'), t('confirm.resume'), t('act.resume'), 'reading.resume', t('said.resumed'));
  // private reading: switching it off is confirmed (others then see what the AI read); switching it on is not
  const privateOff = () => confirmed(t('ask.private_off'), t('confirm.private_off'), t('act.switch_off'), 'reading.private_off', t('said.private_off'), 'sw-private');
  async function privateOn() { await src.privateOn(); say(t('said.private_on')); App.show(src, { ...route, keep: true, focus: 'sw-private' }); }
  // codes and card numbers: showing them to the AI is confirmed; hiding them again is not
  const codesOff = () => confirmed(t('ask.codes_shown'), t('confirm.codes_shown'), t('act.show'), 'hiding.off', t('said.codes_shown'), 'sw-codes');
  async function codesOn() { await src.hidingOn(); say(t('said.codes_hidden')); App.show(src, { ...route, keep: true, focus: 'sw-codes' }); }

  // ---------------------------------------------------------------- approvals
  async function approvals(main, st, my) {
    const [drafts, sched] = await Promise.all([src.drafts(), scheduledOf()]);
    if (my !== renderId) return;
    shown.drafts = drafts;
    const pending = drafts.filter((d) => d.state === 'pending'), done = drafts.filter((d) => d.state !== 'pending');
    const missed = sched.filter((x) => x.needs), waits = sched.filter((x) => !x.needs);
    main.append(h('div', { class: 's-top' }, title(t('ap.list.title')), h('p', null, t(chatOn(st) ? 'ap.list.lead_chat' : 'ap.list.lead') + except(st))));
    const sentNoAsk = noAskList(st.noask, 'ap');
    if (sentNoAsk) main.append(sentNoAsk);
    if (!st.sending.on) main.append(problem(t('send.off'), sendOff(st), st.sending.why === 'locked' || st.sending.why === 'banned' ? null : [t('act.link_again'), () => go({ screen: 'setup', step: 'link' }), 'list-link']));
    if (st.drafts_paused_until) main.append(problem(t('ap.paused'), t('ap.paused.body', { at: HY.clock(st.drafts_paused_until) })));
    if (missed.length) main.append(laterSection(missed, true, 'ap'));
    if (waits.length) main.append(laterSection(waits, false, 'ap'));
    if (!drafts.length) {
      main.append(h('div', { class: 's-say' }, h('p', null, t('ap.list.none'))));
      return;
    }
    const line = (d) => {
      const pend = d.state === 'pending', clock = h('b');
      if (pend) { const tick = () => { const left = (d.expires_at - HY.now()) / 1000; clock.textContent = HY.left(left); clock.setAttribute('class', left <= 300 ? 's-hot' : ''); }; tick(); every(tick, 1000); }
      return h('div', { class: 's-row go' },
        avatar(d.to),
        h('div', null, h('h3', null, h('button', { type: 'button', id: 'open-' + d.id, class: 's-open', onclick: () => go({ screen: 'approval', id: d.id }) }, nameOf(d.to))),
          h('p', { class: pend ? null : outcomeHot(d.state) ? 's-hot' : null }, pend ? [d.file ? [HY.line(d.file.name), ' · '] : null, HY.line(d.text || '')] : t('out.' + d.state + '.short'))),
        h('div', { class: 'side' }, pend ? [clock, t('ap.list.left')] : HY.clock(d.outcome_at || HY.now())));
    };
    // what waits and what happened earlier side by side on a wide window, one under the other on a narrow one
    const cols = h('div', { class: 's-cols' });
    if (pending.length) cols.append(h('section', { class: 's-sec', 'aria-labelledby': 'h-pend' }, h('h2', { id: 'h-pend' }, HY.plural('ap.list.waiting', pending.length)), h('div', { class: 's-box' }, pending.map(line))));
    if (done.length) cols.append(h('section', { class: 's-sec', 'aria-labelledby': 'h-done' }, h('h2', { id: 'h-done' }, t('ap.list.earlier')), h('div', { class: 's-box' }, done.map(line))));
    main.append(cols);
  }
  const outcomeHot = (s) => s === 'unknown' || s === 'untold' || s === 'failed' || s === 'changed' || s === 'chat_removed' || s === 'member_left';

  // ---------------------------------------------------------------- one draft
  // the revisions this window made itself: a change made on a card in the chat is said, these are not
  const ownEdits = new Set();
  const EDIT_ERRS = ['refused_char', 'too_long', 'empty', 'secret', 'no_earlier'];
  const SAVE_MS = 700;                       // typing is kept by itself after this pause
  async function approval(main, st, my) {
    let d = await src.draft(route.id);
    if (my !== renderId) return;
    main.append(h('div', { class: 's-crumb' }, h('button', { type: 'button', class: 's-link', onclick: () => go({ screen: 'approvals' }) }, HY.ic('back'), t('ap.back'))));
    if (!d) {
      main.append(h('div', { class: 's-say' }, title(t('ap.gone.title')), h('p', null, t('ap.gone.body'))));
      return;
    }
    if (d.state === 'pending' && d.expires_at <= HY.now()) d = { ...d, state: 'expired', outcome_at: d.expires_at };
    if (d.state !== 'pending') { frontMem.told = null; main.append(outcomeView(d), draftView(d, st, null).el); return; }

    // pending: the person reads everything first. The other drafts that wait are listed beside it.
    let others = (await src.drafts()).filter((x) => x.state === 'pending' && x.id !== d.id);
    if (my !== renderId) return;
    const onwards = toldBefore(main, d);
    const note = h('p', { class: 'hint', id: 'ap-hint', 'aria-live': 'polite' });
    const clock = h('span', { class: 's-clock' });
    // seen and armed belong to the text the person did not type: their own typing never resets them
    let seen = false, armed = false, busy = false, facts = null, box = null;
    // the person's own change: ed is the open text field ({area, start: the revision shown when it opened, kept: a
    // revision was kept since, timer, dirty: typing not kept yet, failed: the last keeping was refused, composing}),
    // said a note about it; changes are kept one after the other (chain)
    let ed = null, said = '', saving = 0, chain = Promise.resolve({ ok: true });
    // when the last kept change brought something new to see (a tag dropped, a box): a press on Send right after it waits
    // for another press, also when the field had already closed
    let noticeAt = 0;
    // over: what the notice says once the draft ended elsewhere; Send stays off from then on. endedSlot holds the
    // notice. endedLater: the draft's end was heard while a change was being kept or a press ran; it is looked at
    // again once that is over (review-5 l4)
    let over = '', endedSlot = null, endedLater = '';
    // an old id opens as the newer revision the person made: the screen follows it (the address too, without a redraw)
    const take = (nd, other) => {
      // the newer revision is on screen now: a notice about the old one no longer holds (review-5 l4)
      if (nd.id !== d.id && over) { over = ''; if (endedSlot) endedSlot.replaceChildren(); }
      d = nd; route.id = nd.id;
      try {
        if (typeof history !== 'undefined' && history.replaceState) history.replaceState(null, '', '#' + String(location.hash).replace(/^#/, '').replace(/(^|&)id=[^&]*/, '$1id=' + encodeURIComponent(nd.id)));
      } catch (err) { /* the address is only a convenience */ }
      // text the person did not type: it is read to its end again, and Send waits its second again
      if (other) { seen = false; armed = false; later(() => { armed = true; update(); }, ARM_MS); }
    };
    if (d.id !== route.id) take(d);
    const send = h('button', { type: 'button', class: 's-btn', 'aria-disabled': 'true', 'aria-describedby': 'ap-hint', onclick: () => trySend() }, t('act.send'));
    // Send later: the same draft at a time the person picks; the press is on the dialog's button
    const sendLater = canLater() ? h('button', { type: 'button', id: 'send-later', class: 's-btn2 s-laterbtn', 'aria-disabled': 'true', 'aria-describedby': 'ap-hint', onclick: () => tryLater() }, t('act.send_later')) : null;
    const notNow = h('button', { type: 'button', class: 's-btn2', onclick: async () => { if (busy) return; busy = true; if (ed) { clearTimeout(ed.timer); ed = null; } if (saving) await chain; const r = await src.decline(d.id); say(t('out.declined.title')); if (r && r.ok !== false && await onward(d, 'declined', my)) return; App.show(src, { ...route, state: '' }); } }, t('act.not_now'));
    const usable = st.sending.on;
    const update = () => {
      const ok = usable && seen && armed && !busy && !over;
      send.setAttribute('aria-disabled', ok ? 'false' : 'true');
      if (sendLater) sendLater.setAttribute('aria-disabled', ok ? 'false' : 'true');
      if (over) { note.textContent = over; note.setAttribute('class', 'hint s-hot'); }
      else if (said) { note.textContent = said; note.setAttribute('class', 'hint s-hot'); }
      else {
        if (!note.dataset.kept) note.setAttribute('class', 'hint');
        if (!usable) note.textContent = sendOff(st);
        else if (!seen) note.textContent = t('ap.hint.scroll');
        else if (ed) note.textContent = t('ap.edit.hint');
        else if (!note.dataset.kept) note.textContent = t('ap.hint.ready');
      }
      facts.seen.textContent = seen ? t('ap.seen') : t('ap.not_seen');
      facts.seen.setAttribute('class', seen ? '' : 's-hot');
    };
    // the message box, or the text field while the person types
    const target = () => (ed ? ed.area : box);
    // seen: the box is scrolled to its end AND that end is on the screen with nothing over it. The box scrolls on its
    // own (the page does not scroll along), so its end can be at the bottom of the box while the box's lower part is
    // still below the window; then the page has to be scrolled too. The page re-checks when it scrolls or resizes.
    const endOnScreen = () => {
      const b = target();
      if (typeof b.getBoundingClientRect !== 'function' || typeof document.elementFromPoint !== 'function') return true;   // no layout (the checks' fake DOM)
      const r = b.getBoundingClientRect(), y = r.bottom - 3;
      if (r.height <= 0 || y <= 0 || y >= window.innerHeight) return false;
      const hit = document.elementFromPoint(r.left + r.width / 2, y);
      return !!hit && (hit === b || b.contains(hit));
    };
    const check = (e) => {
      const b = target();
      if (ed && e && e.target === ed.area && Date.now() - ed.opened < 300) return;   // the cursor placed at the end is not reading
      if (seen || !(b.scrollHeight - b.scrollTop - b.clientHeight <= 4)) return;   // not at its end (or no sizes yet)
      if (endOnScreen()) { seen = true; update(); return; }
      // the person scrolled the box to its end but the end is below the window: bring it up (never on opening);
      // the page's scroll then checks again
      if (e && e.target === b && typeof b.scrollIntoView === 'function') b.scrollIntoView({ block: 'nearest' });
    };
    const counted = () => {
      if (!ed || !facts.count) return;
      const v = ed.area.value;
      facts.count.textContent = HY.plural('ap.f.chars', [...v].length) + ' · ' + HY.plural('ap.f.lines', v ? v.split(/\r\n|\r|\n/).length : 0);
    };
    const grow = () => {
      if (!ed || typeof ed.area.scrollHeight !== 'number') return;
      ed.area.style.height = 'auto'; ed.area.style.height = Math.min(ed.area.scrollHeight + 4, 380) + 'px';
    };
    // draws the draft again from d, keeping the text field, Send, Not now and the note
    const paint = () => {
      const old = facts && facts.el;
      facts = draftView(d, st, { clock, others, editor: ed ? ed.area : null, onEdit: startEdit, onUndo: undo, fromCard: d.edited_by === 'card' && !ownEdits.has(d.id) });
      box = facts.box;
      box.addEventListener('scroll', check);
      facts.decide.append(...[notNow, note, sendLater, send].filter(Boolean));
      if (sendLater) facts.decide.setAttribute('class', 's-decide has-later');
      if (old) old.remove();
      main.append(facts.el);                       // the draft is the screen's last part
      counted();
      update();
    };
    // While the mouse key is down on Send, Send later or Not now, the text is not kept and drawn again: that would move the
    // button away before the key comes up, and the press would be lost. The press itself keeps the text first; let go
    // elsewhere, leaving the field keeps it as always.
    let down = false;
    for (const b of [notNow, sendLater, send].filter(Boolean)) b.addEventListener('pointerdown', () => { if (ed) down = true; });
    const up = () => {
      if (!down) return;
      setTimeout(() => {
        down = false; const e = ed;
        if (!e || busy || saving || document.activeElement === e.area) return;
        keep().then((r) => { if (ed === e && document.activeElement !== e.area && r.ok && !e.dirty) closeEdit(); });
      }, 0);
    };
    if (typeof window !== 'undefined' && window.addEventListener) {
      for (const n of ['pointerup', 'pointercancel', 'blur']) window.addEventListener(n, up);   // blur: the window lost the pointer
      offs.push(() => { if (typeof window.removeEventListener === 'function') for (const n of ['pointerup', 'pointercancel', 'blur']) window.removeEventListener(n, up); });
    }
    function startEdit() {
      if (ed || busy || !d.editable) return;
      if (typeof getSelection === 'function' && String(getSelection())) return;   // selecting text to copy it is not editing
      const area = h('textarea', { class: 's-msgbox s-msgedit', dir: 'auto', rows: '3', spellcheck: 'true', 'aria-label': t('ap.edit.label') });
      area.value = typeof d.shown_text === 'string' ? d.shown_text : d.text || '';
      ed = { area, start: d.id, kept: false, timer: 0, dirty: false, failed: false, composing: false, opened: Date.now() };
      const soon = () => { if (!ed) return; clearTimeout(ed.timer); ed.timer = ed.composing ? 0 : later(() => { if (ed) ed.timer = 0; if (down) soon(); else keep(); }, SAVE_MS); };
      area.addEventListener('input', () => { if (!ed) return; ed.dirty = true; ed.failed = false; said = ''; grow(); counted(); update(); soon(); });
      area.addEventListener('compositionstart', () => { if (ed) { ed.composing = true; clearTimeout(ed.timer); ed.timer = 0; } });
      area.addEventListener('compositionend', () => { if (ed) { ed.composing = false; ed.dirty = true; soon(); } });
      area.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); if (e.stopPropagation) e.stopPropagation(); return; }   // never sends
        if (e.key === 'Escape' && !e.isComposing) { e.preventDefault(); if (e.stopPropagation) e.stopPropagation(); escape(); }
      });
      // leaving the field keeps what was typed and shows the text again
      area.addEventListener('blur', () => {
        const e = ed;
        if (!e || busy || down) return;   // a press on a button below: its click keeps the text first (pressed)
        keep().then((r) => { if (ed === e && document.activeElement !== e.area && r.ok && !e.dirty) closeEdit(); });
      });
      area.addEventListener('scroll', check);
      paint(); grow();
      area.focus();
      if (typeof area.setSelectionRange === 'function') area.setSelectionRange(area.value.length, area.value.length);
    }
    function closeEdit() { if (!ed) return; clearTimeout(ed.timer); ed = null; paint(); }
    // keeps the typing (or the change asked for); the daemon makes a new revision, or refuses and nothing changes
    function keep(change) {
      if (ed && !change) { clearTimeout(ed.timer); ed.timer = 0; }
      chain = chain.then(() => keepNow(change || (ed && ed.dirty ? { text: ed.area.value } : null)));
      return chain;
    }
    async function keepNow(change) {
      if (!change) return { ok: !(ed && ed.failed) };
      if (over) return { ok: false };   // the draft ended elsewhere: the typing stays in the field, nothing is kept
      const e = ed;
      if (e && 'text' in change) e.dirty = false;
      let r = null;
      saving++;
      try { r = await src.edit(d.id, d.hash, change); } catch (err) { r = null; } finally { saving--; rearm(); }
      if (my !== renderId) return { ok: false };
      if (r && (r.outcome === 'edited' || r.outcome === 'unchanged') && r.draft) {
        if (r.outcome === 'edited') { ownEdits.add(r.draft.id); if (e) e.kept = true; take(r.draft); if (r.notice === true) noticeAt = Date.now(); }
        if (e) e.failed = false;
        if (!ed || !ed.dirty) said = '';
        paint();
        return { ok: true, notice: r.notice === true };
      }
      if (r && r.outcome === 'changed_elsewhere' && r.draft) {
        // a change on a card was kept first: it is shown, and what was typed here stays in the field, not kept
        const typed = e ? e.area.value : null;
        take(r.draft, true);
        if (ed && typed !== null) { ed.start = d.id; ed.kept = false; ed.dirty = false; ed.failed = false; ed.area.value = typed; }
        said = t('ap.edit.conflict');
        paint();
        return { ok: false };
      }
      if (e) e.failed = true;
      if (!r || r.error === 'stopped' || r.error === 'internal') { if (e) e.dirty = true; said = t('ap.edit.failed'); update(); return { ok: false }; }
      if (r.error === 'edit') { said = EDIT_ERRS.includes(r.reason) ? t('ap.edit.err.' + r.reason, { char: r.char || '' }) : t('ap.edit.failed'); update(); return { ok: false }; }
      // the draft ended meanwhile (sent, set aside or expired elsewhere): the notice says how and what was typed stays
      // in the field (review-5 l4); without a field, or when the notice cannot be shown, the screen shows the outcome
      if (r.error === 'expired' || (r.error === 'not_pending' && !['changed', 'not_opened', 'edited', 'members_unknown'].includes(r.reason))) {
        // an end heard during the save may already be looked at (rearm): its notice counts as this one
        if (ed && (await ended(d.id, true) || over)) return { ok: false, ended: true };
        if (my !== renderId) return { ok: false };
        if (r.error !== 'expired') say(why(r));
        App.show(src, { ...route, state: '' });
        return { ok: false, ended: true };
      }
      said = why(r); update();
      return { ok: false };
    }
    // Escape: back to the text from before this edit (when something was kept since), and the text shows again
    async function escape() {
      const e = ed;
      if (!e) return;
      clearTimeout(e.timer); e.timer = 0; e.dirty = false; e.failed = false; said = '';
      await chain;
      if (e.kept && d.id !== e.start) await keep({ restore: e.start });
      if (ed === e) closeEdit();
    }
    // Undo: back to the AI's text
    async function undo() {
      if (busy) return;
      if (ed) { clearTimeout(ed.timer); ed.timer = 0; ed.dirty = false; ed.failed = false; }
      said = '';
      await chain;
      const r = await keep({ restore: 'ai' });
      if (r.ok && ed) closeEdit();
    }
    // The draft ended elsewhere (sent or set aside on its card, replaced by the AI, expired, changed on the card): the
    // screen is not drawn again, so what the person typed stays; a notice above the draft says what happened, and Send
    // is off (review-4 m3).
    // How it ended is what the daemon recorded: the list's state, or else the draft itself, which the shell asks the
    // daemon about. Where the daemon cannot say, the notice says that it is not known whether it was sent and to look
    // at the chat on the phone; it never says "nothing was sent" for a draft that may have gone out (review-5 M1).
    endedSlot = h('div');
    main.append(endedSlot);
    // an end heard while a change was being kept or a press ran is looked at once that is over (review-5 l4)
    function rearm() { if (endedLater && !busy && !saving && ended) { const id = endedLater; endedLater = ''; ended(id); } }
    // force: the screen asks itself (a change it tried to keep found the draft ended), not an event
    ended = async (id, force) => {
      const was = d.id;
      if (id !== was || over) return false;
      if (!force && (busy || saving)) { endedLater = id; return false; }
      const stale = () => my !== renderId || d.id !== was || !!over || (!force && (busy || saving));
      let ds = null;
      try { ds = await src.drafts(); } catch (_) { ds = null; }
      if (stale()) return false;
      if (!Array.isArray(ds)) ds = null;
      let x = ds && ds.find((y) => y.id === was);
      if (x && x.state === 'pending') return false;
      let next = (!x && ds && ds.find((y) => y.state === 'pending' && y.replaces === was)) || null;
      if (!next && (!x || x.state === 'untold')) {
        let o = null;
        try { o = await src.draft(was); } catch (_) { if (!ds) return false; }
        if (stale()) return false;
        if (o && o.state === 'pending') { if (o.id === was) return false; next = o; }   // changed: its newer revision waits
        else if (o && o.state) x = o;
      }
      const state = x ? x.state : 'untold', at = { at: HY.clock((x && x.outcome_at) || HY.now()) };
      const head = next ? t('ap.ended.changed') : t('out.' + state + '.title', at);
      over = head;
      if (ed) { clearTimeout(ed.timer); ed.timer = 0; }
      endedSlot.replaceChildren(h('div', { class: 's-err', role: 'status', id: 'ap-ended' }, h('h2', null, head),
        next ? null : h('p', null, t('out.' + state + '.body', at)),
        next ? h('button', { type: 'button', id: 'ap-ended-show', class: 's-btn', onclick: () => go({ screen: 'approval', id: next.id }) }, t('ap.ended.show')) : null));
      update();
      return true;
    };
    paint();
    // a draft that arrives (or ends) while this one is open: only the list beside it is drawn again; the draft, the
    // text field and the focus stay where they are (focus on a row of the list goes back to the same row)
    relist = async () => {
      let ds = null;
      try { ds = await src.drafts(); } catch (_) { return; }
      if (my !== renderId || !facts || !Array.isArray(ds)) return;
      const now = ds.filter((x) => x && x.state === 'pending' && x.id !== d.id);
      if (now.map((x) => x.id).join() === others.map((x) => x.id).join()) return;
      others = now;
      const a = document.activeElement, focusId = a && facts.queue && within(a, facts.queue) ? a.getAttribute('id') : null;
      const q = queueSection(others);
      if (facts.queue) facts.queue.remove();
      if (q) facts.aside.append(q);
      facts.queue = q;
      const back = focusId && document.getElementById(focusId);
      if (back) back.focus();
    };
    if (typeof window.removeEventListener === 'function') {
      window.addEventListener('scroll', check, { passive: true }); window.addEventListener('resize', check);
      offs.push(() => { window.removeEventListener('scroll', check); window.removeEventListener('resize', check); });
    }
    if (typeof requestAnimationFrame === 'function') requestAnimationFrame(() => requestAnimationFrame(check));
    later(() => { armed = true; update(); }, ARM_MS);
    // one press sends once: the page names the draft and the hash of exactly what it shows; the daemon checks both
    async function trySend() {
      if (send.getAttribute('aria-disabled') === 'true') { if (usable && !seen) target().focus(); say(note.textContent); return; }
      if (ed || saving) {
        // the last typing is kept and shown first; a refused or failed keeping never sends the old text
        busy = true; update();
        const r = await keep();
        busy = false; rearm();
        if (my !== renderId) return;
        if (!r.ok) { update(); return; }
        closeEdit();
      }
      // a change that brought something new to see (a tag dropped, a box) just before: shown, Send needs another press
      if (Date.now() - noticeAt < 1500) { noticeAt = 0; said = t('ap.edit.check'); update(); return; }
      if (!(usable && seen && armed) || over) return;
      busy = true; update();
      const r = await src.send(d.id, d.hash);
      busy = false; rearm();
      // sent, or the draft ended meanwhile (expired, declined or replaced elsewhere, chat taken off the list), or it was
      // changed on a card (the screen opens the newer revision): the screen shows the outcome and says why
      // (the tagged members could not be checked, or Halyard is about to close for an update: the draft waits on, the
      // screen stays and says why)
      if (r.ok || r.error === 'expired' || (r.error === 'not_pending' && !['changed', 'not_opened', 'members_unknown', 'updating'].includes(r.reason))) {
        if (!r.ok) say(why(r));
        if (r.ok && await onward(d, 'sent', my)) return;
        App.show(src, { ...route, state: '' });
        return;
      }
      note.dataset.kept = '1'; note.setAttribute('class', 'hint s-hot');
      note.textContent = why(r);
      update();
    }
    // Send later: the dialog shows the moment and the way it takes; its button is the press, for this draft's hash and
    // that way. One WhatsApp did not clearly take is under Scheduled: this screen says so instead of moving on.
    async function tryLater() {
      if (!sendLater || sendLater.getAttribute('aria-disabled') === 'true') { if (usable && !seen) target().focus(); say(note.textContent); return; }
      if (ed || saving) {
        // the last typing is kept and shown first, as for Send
        busy = true; update();
        const k = await keep();
        busy = false; rearm();
        if (my !== renderId) return;
        if (!k.ok) { update(); return; }
        closeEdit();
      }
      if (Date.now() - noticeAt < 1500) { noticeAt = 0; said = t('ap.edit.check'); update(); return; }
      if (!(usable && seen && armed) || over) return;
      busy = true; update();
      const r = await laterDialog(t('act.send_later'), t('sl.lead'), t('act.send_later'), (at, way) => src.scheduleSet(d.id, d.hash, at, way), null, d.suggest, { id: d.id });
      busy = false; rearm();
      if (my !== renderId) return;
      if (!r) { update(); return; }
      laterDone.set(d.id, { outcome: r.outcome, way: r.way });
      say(laterSaid(r));
      if (r.outcome === 'scheduled' && await onward(d, 'scheduled', my)) return;
      App.show(src, { ...route, state: '' });
    }
    const told = new Set();                     // screen readers hear the time left at 60, 30 and 10 seconds, not every second
    const tick = () => {
      const left = (d.expires_at - HY.now()) / 1000;
      clock.textContent = t('ap.left', { t: HY.left(left) });
      clock.setAttribute('class', 's-clock' + (left <= 300 ? ' s-hot' : ''));
      const mark = [10, 30, 60].find((m) => left <= m && left > 0);
      if (mark && !told.has(mark)) { told.add(mark); say(t('ap.left_say', { n: mark })); }
      if (left <= 0) App.show(src, { ...route, state: '' });
    };
    tick(); every(tick, 1000);
    // a change made on the card in the chat reaches this screen before a press can send the old text
    poll(async () => {
      if (my !== renderId) return false;
      if (busy || saving) return true;
      let list;
      try { list = await src.drafts(); } catch (err) { return true; }
      if (my !== renderId) return false;
      if (busy || saving || list.some((x) => x.id === d.id && x.state === 'pending')) return true;
      const next = list.find((x) => x.state === 'pending' && x.replaces === d.id && x.edited_by && !ownEdits.has(x.id));
      if (!next) return true;
      const nd = await src.draft(next.id);
      if (my !== renderId) return false;
      if (!nd || nd.state !== 'pending' || busy || saving) return true;
      const typed = ed ? ed.area.value : null, dirty = !!(ed && ed.dirty);
      take(nd, true);
      if (ed && dirty) { ed.start = d.id; ed.kept = false; ed.failed = false; ed.dirty = false; ed.area.value = typed; said = t('ap.edit.conflict'); }
      else if (ed) { clearTimeout(ed.timer); ed = null; }
      paint();
      say(t('ap.edit.from_card'));
      return true;
    }, 2000);
    if (route.state === 'sending' && src.kind === 'demo' && !onwards) { seen = armed = true; update(); later(trySend, 50); }
    // the demo's pictures of the dialog: Send later pressed on a draft that was read
    if (/^later/.test(route.state || '') && src.kind === 'demo' && !onwards) { seen = armed = true; update(); later(tryLater, 50); }
  }

  function warnings(d) {
    const w = [], add = (head, body) => w.push(h('p', null, HY.ic('stop'), h('span', null, h('b', null, head), ' ', body)));
    if (d.to.first_time) add(t('ap.w.first'), t('ap.w.first.body'));
    if (d.to.kind !== 'group' && !d.to.number) add(t('ap.w.lid'), t('ap.w.lid.body'));
    const hidden = HY.hiddenCount(d.text) + HY.hiddenCount(d.to.name) + (d.file ? HY.hiddenCount(d.file.name) + HY.hiddenCount(d.file.path) : 0) +
      (d.mentions || []).reduce((n, m) => n + HY.hiddenCount(m.name), 0);
    if (hidden) add(HY.plural('ap.w.hidden', hidden), t('ap.w.hidden.body'));
    // joiners inside emoji and words are left as they are, but many of them could carry hidden bits; the Send card leaves such a draft to this window
    const many = [d.text, d.file && d.file.name].filter(Boolean).filter(HY.manyJoiners);
    if (many.length) { const n = many.reduce((a, s) => a + HY.joiners(s), 0); add(HY.plural('ap.w.joiners', n), t('ap.w.joiners.body')); }
    if (d.file && d.file.mismatch) add(t('ap.w.mismatch'), t('ap.w.mismatch.body', { said: d.file.mime, is: d.file.detected }));
    if (d.to.kind === 'group') add(typeof d.to.members === 'number' ? HY.plural('ap.w.group', d.to.members) : t('ap.w.group_unknown'), t('ap.w.group.body'));
    if (d.to.name_source === 'self') add(t('ap.w.self'), t('ap.w.self.body'));
    if (!d.text && !d.file) add(t('ap.w.empty'), '');
    return w;
  }

  /** One draft: a card with the message (who drafted it and the time left, the recipient, the warnings, the whole
   * text, the file, and the place for Not now and Send) and beside it every fact that is part of the press, then the
   * other drafts that wait. live is {clock, others} while the draft waits, null for an outcome.
   * Returns {el, box, seen, decide}. */
  function draftView(d, st, live) {
    const c = d.to, past = !live;
    // a fact: its icon and label (dt), its value and notes (dd); the label stays above the value at every width
    const fact = (icon, k, ...v) => h('div', { class: 's-fact' + (icon === 'marks' ? ' warn' : '') }, h('dt', null, h('span', { class: 'ico' }, HY.ic(icon)), k), h('dd', null, ...v));
    const own = c.own ? h('small', { class: 's-own' }, t('ap.f.own')) : null;
    const who = h('dl', { class: 's-facts' },
      fact(c.kind === 'group' ? 'group' : 'person', t('ap.f.to'), c.name ? HY.shown(c.name) : h('span', { class: 's-dim' }, t('ap.f.noname')), h('small', { class: c.name_source === 'self' ? 's-hot' : null }, t('src.' + c.name_source))),
      c.kind === 'group' ? fact('link', t('ap.f.group_id'), h('span', { class: 's-mono' }, ltr(c.jid)), h('small', null, typeof c.members === 'number' ? HY.plural('ap.f.members', c.members) : t('ap.f.members_unknown')))
        : fact('phone', t('ap.f.number'), c.number ? h('b', null, ltr(c.number)) : h('b', { class: 's-hot' }, t('ap.f.number_unknown')), own, h('small', { class: 's-mono' }, ltr(c.jid))),
      fact('eye', t('ap.f.chat'), t(c.kind === 'group' ? 'kind.group' : 'kind.direct'), h('small', null, t(c.readable === true ? 'ap.f.readable' : c.readable === false ? 'ap.f.unreadable' : 'ap.f.readable_unknown'))),
      fact('send', t('ap.f.from'), fromOf(d, st)),
      tagFacts(d, fact),
      // the one line about read marks: part of the draft, shown only while it waits and only when something is unread
      !past && d.marks_read > 0 ? fact('marks', t('ap.f.marks'), HY.plural('ap.f.marks', d.marks_read),
        d.marks_total > d.marks_read ? h('small', { class: 's-hot' }, t('ap.f.marks.capped', { n: d.marks_read, total: d.marks_total, rest: d.marks_total - d.marks_read })) : null,
        h('small', null, t(c.kind === 'group' ? 'ap.f.marks.group' : 'ap.f.marks.direct')),
        h('small', null, t('ap.f.marks.unseen'))) : null);
    const editable = !!(live && live.onEdit && d.editable), editing = !!(live && live.editor);
    const box = h('div', { class: 's-msgbox' + (editable ? ' can' : ''), tabindex: '0', role: 'region', 'aria-label': t('ap.f.whole'), hidden: editing ? true : null,
      onclick: editable ? () => live.onEdit() : null },
      d.text ? withTags(d.text, d.mentions || []) : h('span', { class: 's-dim' }, t('ap.f.no_text')));
    // the person's own change: "Edited by you" with Undo (back to the AI's text), and the AI's tags it no longer notifies
    const edited = live && d.edited ? h('p', { class: 's-edited' }, h('span', null, t('ap.edited')), h('button', { type: 'button', class: 's-link', onclick: () => live.onUndo() }, t('ap.undo'))) : null;
    const lost = live ? (d.dropped_mentions || []).map((m) => h('p', { class: 's-lost s-hot' }, HY.tn('ap.lost', { name: m.name ? HY.shown(m.name) : m.number ? ltr(m.number) : t('ap.f.tag_noname') }))) : [];
    if (live && d.dropped_all) lost.push(h('p', { class: 's-lost s-hot' }, t('ap.lost_all')));
    const plain = (d.plain_at || []).length ? h('p', { class: 's-plainat s-hot' }, t('ap.f.plain_at'), ' ', HY.shown(d.plain_at.join(', '))) : null;
    const lines = d.text ? d.text.split(/\r\n|\r|\n/).length : 0, chars = shownLength(d.text || '', d.mentions || []);
    const seen = h('span');
    const warn = past ? [] : warnings(d);
    // changed on the card in the chat since the AI made it: read it again
    if (live && live.fromCard) warn.unshift(h('p', null, HY.ic('stop'), h('span', null, h('b', null, t('ap.edit.from_card')))));
    const count = h('span', null, HY.plural('ap.f.chars', chars), ' · ', HY.plural('ap.f.lines', lines));
    const decide = h('div', { class: 's-decide' });
    // the recipient once more under the title, large: the name, then the number (or the group's size) and the name's source
    const sub = [c.kind === 'group' ? (typeof c.members === 'number' ? HY.plural('ap.f.members', c.members) : t('ap.f.members_unknown')) : c.number ? ltr(c.number) : t('ap.f.number_unknown'),
      c.own ? [' · ', t('ap.f.own')] : null, ' · ', t('src.' + c.name_source)];
    const card = h('article', { class: 's-box s-main' },
      live ? h('header', { class: 's-band' }, HY.ic('bot'), h('p', null, HY.tn('ap.by', { client: clientOf(d), at: HY.clock(d.created_at) })), live.clock) : null,
      live ? h('div', { class: 's-to' }, avatar(c, true), h('div', null, title(t('ap.title')), h('p', { class: 'nm' }, t('home.to'), ' ', nameOf(c)), h('p', { class: 'sub' }, sub))) : null,
      warn.length ? h('div', { class: 's-warn', role: 'note', 'aria-label': t('ap.w.label') }, warn) : null,
      h('section', { class: 's-msg', 'aria-labelledby': 'h-msg' },
        h('div', { class: 's-msghead' }, h('h2', { id: 'h-msg', class: 's-k' }, t('ap.f.whole')),
          editable && !editing ? h('button', { type: 'button', class: 's-link', onclick: () => live.onEdit() }, HY.ic('edit'), t('ap.edit')) : null),
        box, editing ? live.editor : null, edited, lost, plain,
        h('p', { class: 's-msgmeta' }, count, past ? null : seen)),
      d.file ? fileFacts(d.file) : null,
      live ? decide : null);
    const others = live ? live.others : [];
    const queue = queueSection(others);
    const aside = h('aside', { class: 's-stack s-aside' },
      h('section', { class: 's-box s-pad', 'aria-labelledby': 'h-who' }, h('h2', { id: 'h-who', class: 's-sechead' }, t('ap.before')), who),
      queue);
    return { el: h('div', { class: 's-draft' + (past ? ' s-sec' : '') }, card, aside), box, seen, decide, count, aside, queue };
  }
  /** The other drafts that wait, beside the open one (null when there are none). Each row has an id that stays the
   * same, so the focus can go back to it when the list is drawn again (relist). */
  function queueSection(others) {
    if (!others.length) return null;
    return h('section', { class: 's-box s-queue', 'aria-labelledby': 'h-also' }, h('h2', { id: 'h-also', class: 's-k' }, t('ap.also')),
      others.map((x) => {
        const left = (x.expires_at - HY.now()) / 1000;
        return h('button', { type: 'button', id: 'also-' + x.id, class: 's-qrow', onclick: () => go({ screen: 'approval', id: x.id }) }, avatar(x.to),
          h('span', { class: 'nm' }, h('b', null, nameOf(x.to)), h('small', null, x.file ? [HY.line(x.file.name), ' · '] : null, HY.line(x.text || ''))),
          h('span', { class: 'left' + (left <= 300 ? ' s-hot' : '') }, HY.left(left)));
      }));
  }
  // Coming to the front (docs/APP_SHELL.md): after Send or Not now the next waiting draft opens, with one line on top
  // about the one before; none waiting, or the person pressing just then: the outcome stays as before.
  const frontMem = { told: null };
  async function onward(d, kind, my) {
    let ds = null;
    try { ds = await src.drafts(); } catch (_) { ds = null; }
    if (my !== renderId || !Array.isArray(ds) || held()) return false;
    const next = ds.find((x) => x && x.state === 'pending' && x.id !== d.id && !(x.expires_at <= HY.now()));
    if (!next) return false;
    frontMem.told = { id: next.id, kind, to: d.to };
    go({ screen: 'approval', id: next.id });
    return true;
  }
  /** The line about the draft before, on the next one's screen (once); true when it was drawn. */
  function toldBefore(main, d) {
    const told = frontMem.told;
    frontMem.told = null;
    if (!told || told.id !== d.id) return false;
    main.append(h('p', { class: 's-front', id: 'ap-told', role: 'status' },
      HY.tn(told.kind === 'sent' ? 'front.next.sent' : told.kind === 'scheduled' ? 'front.next.scheduled' : 'front.next.declined', { name: nameOf(told.to) })));
    return true;
  }
  /** Who the message notifies: each tagged member by name and number (the id below), and everyone in the group. */
  function tagFacts(d, fact) {
    const ms = d.mentions || [];
    if (!ms.length && !d.mention_all) return null;
    const lines = ms.map((m) => h('span', { class: 's-tag' },
      m.name ? HY.shown(m.name) : h('span', { class: 's-hot' }, t('ap.f.tag_noname')),
      ' ', m.number ? ltr('(' + m.number + ')') : h('span', { class: 's-dim' }, t('ap.f.tag_nonumber')),
      m.name_source === 'self' ? h('small', { class: 's-hot' }, t('src.self')) : null,
      h('small', { class: 's-mono' }, ltr(m.jid))));
    if (d.mention_all) lines.push(h('b', { class: 's-tag s-hot' }, typeof d.to.members === 'number' ? t('ap.f.tag_all', { members: HY.plural('ap.f.members', d.to.members) }) : t('ap.f.tag_all_unknown')));
    return fact('group', t('ap.f.tags'), ...lines);
  }
  /** The text cut at its tags: plain pieces as strings, each tag ("@" and the member's id) as {m, tok}. A tag is the
   * first member token found that is not followed by a letter, digit or "_" (the longest one where two start alike). */
  function tagParts(text, ms) {
    const ats = ms.map((m) => m.at).filter((a) => a && a.length > 1).sort((a, b) => b.length - a.length);
    if (!ats.length) return text ? [text] : [];
    const out = [], word = /[\p{L}\p{N}_]/u;
    let rest = text;
    while (rest) {
      let at = -1, tok = '';
      for (const a of ats) {
        let i = rest.indexOf(a);
        while (i >= 0 && word.test(rest.charAt(i + a.length))) i = rest.indexOf(a, i + 1);
        if (i >= 0 && (at < 0 || i < at)) { at = i; tok = a; }
      }
      if (at < 0) { out.push(rest); break; }
      if (at > 0) out.push(rest.slice(0, at));
      out.push({ m: ms.find((x) => x.at === tok), tok });
      rest = rest.slice(at + tok.length);
    }
    return out;
  }
  // what a tag reads as after its "@": the member's name, else the number, else the id
  const tagName = (p) => p.m.name || p.m.number || p.tok.slice(1);
  /** The text as the receiver sees it: each tag as "@" and the member's name, the number in the tooltip. Everything
   * else through HY.shown, so hidden characters still show as boxes. */
  function withTags(text, ms) {
    const parts = tagParts(text, ms);
    if (!parts.some((p) => typeof p !== 'string')) return HY.shown(text, { lines: true });
    const out = h('span');
    for (const p of parts) out.append(typeof p === 'string' ? HY.shown(p, { lines: true }) : h('b', { class: 's-mention', title: p.m.number || p.m.jid }, '@', HY.shown(tagName(p))));
    return out;
  }
  /** How many characters the receiver sees: a tag counts as "@" and the shown name, not its hidden number form. */
  const shownLength = (text, ms) => tagParts(text, ms).reduce((n, p) => n + [...(typeof p === 'string' ? p : '@' + tagName(p))].length, 0);
  const clockOf = (sec) => Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0');
  function fileFacts(f) {
    const fact = (k, ...v) => h('div', { class: 's-fact' }, h('dt', null, k), h('dd', null, ...v));
    let pre;
    if (f.preview && f.preview.kind === 'image' && f.preview.url) pre = h('img', { class: 's-preview', src: f.preview.url, alt: t('ap.f.preview_alt') });
    else if (f.preview && f.preview.kind === 'text') pre = h('div', { class: 's-msgbox s-mono' }, HY.shown((f.preview.lines || []).join('\n'), { lines: true }));
    else if (f.seconds > 0) pre = h('div', { class: 's-nopre' }, t('ap.f.no_play'));
    else pre = h('div', { class: 's-nopre' }, t('ap.f.no_preview'));
    // the file inside the message card: its preview (or why there is none) beside its facts
    return h('section', { class: 's-file', 'aria-labelledby': 'h-file' }, h('h2', { id: 'h-file', class: 's-k' }, HY.ic('file'), ' ', t('ap.f.file')),
      h('dl', { class: 's-facts' },
        fact(t('ap.f.name'), HY.shown(f.name)),
        fact(t('ap.f.path_label'), h('span', { class: 's-mono' }, ltr(f.path)), h('small', { class: 's-hot' }, t('ap.f.path_note'))),
        fact(t('ap.f.size'), HY.bytes(f.size), h('small', null, HY.plural('ap.f.bytes', f.size))),
        f.seconds > 0 ? fact(t('ap.f.length'), ltr(clockOf(f.seconds)), h('small', null, t(f.voice ? 'ap.f.voice' : 'ap.f.audio'))) : null,
        fact(t('ap.f.type'), f.detected, f.mismatch ? h('small', { class: 's-hot' }, t('ap.f.type_said', { said: f.mime })) : null),
        fact(t('ap.f.hash'), h('span', { class: 's-mono' }, ltr(f.sha256)))),
      h('div', { class: 's-pre' }, pre));
  }
  function outcomeView(d) {
    const bad = outcomeHot(d.state), at = HY.clock(d.outcome_at || HY.now());
    return h('div', { class: 's-outcome' + (bad ? ' bad' : ''), role: 'status' },
      HY.ic(d.state === 'sent' ? 'done' : bad ? 'stop' : 'idle', 'big'),
      title(t('out.' + d.state + '.title', { at })),
      d.state === 'sent' ? h('p', null, h('b', null, HY.tn('out.sent.to', { to: nameOf(d.to) }))) : null,
      h('p', null, d.state === 'scheduled' ? laterBody(d.id) : t('out.' + d.state + '.body', { at })),
      d.error ? h('p', { class: 's-mono' }, HY.shown(d.error)) : null);
  }

  /** A plain "are you sure" dialog. Cancel has the focus. */
  function ask(head, body, yes) {
    return new Promise((resolve) => {
      const end = (v) => { dlg.close(); dlg.remove(); resolve(v); };
      const no = h('button', { type: 'button', class: 's-btn2', onclick: () => end(false) }, t('act.cancel'));
      const dlg = h('dialog', { class: 's-dialog', 'aria-labelledby': 'ask-h' }, h('h2', { id: 'ask-h' }, head), h('p', null, body),
        h('div', { class: 's-acts' }, no, h('button', { type: 'button', class: 's-btn', onclick: () => end(true) }, yes)));
      dlg.addEventListener('cancel', (e) => { e.preventDefault(); end(false); });
      layer().append(dlg); dlg.showModal(); no.focus();
    });
  }
  // In the first-run steps the toast sits at the top: at the bottom it covered Continue
  function toast(text) {
    const el = h('div', { class: 's-toast' + (route.screen === 'setup' ? ' s-top' : ''), role: 'status' }, text);
    layer().append(el); setTimeout(() => el.remove(), 4000);
  }

  // ---------------------------------------------------------------- Send later
  // The stored schedules (the daemon's scheduled table): those that simply wait, and those that need the person
  // (missed, stopped, not sent, outcome unknown). A window without them (an older Halyard) shows none.
  const canLater = () => typeof src.scheduled === 'function' && typeof src.scheduleSet === 'function';
  const scheduledOf = () => (canLater() ? src.scheduled().then((x) => (Array.isArray(x) ? x : []), () => []) : Promise.resolve([]));
  const needsYou = (s) => (s.pending || 0) + (s.scheduled && s.scheduled.needs ? s.scheduled.needs : 0);
  const pad2 = (n) => String(n).padStart(2, '0');
  const ymd = (ms) => { const x = new Date(ms); return x.getFullYear() + '-' + pad2(x.getMonth() + 1) + '-' + pad2(x.getDate()); };
  const noon = (date) => { const p = String(date).split('-').map(Number); return Date.UTC(p[0], p[1] - 1, p[2], 12); };
  const utcFmt = (o) => { try { return new Intl.DateTimeFormat(HY.lang, { numberingSystem: 'latn', timeZone: 'UTC', ...o }); } catch (e) { return new Intl.DateTimeFormat('en', { timeZone: 'UTC', ...o }); } };
  /** A moment as the computer's time zone shows it now (the daemon's reading): weekday, date, time, zone and offset. */
  const whenOf = (l) => !l || !l.date ? '' : t('sl.when', { day: utcFmt({ weekday: 'long' }).format(noon(l.date)),
    date: utcFmt({ day: 'numeric', month: 'long', year: 'numeric' }).format(noon(l.date)), time: l.time,
    zone: (l.zone && /^[A-Za-z]{2,5}$/.test(l.zone) ? l.zone + ', ' : '') + 'UTC' + l.offset });
  const SL_WHY = ['late', 'unlinked', 'account', 'chat_removed', 'member_left', 'altered', 'whatsapp', 'offline', 'crash', 'no_answer',
    'wa_refused', 'wa_full', 'wa_failed', 'taken_back', 'take_back_accepted', 'no_word'];
  // the same reason said for one handed to WhatsApp: it happened at the hand-over, not at its moment
  const SL_WA_WHY = ['offline', 'no_answer', 'crash'];
  const missedWhy = (x) => {
    const r = SL_WHY.includes(x.reason) ? x.reason : x.state === 'unknown' ? 'crash' : x.state === 'not_sent' ? 'whatsapp' : 'late';
    return t('sl.why.' + (x.way === 'whatsapp' && SL_WA_WHY.includes(r) ? 'wa_' + r : r));
  };
  // The two ways a message sent later takes (internal/approval/native.go), chosen by Halyard and shown before the
  // press and in the list: handed to WhatsApp, which sends it by itself (the computer can be off), or Halyard's clock
  // (the computer must be on then). A way the daemon does not name is Halyard's clock.
  const wayOf = (w) => (w === 'whatsapp' ? 'whatsapp' : 'clock');
  const wayIcon = (way) => HY.ic(way === 'whatsapp' ? 'send' : 'clock');
  // refusals after which the message still goes out at its time, or may (WhatsApp holds it): said where the person
  // pressed, and nothing else on the page changes
  // (send_now_held: Send now on one WhatsApp holds, refused while taking it back is not proven to keep it back)
  const STILL_GOES = ['handing', 'kept', 'kept_offline', 'kept_refused', 'kept_account', 'not_known', 'send_now_held'];
  // what became of a press on Send later in this window, by draft id: its outcome view says the way
  const laterDone = new Map();
  const laterSaid = (r) => (r.outcome === 'not_sent' ? t('sl.said.not_sent') : r.outcome === 'unknown' ? t('sl.said.unknown')
    : wayOf(r.way) === 'whatsapp' ? t('sl.said.wa', { when: r.when }) : t('sl.said', { when: r.when }));
  const laterBody = (id) => {
    const x = laterDone.get(id);
    if (!x) return t('out.scheduled.any');         // scheduled elsewhere (the card, the chat): the list says how it goes out
    if (x.outcome === 'not_sent') return t('sl.said.not_sent');
    if (x.outcome === 'unknown') return t('sl.said.unknown');
    return wayOf(x.way) === 'whatsapp' ? t('out.scheduled.wa') : t('out.scheduled.body');
  };

  /** Send later's dialog: the day and the time, read in the computer's time zone by the daemon; the moment that makes
   * (a time that does not exist that day is moved forward and says so; one that happens twice is picked by the
   * person); the fixed sentence; Cancel (focused) and the press. press(at) carries it out. suggest, the AI's suggested
   * moment of a draft ({at (ms), local}), fills the day and the time while it is 2 minutes to 14 days ahead, named as the
   * AI's suggestion; the person checks it and presses as for any time. about names the message ({id} a draft, {schedule,
   * clock} a stored one): each moment comes with the way it takes, shown under it, and press(at, way) names that way;
   * when the way changed meanwhile nothing is pressed, the new way is shown and the press arms again ARM_MS later.
   * Resolves with the answer and the moment's words ({ok, when}), or null when the person cancelled. */
  function laterDialog(head, lead, yes, press, shown, suggest, about) {
    return new Promise((resolve) => {
      const start = new Date(HY.now() + 60 * 60000);
      start.setMinutes(Math.ceil(start.getMinutes() / 5) * 5, 0, 0);
      const inRange = (ms) => ms >= HY.now() + 2 * 60000 && ms <= HY.now() + 14 * 86400000;
      const sl = suggest && Number(suggest.at) > 0 && inRange(Number(suggest.at)) && suggest.local && /^\d{4}-\d{2}-\d{2}$/.test(String(suggest.local.date)) &&
        /^\d{2}:\d{2}$/.test(String(suggest.local.time)) ? suggest.local : null;
      const demo = src.kind === 'demo' ? { later_gap: ['2027-03-28', '02:30'], later_twice: ['2027-10-31', '02:30'] }[route.state] : null;
      const day = h('input', { type: 'date', id: 'sl-day', value: demo ? demo[0] : sl ? sl.date : ymd(start.getTime()), min: ymd(HY.now()), max: ymd(HY.now() + 14 * 86400000) });
      const time = h('input', { type: 'time', id: 'sl-time', value: demo ? demo[1] : sl ? sl.time : pad2(start.getHours()) + ':' + pad2(start.getMinutes()) });
      const sugg = sl && !demo ? h('p', { class: 'hint s-suggest', id: 'sl-suggest' }, t('sl.suggest')) : null;
      const what = h('div', { class: 's-when', 'aria-live': 'polite' }), note = h('p', { class: 'hint', 'aria-live': 'polite' });
      // the way of the chosen moment: WhatsApp sends it by itself, or the computer must be on (today's sentence)
      const how = h('div', { class: 's-how', id: 'sl-how', 'aria-live': 'polite' });
      const go = h('button', { type: 'button', id: 'sl-go', class: 's-btn', 'aria-disabled': 'true' }, yes);
      // a moment filled in from the AI's suggestion: the press arms ARM_MS after the first moment is shown, as on the card
      let at = 0, way = '', words = '', asked = 0, busy = false, armed = !sl || !!demo, arming = false;
      const end = (v) => { dlg.close(); dlg.remove(); resolve(v); };
      const no = h('button', { type: 'button', class: 's-btn2', onclick: () => end(null) }, t('act.cancel'));
      const ready = (v, w) => { at = v; words = w || ''; go.setAttribute('aria-disabled', at && way && armed ? 'false' : 'true'); };
      const showWay = (w) => {
        way = w ? wayOf(w) : '';
        how.dataset.way = way;
        how.replaceChildren(...(!way ? [] : way === 'whatsapp'
          ? [h('p', { class: 's-on' }, wayIcon(way), h('span', null, t('sl.way.wa'))), h('p', { class: 'hint' }, t('sl.way.wa.more'))]
          : [h('p', { class: 's-on' }, wayIcon(way), h('span', null, t('sl.on')))]));
      };
      const choose = (c) => {
        const good = inRange(c.at);
        note.textContent = good ? '' : t('sl.range');
        note.setAttribute('class', good ? 'hint' : 'hint s-hot');
        showWay(good ? c.way : '');
        ready(good ? c.at : 0, whenOf(c.local));
      };
      const read = async () => {
        const n = ++asked;
        showWay(''); ready(0); note.textContent = '';
        if (!day.value || !time.value) { what.replaceChildren(h('p', null, t('sl.pick'))); return; }
        let r = null;
        try { r = await src.scheduleResolve(day.value, time.value, about || null); } catch (e) { r = null; }
        if (n !== asked) return;
        if (!armed && !arming) { arming = true; later(() => { armed = true; ready(at, words); }, ARM_MS); }
        const ch = (r && Array.isArray(r.choices)) ? r.choices : [];
        if (!ch.length) { what.replaceChildren(h('p', { class: 's-hot' }, t('sl.pick'))); return; }
        if (r.twice) {
          // the person picks which of the two: nothing is chosen for them
          what.replaceChildren(h('p', { class: 's-hot' }, t('sl.twice', { time: time.value })), h('div', { class: 's-choices', role: 'radiogroup' }, ch.map((c, i) =>
            h('label', { class: 's-choice', for: 'sl-c' + i }, h('input', { type: 'radio', name: 'sl-c', id: 'sl-c' + i, onchange: () => choose(c) }), h('span', null, whenOf(c.local))))));
          return;
        }
        what.replaceChildren(r.gap ? h('p', { class: 's-hot' }, t('sl.gap', { time: time.value, when: whenOf(ch[0].local) })) : h('p', null, h('b', null, whenOf(ch[0].local))));
        choose(ch[0]);
      };
      for (const el of [day, time]) { el.addEventListener('change', read); el.addEventListener('input', read); }
      go.addEventListener('click', async () => {
        if (!at || !way || busy || !armed) return;
        busy = true; go.setAttribute('aria-disabled', 'true');
        let r;
        try { r = await press(at, way); } catch (e) { r = { ok: false, error: 'internal' }; }
        busy = false;
        if (r && r.ok) { end({ ...r, when: words }); return; }
        // the way changed since it was shown: nothing was pressed; the new way stands and the press arms again later
        const changed = !!r && r.reason === 'way_changed';
        if (changed) { armed = false; arming = true; later(() => { armed = true; ready(at, words); }, ARM_MS); }
        await read();
        if (changed && at && (r.way === 'whatsapp' || r.way === 'clock')) { showWay(r.way); ready(at, words); }
        note.textContent = why(r); note.setAttribute('class', 'hint s-hot');
      });
      const dlg = h('dialog', { class: 's-dialog s-later', 'aria-labelledby': 'sl-h' }, h('h2', { id: 'sl-h' }, head), lead ? h('p', null, lead) : null, shown || null,
        h('div', { class: 's-pickrow' }, h('label', { for: 'sl-day' }, h('span', null, t('sl.day')), day), h('label', { for: 'sl-time' }, h('span', null, t('sl.time')), time)),
        sugg, what, how, note,
        h('div', { class: 's-acts' }, no, go));
      dlg.addEventListener('cancel', (e) => { e.preventDefault(); end(null); });
      layer().append(dlg); dlg.showModal(); no.focus(); read();
    });
  }
  /** Scheduled (or, needs, Missed): each message with its recipient, its text, its moment in the computer's zone now
   * and what can be done: Cancel, Change time and Send now while it waits; Send now, New time and Delete once it needs
   * the person, with why it was not sent, and "Use Halyard's clock" for one WhatsApp refused. A waiting one says which
   * way it takes (handed to WhatsApp, or Halyard's clock); what each way means stands once over the list. */
  function laterSection(list, needs, where) {
    const hid = 'h-sl-' + (needs ? 'missed' : 'wait') + '-' + where;
    const ways = new Set(list.map((x) => wayOf(x.way)));
    const rowOf = (x) => {
      const d = x.message, way = wayOf(x.way);
      // being sent or handed to WhatsApp right now: nothing to press. Held by WhatsApp while Halyard can no longer take it
      // back (unlinked, another account): pressing would only say so, so nothing to press either
      const busyNow = x.state === 'sending' || x.state === 'handing' || (x.state === 'with_whatsapp' && (x.reason === 'unlinked' || x.reason === 'account'));
      const refused = x.state === 'not_sent' && (x.reason === 'wa_refused' || x.reason === 'wa_full');
      let row = null;
      const acts = busyNow ? [] : needs
        ? [h('button', { type: 'button', id: 'sl-now-' + x.id, class: 's-btn', onclick: () => laterNow(x, row) }, t('act.send_now')),
          h('button', { type: 'button', id: 'sl-new-' + x.id, class: 's-btn2', onclick: () => laterMove(x, row) }, t('act.new_time')),
          refused ? h('button', { type: 'button', id: 'sl-clock-' + x.id, class: 's-btn2', onclick: () => laterMove(x, row, true) }, t('act.use_clock')) : null,
          h('button', { type: 'button', id: 'sl-del-' + x.id, class: 's-btn2', onclick: () => laterCancel(x, 'sl.said.deleted', row) }, t('act.delete'))].filter(Boolean)
        : [h('button', { type: 'button', id: 'sl-cancel-' + x.id, class: 's-btn2', onclick: () => laterCancel(x, 'sl.said.cancelled', row) }, t('act.cancel')),
          h('button', { type: 'button', id: 'sl-move-' + x.id, class: 's-btn2', onclick: () => laterMove(x, row) }, t('act.change_time')),
          h('button', { type: 'button', id: 'sl-now-' + x.id, class: 's-btn2', onclick: () => laterNow(x, row) }, t('act.send_now'))];
      const state = x.state === 'sending' ? t('sl.sending') : x.state === 'handing' ? t('sl.handing')
        : x.state === 'with_whatsapp' && ['take_back', 'unlinked', 'account'].includes(x.reason) ? t('sl.wa.' + x.reason) : '';
      row = h('article', { class: 's-ask s-later-row' + (needs ? ' hot' : ''), id: 'sl-row-' + x.id, 'data-way': way },
        h('div', { class: 'who' }, avatar(d.to), h('div', null, h('h3', null, t('home.to'), ' ', nameOf(d.to)),
          h('p', { class: 'from' + (needs ? ' s-hot' : '') }, t(needs ? 'sl.due' : 'sl.at', { when: whenOf(x.local) })))),
        h('p', { class: 'in' }, d.file ? [HY.line(d.file.name), ' · '] : null, HY.line(d.text || '')),
        needs ? null : h('p', { class: 's-way' }, wayIcon(way), h('span', null, t(way === 'whatsapp' ? 'sl.way.wa.name' : 'sl.way.clock.name'))),
        needs ? h('p', { class: 's-hot' }, missedWhy(x)) : state ? h('p', x.reason && x.state === 'with_whatsapp' ? { class: 's-hot' } : null, state) : null,
        h('div', { class: 'end' }, acts));
      return row;
    };
    return h('section', { class: 's-sec', 'aria-labelledby': hid },
      h('h2', { id: hid }, t(needs ? 'sl.missed.title' : 'sl.list.title')),
      h('p', null, t(needs ? 'sl.missed.lead' : ways.has('whatsapp') ? 'sl.list.lead_wa' : 'sl.list.lead')),
      needs ? null : ['whatsapp', 'clock'].filter((w) => ways.has(w)).map((w) =>
        h('p', { class: 's-on' }, wayIcon(w), h('span', null, t(w === 'whatsapp' ? 'sl.list.wa' : 'sl.list.clock')))),
      h('div', { class: 's-asks s-later-list' }, list.map(rowOf)));
  }
  /** A refusal after which the message still goes out (or may): said on its row, where the person pressed, and kept
   * there; nothing else on the page changes. */
  function stillGoes(row, r) {
    let shown = false;
    for (let p = row; p; p = p.parentNode) if (p === root) shown = true;
    if (!shown) { toast(why(r)); return; }
    say(why(r));
    let el = Array.from(row.childNodes).find((n) => n.nodeType === 1 && n.getAttribute('class') === 's-hot s-still');
    if (!el) { el = h('p', { class: 's-hot s-still' }); row.append(el); }
    el.textContent = why(r);
  }
  async function laterCancel(x, said, row) {
    const r = await src.scheduleCancel(x.id);
    if (r && !r.ok && STILL_GOES.includes(r.reason)) { stillGoes(row, r); return; }
    // one WhatsApp held: WhatsApp was asked to take it back and accepted the request (until a test proved more)
    if (r && r.ok) say(t(r.reason === 'take_back_accepted' && said === 'sl.said.cancelled' ? 'sl.said.cancelled_wa' : said)); else toast(why(r));
    App.show(src, { ...route, keep: true });
  }
  // A new time (clock: "Use Halyard's clock", after WhatsApp refused it): the dialog shows the way of the moment picked;
  // a refusal after which it still goes out stays on its row when the dialog is closed
  async function laterMove(x, row, clock) {
    let last = null;
    const r = await laterDialog(t(clock ? 'sl.clock.title' : 'sl.change.title'), clock ? t('sl.clock.lead') : null, t(clock ? 'act.use_clock' : 'sl.change.yes'),
      async (at, way) => (last = await src.scheduleChange(x.id, x.hash, at, way, !!clock)),
      h('p', { class: 's-msgline' }, t('home.to'), ' ', nameOf(x.message.to), ': ', HY.line(x.message.text || '')), null, { schedule: x.id, clock: !!clock });
    if (!r && last && !last.ok && STILL_GOES.includes(last.reason)) { stillGoes(row, last); return; }
    if (r) say(laterSaid(r));
    App.show(src, { ...route, keep: true });
  }
  // Send now: the whole message once more, then one press (the daemon makes it a draft again and presses Send on it).
  // One whose outcome is not known may have arrived: the warning of its reason stands under the message once more.
  async function laterNow(x, row) {
    const d = x.message;
    const box = h('span', { class: 's-msgbox' }, d.text ? withTags(d.text, d.mentions || []) : h('span', { class: 's-dim' }, t('ap.f.no_text')));
    const warn = x.state === 'unknown' ? h('span', { class: 's-now-warn s-hot', role: 'note' }, missedWhy(x)) : null;
    if (!await ask(HY.tn('sl.now.ask', { name: nameOf(d.to) }), [box, warn], t('act.send_now'))) return;
    const r = await src.scheduleSendNow(x.id, x.hash);
    if (r && !r.ok && STILL_GOES.includes(r.reason)) { stillGoes(row, r); return; }
    if (r && r.ok) say(t('sl.said.sent')); else toast(why(r));
    App.show(src, { ...route, keep: true });
  }

  // ---------------------------------------------------------------- chat list (Chats screen and the setup step)
  // Most recent first. The list is one stop for Tab: the arrow keys move inside it, Space switches. While the pointer
  // or the focus is in the list, chats that arrive go below and nothing moves; otherwise it sorts itself again.
  const recent = (list) => list.sort((a, b) => (b.last_at || 0) - (a.last_at || 0));
  // The first run shows one list with a filter (All, On, Off). The Chats screen shows two lists side by side (opts.two):
  // the chats the AI can read and the ones hidden from it; a chat stays in its list until the change is saved, so
  // nothing jumps away under the pointer. Each list is one Tab stop and scrolls in its own box.
  function chatPicker(list, opts) {
    const changes = new Map(), find = h('input', { type: 'search', 'aria-label': t('chats.search'), placeholder: t('chats.search'), autocomplete: 'off', spellcheck: 'false' });
    let filter = 'all', loading = false, pointer = false;
    const two = !!opts.two;
    recent(list);
    const keys = h('span', { class: 's-vh', id: 'chats-keys' }, t('chats.keys'));
    const mk = (label) => h('div', { class: 's-box s-list', role: 'group', 'aria-label': label, 'aria-describedby': 'chats-keys',
      onpointerenter: () => { pointer = true; }, onpointerleave: () => { pointer = false; } });
    const lists = two ? [mk(t('chats.can')), mk(t('chats.hidden'))] : [mk(t('chats.list'))];
    const current = lists.map(() => '');
    const counts = lists.map(() => h('span', { class: 'cnt' }));
    const more = h('span', { 'aria-live': 'polite' }), chosen = h('span');
    const on = (c) => changes.has(c.jid) ? changes.get(c.jid) : c.readable;
    const clear = h('button', { type: 'button', class: 's-link', onclick: () => {
      for (const c of list) if (on(c)) { if (c.readable) changes.set(c.jid, false); else changes.delete(c.jid); }
      draw(); opts.changed(changes); say(t('said.cleared'));
    } }, t('chats.clear'));
    const seg = h('div', { class: 's-seg', role: 'radiogroup', 'aria-label': t('chats.filter') });
    const fbtn = (id) => h('button', { type: 'button', role: 'radio', 'aria-checked': String(filter === id), onclick: () => { filter = id; for (const b of seg.children) b.setAttribute('aria-checked', String(b.dataset.id === filter)); draw(); }, 'data-id': id }, t('chats.f.' + id));
    seg.append(fbtn('all'), fbtn('on'), fbtn('off'));
    const norm = (s) => String(s || '').normalize('NFKC').toLocaleLowerCase(HY.lang).replace(/[\u200B-\u200F\u202A-\u202E\u2060-\u2069\uFEFF]/g, '');
    const rowsOf = (body) => [...body.children].filter((b) => b.getAttribute('role') === 'switch');
    const rows = () => lists.flatMap(rowsOf);
    const listOf = (el) => { for (let p = el; p; p = p.parentNode) if (lists.includes(p)) return p; return null; };
    const inList = (el) => !!listOf(el);
    // one row per list takes Tab; the arrow keys, Home, End and the page keys move the focus between its rows
    const moveTo = (b) => { const body = listOf(b), k = lists.indexOf(body); for (const r of rowsOf(body)) r.setAttribute('tabindex', r === b ? '0' : '-1'); current[k] = b.getAttribute('data-jid'); b.focus(); };
    const step = (e) => {
      const all = rowsOf(listOf(e.target)), i = all.indexOf(e.target), last = all.length - 1;
      const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: last, PageDown: i + 8, PageUp: i - 8 }[e.key];
      if (to === undefined || i < 0) return;
      e.preventDefault();
      moveTo(all[Math.max(0, Math.min(last, to))]);
    };
    function draw() {
      const q = norm(find.value.trim()), digits = q.replace(/\D/g, '');
      const shown = list.filter((c) => (two || filter === 'all' || (filter === 'on') === on(c)) &&
        (!q || norm(c.name).includes(q) || (digits.length >= 3 && String(c.number).replace(/\D/g, '').includes(digits))));
      // two lists: a chat sits in the list of what the AI can read now (saved), whatever its switch shows
      const parts = two ? [shown.filter((c) => c.readable), shown.filter((c) => !c.readable)] : [shown];
      parts.forEach((part, k) => {
        const body = lists[k], drawn = part.slice(0, LIST_CAP);
        if (!drawn.some((c) => c.jid === current[k])) current[k] = drawn.length ? drawn[0].jid : '';
        body.replaceChildren(...drawn.map((c) => {
          const btn = h('button', { type: 'button', class: 's-pick', role: 'switch', 'data-jid': c.jid, 'aria-checked': String(on(c)), tabindex: c.jid === current[k] ? '0' : '-1',
            onkeydown: step, onfocus: () => { if (current[k] !== c.jid) moveTo(btn); },
            onclick: () => { const v = !on(c); if (v === c.readable) changes.delete(c.jid); else changes.set(c.jid, v); btn.setAttribute('aria-checked', String(v)); count(); opts.changed(changes); } },
            avatar(c),
            h('span', { class: 'nm' }, h('b', null, nameOf(c)), h('small', null, c.kind === 'group' ? HY.plural('chats.members', c.members) : ltr(c.number), ' · ', t('chats.last', { ago: HY.ago(c.last_at) }))),
            h('span', { class: 's-switch', 'aria-hidden': 'true' }));
          return btn;
        }));
        if (!part.length && !(two && k && !list.length)) body.append(h('p', { class: 's-pad s-dim' }, t(!list.length ? (loading ? 'chats.loading' : 'chats.empty') : q || !two ? 'chats.no_match' : k ? 'chats.hidden_none' : 'chats.can_none')));
        if (two && part.length > LIST_CAP) body.append(h('p', { class: 's-pad s-dim' }, t('chats.capped', { n: HY.num(LIST_CAP), all: HY.num(part.length) })));
        counts[k].textContent = HY.num(part.length);
      });
      more.textContent = two ? '' : shown.length > LIST_CAP ? t('chats.capped', { n: HY.num(LIST_CAP), all: HY.num(shown.length) }) : list.length ? HY.plural('chats.count', shown.length) : '';
      count();
    }
    // how many are on now, and the one way to switch them all off (there is no "all on": each chat is a choice)
    function count() {
      const n = list.filter(on).length;
      chosen.textContent = n ? HY.plural('chats.chosen', n) : '';
      clear.hidden = !n;
    }
    find.addEventListener('input', draw);
    draw();
    const search = h('label', { class: 's-search' }, HY.ic('search'), find);
    const bucket = (k, icon, head) => h('section', { class: 's-bucket' + (k ? ' off' : ''), 'aria-labelledby': 'bucket-' + k },
      h('h2', { id: 'bucket-' + k }, HY.ic(icon), h('span', null, head), counts[k]), lists[k]);
    return { el: two ? h('div', { class: 's-picker two' }, keys, h('div', { class: 's-buckets' }, bucket(0, 'eye', t('chats.can')), bucket(1, 'hidden', t('chats.hidden'))),
      h('div', { class: 's-more' }, more, chosen, clear))
      : h('div', { class: 's-picker' }, h('div', { class: 's-find' }, search, seg), keys, lists[0], h('div', { class: 's-more' }, more, chosen, clear)),
      search, changes,
      reset: () => { changes.clear(); draw(); opts.changed(changes); },
      /** The list as it is now, while messages arrive: what is under the pointer or the focus keeps its place. */
      arrived(fresh, more) {
        const known = new Map(list.map((c) => [c.jid, c])), still = pointer || inList(document.activeElement);
        let changed = loading !== more && !list.length;
        loading = more;
        for (const c of fresh) {
          const old = known.get(c.jid);
          if (!old) { list.push(c); changed = true; continue; }
          if (old.name !== c.name || old.members !== c.members) { old.name = c.name; old.members = c.members; changed = true; }
          old.last_at = c.last_at;
        }
        if (!still) { const was = list.map((c) => c.jid).join(); recent(list); if (list.map((c) => c.jid).join() !== was) changed = true; }
        if (!changed) return;
        const act = document.activeElement, jid = act && act.getAttribute && act.getAttribute('data-jid');
        draw();
        const again = jid && rows().find((b) => b.getAttribute('data-jid') === jid);
        if (again) moveTo(again);
        opts.changed(changes);
      } };
  }
  async function applyChats(st, list, changes) {
    const add = [...changes].filter(([, v]) => v).map(([j]) => j), remove = [...changes].filter(([, v]) => !v).map(([j]) => j);
    if (remove.length) await src.narrow(remove);
    if (!add.length) return { ok: true };
    // names are untrusted: shown with HY.line, so a hidden character appears as a box instead of vanishing
    const names = HY.list(add.slice(0, 5).map((j) => nameOf(list.find((c) => c.jid === j) || { jid: j })), add.length > 5);
    if (!await ask(t('ask.widen'), h('span', null, HY.pluraln('confirm.widen', add.length, { names })), t('act.allow'))) return { ok: false, error: 'cancelled' };
    return src.confirm('policy.widen', { add });
  }
  async function chats(main, st, my) {
    const list = await src.chats();
    if (my !== renderId) return;
    const tray = h('div', { class: 's-tray', hidden: true, role: 'region', 'aria-label': t('chats.tray') }), trayText = h('p', { 'aria-live': 'polite' });
    const picker = chatPicker(list, { two: true, changed: (ch) => {
      const a = [...ch.values()].filter(Boolean).length, r = ch.size - a;
      tray.hidden = !ch.size;
      trayText.textContent = [a ? HY.plural('chats.add', a) : '', r ? HY.plural('chats.remove', r) : ''].filter(Boolean).join(' · ');
    } });
    tray.append(trayText, h('button', { type: 'button', class: 's-link', onclick: () => picker.reset() }, t('act.undo')),
      h('button', { type: 'button', class: 's-btn', onclick: async () => {
        const r = await applyChats(st, list, picker.changes);
        if (r.ok) { say(t('said.saved')); App.show(src, route); } else if (r.error !== 'cancelled') toast(why(r));
      } }, t('act.save')));
    const strip = syncStrip();
    // the page is the window's height: the title and the search stay, each list scrolls in its own box
    main.setAttribute('class', 's-sheet fill');
    main.append(strip.el, h('div', { class: 's-top s-head' }, h('div', null, title(t('chats.title')), h('p', null, t('chats.lead')), h('p', null, t('ai.provider'))), picker.search));
    main.append(picker.el, tray);
    fillChats(picker, strip);
  }

  // ---------------------------------------------------------------- what your AI read
  // The daemon's read log (app.ai_reads): names and counts only. Client names are what the AI client called itself,
  // so they are untrusted text (HY.line). The view (newest first, by chat, by client) is in the URL; narrowing to one
  // chat or one client stays on this screen.
  const READ_TOOLS = ['wa_read', 'wa_search', 'wa_get_message', 'wa_overview', 'wa_chat_context', 'wa_open_media'];
  async function reads(main, st, my) {
    const view = ['chat', 'client'].includes(route.view) ? route.view : '';
    const top = h('div', { class: 's-top' }, title(t('reads.title')), h('p', null, t('reads.lead')));
    const seg = h('div', { class: 's-seg', role: 'radiogroup', 'aria-label': t('reads.view') },
      [['', t('reads.v.all')], ['chat', t('reads.v.chat')], ['client', t('reads.v.client')]].map(([id, text]) =>
        h('button', { type: 'button', role: 'radio', 'aria-checked': String(view === id), onclick: () => go({ screen: 'reads', view: id }) }, text)));
    const body = h('div', { 'aria-live': 'polite' });
    main.append(top, h('div', { class: 's-find' }, seg), body);
    const who = (c) => c ? HY.line(c) : h('span', { class: 's-dim' }, t('reads.client_unknown'));
    const toolName = (x) => READ_TOOLS.includes(x) ? t('reads.tool.' + x) : ltr(x);
    const chatName = (x) => x.name ? HY.line(x.name) : ltr(x.jid);
    const when = (ms) => HY.day(ms) === HY.day(HY.now()) ? HY.clock(ms) : HY.day(ms) + ' ' + HY.clock(ms);   // today: the time alone
    async function draw(only) {
      const q = { group: only ? '' : view };
      if (only && only.jid) q.jid = only.jid;
      if (only && 'client' in only) q.client = only.client;
      const r = await src.aiReads(q);
      if (my !== renderId) return;
      const kids = [];
      if (only) kids.push(h('p', { class: 's-acts' }, h('b', null, HY.tn('reads.only', { name: only.jid ? chatName(only) : who(only.client) })),
        h('button', { type: 'button', class: 's-link', onclick: () => draw(null) }, t('reads.show_all'))));
      if (!r.total) {
        kids.push(h('div', { class: 's-say' }, h('p', null, t('reads.none'))));
        body.replaceChildren(...kids);
        return;
      }
      if (r.since) kids.push(h('p', { class: 's-dim' }, t('reads.since', { day: HY.day(r.since) })));
      const open = (label, f) => h('button', { type: 'button', class: 's-open', onclick: f }, label);
      let rows = [];
      if (q.group === '') rows = r.entries.map((e) => h('div', { class: 's-row' },
        avatar(e),
        h('div', null, h('h3', null, open(chatName(e), () => draw({ jid: e.jid, name: e.name }))),
          h('p', null, toolName(e.tool), ' · ', HY.plural('reads.msgs', e.messages), ' · ', HY.tn('reads.by', { client: who(e.client) }))),
        h('div', { class: 'side' }, when(e.at))));
      if (q.group === 'chat') rows = r.chats.map((c) => h('div', { class: 's-row' },
        avatar(c),
        h('div', null, h('h3', null, open(chatName(c), () => draw({ jid: c.jid, name: c.name }))),
          h('p', null, HY.plural('reads.times', c.reads), ' · ', HY.plural('reads.msgs', c.messages)),
          c.clients.length ? h('p', { class: 's-dim' }, HY.tn('reads.clients', { list: HY.list(c.clients.slice(0, 5).map(who), c.clients.length > 5) })) : null),
        h('div', { class: 'side' }, t('reads.last', { ago: HY.ago(c.last_at) }))));
      if (q.group === 'client') rows = r.clients.map((c) => h('div', { class: 's-row' },
        h('span', { class: 'av' }, HY.ic('plug')),
        h('div', null, h('h3', null, open(who(c.client), () => draw({ client: c.client }))),
          h('p', null, HY.plural('reads.times', c.reads), ' · ', HY.plural('reads.msgs', c.messages), ' · ', HY.plural('reads.chats', c.chats))),
        h('div', { class: 'side' }, t('reads.last', { ago: HY.ago(c.last_at) }))));
      kids.push(h('div', { class: 's-box' }, rows));
      if (r.more) kids.push(h('p', { class: 's-more' }, t('reads.more', { n: HY.num(rows.length) })));
      body.replaceChildren(...kids);
    }
    await draw(null);
  }

  // ---------------------------------------------------------------- a new version
  // The background program asks GitHub at most once a day whether a new Halyard is out (Settings switches that off) and
  // the window shows what it found: a calm line on Home, the same in Settings. The release's first lines are plain text.
  // On Windows one press downloads, checks and starts the setup, which closes Halyard for a moment and starts it again;
  // without a signed setup the release page opens in the browser, and on macOS and Linux the page says how to update.
  const UP_FAIL = { network: 'up.fail.network', signature: 'up.fail.signature', changed: 'up.fail.changed', too_large: 'up.fail.too_large',
    disk: 'up.fail.disk', start: 'up.fail.start', unfinished: 'up.fail.unfinished' };
  const UP_BUSY = ['downloading', 'checking', 'starting', 'started'];
  /** The update side's view, or null when the daemon has none (an older one) or does not answer. */
  const upOf = () => (typeof src.update === 'function' ? src.update().catch(() => null) : Promise.resolve(null));
  /** Whether Home shows the line: a version not put off, an update under way, or what came of it. */
  const upHome = (v) => !!v && (UP_BUSY.includes(v.phase) || v.phase === 'failed' || !!v.updated || (!!v.version && !v.later));
  /** The update's line: on Home a row of the "now" box, in Settings a setting's row. It draws itself again while an
   * update runs. */
  function updatePart(v, home) {
    const el = h('div', { class: home ? 's-row wrap' : 's-set', id: home ? 'upd-home' : 'set-update-now' });
    // each button has an id that stays the same, so focus comes back to it when Home is drawn again
    const btn = (cls, text, f, key) => h('button', { type: 'button', id: (home ? 'upd-h-' : 'upd-s-') + key, class: cls, onclick: f }, text);
    // when Update itself is not possible: on Windows the browser downloads the newest Halyard-Setup.exe from its fixed
    // address; on macOS and Linux the release page opens (they update from source)
    const page = (cls, way) => way === 'source' ? btn(cls, [HY.ic('out'), t('up.page')], () => src.openPage('release'), 'page')
      : btn(cls, [HY.ic('get'), t('up.download')], () => src.openPage('setup'), 'download');
    // each phase is said once; the progress itself is not read out every second
    let saidPhase = v.phase;
    const draw = (x) => {
      if (!x) return;
      const cur = x.current || '';
      if (x.phase !== saidPhase) {
        saidPhase = x.phase;
        if (x.phase === 'checking' || x.phase === 'starting') say(t(x.phase === 'checking' ? 'up.checking' : 'up.closing'));
        if (x.phase === 'failed') say(t(UP_FAIL[x.fail] || 'up.fail.start', { current: cur }));
      }
      let head = '', lines = [], acts = [];
      if (x.updated) {
        head = t('up.done', { version: x.updated });
        if (x.old_apps) lines.push(h('p', { class: 's-hot' }, t('up.old_apps')));
        acts = [btn('s-btn2', t('up.ok'), async () => { draw(await src.updateSeen()); App.show(src, { ...route, keep: true }); }, 'ok')];
      } else if (UP_BUSY.includes(x.phase)) {
        head = t('up.title', { version: x.version || '' });
        if (x.phase === 'downloading') {
          lines.push(h('div', { class: 's-load', role: 'progressbar', 'aria-label': t('up.update'), 'aria-valuemin': '0', 'aria-valuemax': String(x.total || 0), 'aria-valuenow': String(x.got || 0) }, h('i')),
            h('p', null, t('up.downloading', { got: HY.bytes(x.got || 0), total: HY.bytes(x.total || 0) })));
        } else lines.push(h('p', null, t(x.phase === 'checking' ? 'up.checking' : 'up.closing')));
      } else if (x.phase === 'failed') {
        head = x.version ? t('up.title', { version: x.version }) : t('set.update');
        lines.push(h('p', { class: 's-hot' }, t(UP_FAIL[x.fail] || 'up.fail.start', { current: cur })));
        acts = x.fail !== 'signature' && x.way === 'install' ? [btn('s-btn', t('up.update'), () => upInstall(draw), 'update'), page('s-btn2', x.way)] : [page('s-btn', x.way)];
        // the notice can be closed: the old version keeps working, and a version still out shows again as new
        acts.push(btn('s-btn2', t('up.close'), async () => { await src.updateSeen(); App.show(src, { ...route, keep: true }); }, 'close'));
      } else if (x.version) {
        head = t('up.title', { version: x.version });
        lines = String(x.notes || '').split('\n').filter((l) => l.trim()).map((l) => h('p', { class: 's-dim' }, HY.line(l)));
        if (x.way === 'install') {
          if (x.size) lines.push(h('p', null, t('up.size', { size: HY.bytes(x.size) })));
          acts = [btn('s-btn', t('up.update'), () => upInstall(draw), 'update')];
        } else {
          lines.push(h('p', null, t(x.way === 'source' ? 'up.source' : 'up.download_why')));
          acts = [page(x.way === 'source' ? 's-btn2' : 's-btn', x.way)];
        }
        if (home) acts.push(btn('s-btn2', t('up.later'), async () => { await src.updateLater(); App.show(src, { ...route, keep: true }); }, 'later'));
      } else return;
      const side = h('div', { class: 's-acts' }, ...acts);
      // on Home the buttons go under the text: beside it, two or three buttons would leave the text no room
      el.replaceChildren(...(home ? [h('span', { class: 'av' }, HY.ic('get')), h('div', null, h('h3', null, head), ...lines, h('div', { class: 's-say' }, side))]
        : [h('div', { class: 't' }, h('h3', null, head), ...lines), side]));
    };
    draw(v);
    if (UP_BUSY.includes(v.phase)) upFollow(draw);
    return el;
  }
  /** Follows an update under way, once a second, until it ended or the screen changed. */
  const upFollow = (draw) => later(() => poll(async () => { const x = await upOf(); draw(x); return !!x && UP_BUSY.includes(x.phase); }, 1000), 1000);
  async function upInstall(draw) {
    const r = await src.updateInstall();
    if (!r || r.ok === false) { toast(t('up.not_started')); return; }
    draw(r); say(t('up.downloading', { got: HY.bytes(0), total: HY.bytes(r.total || 0) }));
    upFollow(draw);
  }
  async function upCheck() {
    const r = await src.updateCheck();
    if (!r || r.ok === false) { toast(t('up.check_failed')); return; }
    say(r.version ? t('up.title', { version: r.version }) : r.last_ok && HY.now() - r.last_ok < 60000 ? t('set.update.none', { version: r.current }) : t('up.check_failed'));
    App.show(src, { ...route, keep: true, focus: 'upd-check' });
  }
  async function upSet(on) {
    const r = await src.updateSet(on);
    if (!r || r.ok === false) toast(t('up.check_failed')); else say(t(on ? 'said.update_on' : 'said.update_off'));
    App.show(src, { ...route, keep: true, focus: 'sw-update' });
  }

  // ---------------------------------------------------------------- settings
  async function settings(main, st, my) {
    const [clients, snip, card, up] = await Promise.all([src.clients(), src.snippet(), src.card(), upOf()]);
    if (my !== renderId) return;
    const seg = (label, cur, items, pick) => h('div', { class: 's-seg', role: 'radiogroup', 'aria-label': label },
      items.map(([id, text, lang]) => h('button', { type: 'button', role: 'radio', 'aria-checked': String(cur === id), lang, onclick: () => pick(id) }, text)));
    const fact = (k, ...v) => h('div', { class: 's-fact' }, h('dt', null, k), h('dd', null, ...v));
    // one setting: its name and what is true now on the start side, its control on the end side
    const set = (id, head, body, ctl) => h('div', { class: 's-set', id: 'set-' + id }, h('div', { class: 't' }, h('h3', null, head), ...body), ctl);
    const group = (id, icon, head, ...rows) => h('section', { class: 's-group g-' + id, 'aria-labelledby': 'grp-' + id },
      h('h2', { id: 'grp-' + id }, h('span', { class: 'gi' }, HY.ic(icon)), head), h('div', { class: 's-box' }, ...rows));
    const paused = st.reading.paused, priv = !!st.reading.private, hidden = st.reading.hide_codes !== false;
    const apps = clientPart(clients, snip.text, my);
    main.append(h('div', { class: 's-top' }, title(t('set.title'))));
    main.append(h('div', { class: 's-groups' },
      group('day', 'sliders', t('set.g.day'),
        set('lang', t('set.lang'), [HY.info(HY.lang).status === 'machine' ? h('p', { lang: HY.lang }, t('set.lang.machine')) : null], langPick()),
        set('look', t('set.look'), [], seg(t('set.look'), route.theme || 'system', [['system', t('set.look.system')], ['light', t('set.look.light')], ['dark', t('set.look.dark')]], (id) => go({ theme: id === 'system' ? '' : id }))),
        auto(st) !== undefined ? set('start', t('set.start'), [h('p', { class: auto(st) === true ? null : 's-hot' }, autoText(auto(st)))],
          toggle('sw-start', t('set.start'), auto(st) === true, () => setAuto(auto(st) !== true, 'sw-start'))) : null,
        // new versions: the daily check's switch and when it last worked, then what it found (a daemon without it: none)
        up ? set('update', t('set.update'), [h('p', null, t(up.on ? 'set.update.on' : 'set.update.off')),
          up.on ? h('p', { class: 's-dim' }, up.last_ok ? t('set.update.last', { ago: HY.ago(up.last_ok) }) : t('set.update.never')) : null,
          up.on ? h('button', { type: 'button', id: 'upd-check', class: 's-btn2', onclick: () => upCheck() }, t('set.update.check')) : null],
        toggle('sw-update', t('set.update'), up.on, () => upSet(!up.on))) : null,
        up && (up.version || upHome(up)) ? updatePart(up, false) : null),
      group('ai', 'shield', t('set.g.ai'),
        set('read', t('set.read'), [h('p', { class: paused ? 's-hot' : null }, paused ? t('home.reading_paused', { ago: HY.ago(st.reading.since) }) : t('set.read.on'))],
          paused ? h('button', { type: 'button', class: 's-btn', onclick: () => resume() }, HY.ic('play'), t('act.resume')) : h('button', { type: 'button', class: 's-btn2', onclick: () => pause() }, HY.ic('pause'), t('act.pause'))),
        // private reading: switching it off is confirmed (others then see what the AI read); switching it on is not
        set('private', t('set.private'), [h('p', { class: priv ? null : 's-hot' }, t(priv ? 'set.private.on' : 'set.private.off'))],
          toggle('sw-private', t('set.private'), priv, () => (priv ? privateOff() : privateOn()))),
        // codes and card numbers: showing them to the AI is confirmed; hiding them again is not
        set('codes', t('set.codes.hide'), [h('p', { class: hidden ? null : 's-hot' }, t(hidden ? 'set.codes.on' : 'set.codes.off'))],
          toggle('sw-codes', t('set.codes.hide'), hidden, () => (hidden ? codesOff() : codesOn()))),
        inChatPart(st.inchat, except(st)),
        noAskPart(st.noask)),
      group('links', 'link', t('set.g.links'),
        set('phone', t('set.phone'), [h('p', null, known(st.account.number, ltr), st.link.since ? [' · ', t('set.phone.since'), ' ', HY.day(st.link.since)] : null)],
          h('button', { type: 'button', class: 's-btn2 s-danger', onclick: disconnect }, t('set.disc.button'))),
        apps.found,
        cardPart(card, chatOn(st), except(st)),
        frontPart(my))));
    // what most people never need: the data folder, the version, what stays here, other AI apps, disconnecting
    main.append(h('details', { class: 's-adv' },
      h('summary', null, HY.ic('wrench'), h('span', null, h('b', null, t('set.adv')), ' · ', t('set.adv.what')), HY.ic('chev', 'tail')),
      h('div', { class: 's-advbody' },
        h('section', { 'aria-labelledby': 'adv-about' }, h('h3', { id: 'adv-about' }, t('set.about')),
          h('dl', { class: 's-facts' }, fact(t('set.about.version'), ltr(st.daemon.version)), fact(t('set.about.folder'), h('span', { class: 's-mono' }, ltr(st.data_folder || DATA_FOLDER)))),
          h('p', null, t('set.about.move')), h('p', null, t('set.about.privacy')), h('p', null, t('ai.provider'))),
        h('section', { 'aria-labelledby': 'adv-phone' }, h('h3', { id: 'adv-phone' }, t('set.phone')),
          h('dl', { class: 's-facts' }, fact(t('set.phone.account'), known(st.account.number, ltr)), fact(t('set.phone.device'), known(st.link.device_name, HY.shown)), fact(t('set.phone.since'), known(st.link.since, HY.day))),
          h('h3', null, t('set.disc')), h('p', null, t('set.disc.body'))),
        h('section', { 'aria-labelledby': 'adv-clients' }, h('h3', { id: 'adv-clients' }, t('set.clients')), h('p', null, t('set.clients.lead')), apps.more))));
  }
  async function disconnect() {
    if (!await ask(t('set.disc.ask'), t('set.disc.body'), t('set.disc.yes'))) return;
    const r = await src.confirm('device.disconnect', {});
    if (!r.ok) { toast(why(r)); return; }
    say(t('said.disconnected')); App.show(src, { screen: 'setup', step: 'link' });
  }
  // approval in the chat (Claude Code and Claude projects): Claude asks the person before each message it sends and each
  // chat it may read. Switching it on is confirmed once (it lowers protection), switching it off is not. Below the switch:
  // what was sent and allowed that way. A daemon without it shows nothing; one whose state could not be read claims
  // neither on nor off.
  function inChatPart(ic, exc) {
    if (!ic || !ic.available) return null;
    const row = (body, ctl) => h('div', { class: 's-set', id: 'set-inchat' }, h('div', { class: 't' }, h('h3', null, t('inchat.set')), ...body), ctl);
    if (ic.unreadable) return row([h('p', { class: 's-hot' }, t('inchat.unreadable'))]);
    const on = !!ic.on;
    const flip = async () => {
      if (!on && !await ask(t('inchat.ask'), t('inchat.confirm'), t('inchat.yes'))) return;
      const r = await src.confirm(on ? 'inchat.off' : 'inchat.on', {});
      if (r && r.ok === false) toast(why(r)); else say(t(on ? 'inchat.said_off' : 'inchat.said_on'));
      App.show(src, { ...route, keep: true, focus: 'sw-inchat' });
    };
    const list = Array.isArray(ic.list) ? ic.list : [];
    // a message scheduled after Claude's question: when it goes out and what became of it (never "you allowed it")
    const LATER_ST = ['scheduling', 'scheduled', 'failed', 'cancelled', 'changed', 'missed', 'stopped', 'restored', 'sent', 'not_sent', 'unknown', 'handing', 'with_whatsapp'];
    const laterSt = (s) => t('inchat.st.' + (LATER_ST.includes(s) ? s : 'scheduling'));
    const item = (e) => h('li', null, h('span', { class: 's-dim' }, HY.ago(e.at), ' · '),
      e.kind === 'sent' ? HY.tn('inchat.l.sent', { to: HY.shown(e.to || ''), state: e.state === 'sent' ? t('inchat.st.sent') : e.state === 'not_sent' ? t('inchat.st.not_sent') : e.state === 'unknown' ? t('inchat.st.unknown') : t('inchat.st.sending') })
        : e.kind === 'scheduled' ? HY.tn('inchat.l.scheduled', { to: HY.shown(e.to || ''), when: whenOf(e.local), state: laterSt(e.state) })
        : e.kind === 'allowed' ? HY.tn('inchat.l.allowed', { chats: HY.shown((e.chats || []).join('; ')) })
          : t(e.kind === 'on' ? 'inchat.l.on' : 'inchat.l.off'));
    // rows of the group itself, not wrapped: each gets the dividing line above it like every other row
    return [
      row([h('p', { class: on ? 's-hot' : null }, on ? t('inchat.on') + exc : t('inchat.off')), h('p', { class: 's-dim' }, t('inchat.rule')), h('p', { class: 's-dim' }, t('inchat.trust'))],
        toggle('sw-inchat', t('inchat.set'), on, flip)),
      list.length ? h('div', { class: 's-set', id: 'set-inchat-list' }, h('div', { class: 't' }, h('h3', null, t('inchat.list')), h('ul', { class: 's-inchat' }, list.map(item)))) : null];
  }
  // sending without asking (Claude Code and Claude projects): Claude sends text messages to the chats it may read with no
  // question. Off by default. Switching it on shows the risk once, in plain words, and is confirmed with a button that
  // names the act while Cancel has the focus; the daemon then makes the action this window presses (its hash and one-time
  // value). Off is one press. It cannot be switched on while approval in the chat is off, no account is linked or Claude
  // may read every chat: the row says why and has no switch. Below it: what was sent that way.
  const NOASK_BLOCKED = ['not_paired', 'inchat_off', 'all_chats', 'list'];
  // why Halyard switched it off by itself (the newest switch record, the daemon's reasons; "window" is the person's own)
  const NOASK_SELF_OFF = ['not_paired', 'account', 'inchat_off', 'all_chats', 'list'];
  function noAskPart(na) {
    if (!na || !na.available) return null;
    const row = (body, ctl) => h('div', { class: 's-set', id: 'set-noask' }, h('div', { class: 't' }, h('h3', null, t('noask.set')), ...body), ctl);
    if (na.unreadable) return row([h('p', { class: 's-hot' }, t('noask.unreadable'))]);
    const on = !!na.on, blocked = on || !na.blocked ? '' : NOASK_BLOCKED.includes(na.blocked) ? na.blocked : 'list';
    const last = !on && Array.isArray(na.list) ? na.list.find((e) => e.kind === 'on' || e.kind === 'off') : null;
    const selfOff = last && last.kind === 'off' && NOASK_SELF_OFF.includes(last.reason) ? last.reason : '';
    const flip = async () => {
      if (on) { await noAskOff('sw-noask'); return; }
      if (!await ask(t('noask.ask'), t('noask.confirm'), t('noask.yes'))) return;
      const r = await src.confirm('noask.on', {});
      if (r && r.ok === false) toast(why(r)); else say(t('noask.said_on'));
      App.show(src, { ...route, keep: true, focus: 'sw-noask' });
    };
    return [
      row([h('p', { class: on ? 's-hot' : null }, t(on ? 'noask.on' : 'noask.off')),
        selfOff ? h('p', null, t('noask.self_off.' + selfOff)) : null,
        blocked ? h('p', { class: 's-hot' }, t('noask.blocked.' + blocked)) : null,
        h('p', { class: 's-dim' }, t('noask.rule'))],
      blocked ? null : toggle('sw-noask', t('noask.set'), on, flip)),
      noAskList(na, '')];
  }
  // what was sent without asking, newest first: "Sent without asking", the chat, the time (and the outcome when it was
  // not sent). On Home and Approvals a section with the switch-off button next to it while the setting is on; in Settings
  // a row under the switch.
  function noAskList(na, page) {
    const sent = (na && na.available && !na.unreadable && Array.isArray(na.list) ? na.list : []).filter((e) => e.kind === 'sent');
    if (!sent.length) return null;
    const state = (e) => e.state === 'sent' ? null : [' · ', t(e.state === 'not_sent' ? 'inchat.st.not_sent' : e.state === 'unknown' ? 'inchat.st.unknown' : 'inchat.st.sending')];
    const item = (e) => h('li', null, h('b', null, t('noask.l.sent')), ' · ', HY.shown(e.to || ''), ' · ', h('span', { class: 's-dim' }, HY.ago(e.at)), state(e));
    const items = h('ul', { class: 's-inchat' }, sent.map(item));
    if (!page) return h('div', { class: 's-set', id: 'set-noask-list' }, h('div', { class: 't' }, h('h3', null, t('noask.list')), items));
    const id = 'noask-off-' + page;
    return h('section', { class: 's-sec', 'aria-labelledby': 'h-noask-' + page }, h('h2', { id: 'h-noask-' + page }, t('noask.list')),
      na.on ? h('button', { type: 'button', id, class: 's-btn2', onclick: () => noAskOff(id) }, t('act.switch_off')) : null, items);
  }
  // switching sending without asking off: one press, no question
  async function noAskOff(focus) {
    const r = await src.confirm('noask.off', {});
    if (r && r.ok === false) toast(why(r)); else say(t('noask.said_off'));
    App.show(src, { ...route, keep: true, focus });
  }
  /** A plain switch (a button with role switch): its name, on or off, and what a press does. */
  const toggle = (id, label, on, flip) => h('button', { type: 'button', id, class: 's-toggle', role: 'switch', 'aria-checked': String(!!on), 'aria-label': label, onclick: flip },
    h('span', { class: 's-switch', 'aria-hidden': 'true' }));
  // the Send card in the chat: switching it on is confirmed once, switching it off is not. Only a daemon without the
  // card says "not in this version"; when its state could not be read, neither on nor off is claimed. Until the person
  // chooses, the card is on only in the AI apps Halyard checked: the switch shows on when there is one, and says where.
  function cardPart(card, chat, exc) {
    const row = (body, ctl) => h('div', { class: 's-set', id: 'set-card' }, h('div', { class: 't' }, h('h3', null, t('set.card')), ...body), ctl);
    if (!card || !card.available) return row([h('p', { class: 's-dim' }, chat ? t('set.card.na_chat') + exc : t('set.card.na'))]);
    if (card.unreadable) return row([h('p', { class: 's-hot' }, t('set.card.unreadable'))]);
    const checked = Array.isArray(card.checked) ? card.checked : [];
    // the app names, made afresh for each sentence (a node can stand in one place only)
    const names = () => HY.list(checked.map((n) => HY.shown(n)));
    const on = card.on || (!card.chosen && checked.length > 0);
    const flip = async () => {
      if (!on && !await ask(t('ask.card_on'), t('confirm.card_on'), t('act.show_card'))) return;
      const r = await src.setCard(!on);
      if (r.ok) say(t(!on ? 'said.card_on' : 'said.card_off')); else toast(why(r));
      App.show(src, { ...route, keep: true, focus: 'sw-card' });
    };
    return row([h('p', null, !card.chosen && checked.length ? HY.tn('set.card.on_in', { apps: h('span', null, names()) }) : !card.chosen ? t('set.card.unchosen') : card.on ? t('set.card.on') : chat ? t('set.card.off_chat') + exc : t('set.card.off')),
      h('p', { class: 's-dim' }, t('set.card.rule')),
      h('p', { class: 's-dim' }, t('set.card.restart'))],
    toggle('sw-card', t('set.card'), on, flip));
  }
  // "Open Halyard's window when my AI app cannot show the card" (front.*, the window's own setting: front, setFront).
  // On by default; no confirmation either way, because it only decides whether the window comes up at such a draft
  // and allows nothing. The row fills in once read, and stays away when this window has no such setting.
  function frontPart(my) {
    const row = h('div', { class: 's-set', id: 'set-front' });
    row.hidden = true;
    const fill = async (focus) => {
      let f = null;
      try { f = typeof src.front === 'function' ? await src.front() : null; } catch (_) { f = null; }
      if (my !== renderId) return;
      if (!f || !f.available) { row.replaceChildren(); row.hidden = true; return; }
      const on = f.on !== false;
      row.hidden = false;
      row.replaceChildren(h('div', { class: 't' }, h('h3', null, t('front.set')), h('p', null, t(on ? 'front.set.on' : 'front.set.off'))),
        toggle('sw-front', t('front.set'), on, async () => {
          let r = null;
          try { r = await src.setFront(!on); } catch (_) { r = null; }
          if (r && r.ok) say(t(!on ? 'front.said.on' : 'front.said.off')); else toast(t('front.failed'));
          await fill(true);
        }));
      const sw = focus && document.getElementById('sw-front');
      if (sw) sw.focus();
    };
    fill(false);
    return row;
  }
  // what two Google clients are for (product change, point 8): free and Google AI plans moved to Antigravity
  const CLIENT_NOTE = { antigravity: 'cl.note.antigravity', 'gemini-cli': 'cl.note.gemini_cli' };
  const baseName = (p) => String(p || '').split(/[\\/]/).pop();
  // Someone who uses Claude, ChatGPT or Gemini only on the website: a website cannot reach a program on the computer, so
  // they chat in the maker's desktop app, with the same account. "Get it" names one of these ids; the native side opens
  // the maker's download page in the person's browser (the page holds no address, nothing loads in the window).
  const GET = [['claude-desktop', 'Claude Desktop', 'get.claude'], ['chatgpt', 'ChatGPT', 'get.chatgpt'], ['antigravity', 'Antigravity', 'get.antigravity']];
  const getMem = { said: '' };                 // what the last "Get it" did, kept while the list redraws itself
  const CLIENT_POLL = 3000;                    // the list looks again this often, so a freshly installed app appears
  const within = (n, box) => { for (let p = n; p; p = p.parentNode) if (p === box) return true; return false; };
  function getPart(lead) {
    const note = h('p', { class: 's-dim', 'aria-live': 'polite' }, getMem.said);
    const open = async (id, name) => {
      const r = await src.openPage(id);
      getMem.said = r && r.ok === false ? t('get.failed', { app: name }) : t('get.opened', { app: name });
      note.textContent = getMem.said;
    };
    return h('div', { class: 's-get' }, ...lead, h('p', null, t('get.why')),
      h('ul', { class: 's-apps' }, GET.map(([id, name, line]) => h('li', null,
        h('span', { class: 'av' }, HY.ic('get')),
        h('div', null, h('b', null, name), h('small', null, t(line))),
        h('button', { type: 'button', id: 'get-' + id, class: 's-btn2', 'aria-label': t('get.label', { app: name }), onclick: () => open(id, name) }, HY.ic('out'), t('get.button'))))),
      h('p', null, t('get.after')), note);
  }
  /** The AI apps (setup and Settings): the ones found first, each with one button and its state; after Add, what to do
   * now (the app reads its settings only when it starts). With none found, the main content is where to get a desktop
   * app (getPart); with one found, that sits folded under one line. The ones not found are folded under one line;
   * settings file paths only inside the fold. The settings to paste into any other app are folded too.
   * Returns {found, more}: Settings puts `more` under Advanced, the setup step shows both. The list looks again every
   * few seconds and redraws itself in place when an app was installed or removed: open folds stay open, the focus stays
   * on the same control, and an app that appeared is announced (its Add Halyard gets the focus if the control that had
   * it is gone). */
  function clientPart(clients, snip, my) {
    const found = h('div', { class: 's-clients' }), more = h('div', { class: 's-clients' });
    const sig = (list) => list.map((c) => [c.id, c.detected, c.registered, c.state, c.config].join(':')).join('|');
    let drawn = '', had = new Set();
    const draw = (list) => {
      const act = document.activeElement, wasIn = !!act && (within(act, found) || within(act, more)), focusId = wasIn ? act.getAttribute('id') : null;
      const now = list.filter((c) => c.detected), fresh = drawn ? now.filter((c) => !had.has(c.id)) : [];
      if (fresh.length) getMem.said = '';      // "the page opened in your browser" is done with once the app is here
      const opened = new Map();
      for (const box of [found, more]) for (const d of box.children) for (const f of [d, ...d.children]) if (f.tagName === 'DETAILS') opened.set(f.getAttribute('data-fold'), !!(f.open || f.hasAttribute('open')));
      const fold = (key, deflt, head, ...body) => h('details', { class: 's-fold', 'data-fold': key, open: (opened.has(key) ? opened.get(key) : deflt) || null },
        h('summary', { id: 'fold-' + key }, h('span', null, head)), ...body);
      const parts = clientParts(list, snip, fold);
      found.replaceChildren(...parts.found);
      more.replaceChildren(...parts.more);
      drawn = sig(list); had = new Set(now.map((c) => c.id));
      if (fresh.length) say(t('cl.appeared', { app: fresh[0].name }));
      if (!wasIn) return;
      const back = focusId && (findEl(found, (e) => e.getAttribute && e.getAttribute('id') === focusId) || findEl(more, (e) => e.getAttribute && e.getAttribute('id') === focusId));
      const shut = back && (() => { for (let p = back.parentNode; p && p !== found && p !== more; p = p.parentNode) if (p.tagName === 'DETAILS' && !(p.open || p.hasAttribute('open'))) return true; return false; })();
      const add = fresh.length && findEl(found, (e) => e.getAttribute && e.getAttribute('id') === 'cl-' + fresh[0].id);
      if (back && !shut) back.focus(); else if (add) add.focus(); else if (back) back.focus();
    };
    draw(clients);
    later(() => poll(async () => {
      const list = await src.clients();
      if (my !== renderId) return false;
      if (sig(list) !== drawn) draw(list);
      return true;
    }, CLIENT_POLL), CLIENT_POLL);
    return { found, more };
  }
  function clientParts(clients, snip, fold) {
    const found = clients.filter((c) => c.detected), missing = clients.filter((c) => !c.detected);
    const note = (c) => CLIENT_NOTE[c.id] ? [' · ', t(CLIENT_NOTE[c.id])] : null;
    const press = async (c) => {
      const r = c.registered ? await src.unregister(c.id) : await src.register(c.id);
      if (r && r.ok === false) { toast(why(r)); return; }
      if (c.registered) { added.delete(c.id); toast(t('cl.removed')); App.show(src, { ...route, keep: true, focus: 'cl-' + c.id }); return; }
      added.set(c.id, (r && r.backup) || '');
      say(c.id === 'claude-code' ? t('cl.reopen_code') : t('cl.reopen', { app: c.name }));
      App.show(src, { ...route, keep: true, focus: 'cl-' + c.id + '-now' });
    };
    const row = (c) => {
      const now = c.registered && added.has(c.id);
      return h('li', { class: now ? 'now' : null },
        h('span', { class: 'av' + (c.registered ? ' on' : '') }, HY.ic(c.registered ? 'done' : 'plug')),
        h('div', null, h('b', null, HY.shown(c.name)), h('small', null, t(c.registered ? 'cl.registered' : 'cl.detected'), note(c))),
        h('button', { type: 'button', id: 'cl-' + c.id, class: c.registered ? 's-link' : 's-btn', onclick: () => press(c) }, t(c.registered ? 'cl.remove' : 'cl.add')),
        // Claude Code (also a Claude project's threads) loads Halyard in a new session or thread; Claude Desktop's normal
        // chats need the app quit and opened again, its projects and Claude Code only a new chat or thread
        now ? h('p', { class: 's-reopen', id: 'cl-' + c.id + '-now', tabindex: '-1' }, c.id === 'claude-code' ? h('b', null, t('cl.reopen_code'))
          : [h('b', null, HY.tn('cl.reopen', { app: HY.line(c.name) })), ' ', HY.tn('cl.reopen_why', { app: HY.line(c.name) }),
            c.id === 'claude-desktop' ? [' ', t('cl.reopen_projects')] : null], added.get(c.id) ? [' ', HY.tn('cl.backup', { backup: h('span', { class: 's-mono' }, ltr(baseName(added.get(c.id)))) })] : null) : null);
    };
    const where = (c) => h('li', null, h('b', null, HY.shown(c.name)), note(c),
      h('small', null, HY.tn(c.detected ? 'cl.file' : 'cl.looked', { path: h('span', { class: 's-mono' }, ltr(c.config)) })));
    return {
      found: found.length ? [h('ul', { class: 's-apps' }, found.map(row)), fold('get', false, t('get.ask'), getPart([]))]
        : [getPart([h('p', null, h('b', null, t('get.none')), ' ', t('get.ask'))])],
      more: [fold('where', false, missing.length && found.length ? HY.tn('cl.not_found', { list: h('span', null, HY.list(missing.map((c) => HY.shown(c.name)))) }) : t('cl.files'),
        h('ul', { class: 's-where' }, missing.concat(found).map(where))),
      fold('other', false, t('set.clients.other'), h('div', { class: 's-stack' }, snippet(snip)))],
    };
  }
  function snippet(text) {
    const pre = h('pre', { class: 's-snippet', dir: 'ltr', tabindex: '0', 'aria-label': t('cl.snippet') }, text);
    return [pre, copyButton(text)];
  }
  function copyButton(text, id) {
    return h('button', { type: 'button', id: id || null, class: 's-btn2', onclick: async () => {
      try { await navigator.clipboard.writeText(text); toast(t('cl.copied')); } catch (_) { toast(t('cl.copy_failed')); }
    } }, HY.ic('copy'), t('act.copy'));
  }

  // ---------------------------------------------------------------- first run
  async function setup(view, st, step, my) {
    if (step === 'history') step = 'client';           // the old history step: its strip now sits on every later step
    const end = step === 'done', i = end ? SETUP.length : Math.max(0, SETUP.indexOf(step)), id = SETUP[i];
    const card = h('section', { class: 'card', 'aria-labelledby': 'setup-h' });
    const next = h('button', { type: 'button', class: 's-btn' }, t('act.continue'));
    const back = h('button', { type: 'button', class: 's-link', onclick: () => leave(i ? { screen: 'setup', step: SETUP[i - 1] } : null) }, HY.ic('back'), t('act.back'));
    let leaveHook = null;
    const leave = (to) => { if (leaveHook) leaveHook(); if (to) go(to); };
    const forward = () => leave({ screen: 'setup', step: SETUP[i + 1] || 'done' });
    next.addEventListener('click', () => { if (next.getAttribute('aria-disabled') === 'true') return; (next.onGo || forward)(); });
    // from linking on, the sync strip: the same place on every later step; the chat step polls it with its list
    const strip = i >= SYNC_FROM ? syncStrip() : null;
    const ctx = { st, card, next, forward, my, strip, grow: false, ownSync: false, setLeave: (f) => { leaveHook = f; } };
    await ({ welcome: sWelcome, link: sLink, client: sClient, chats: sChats, start: sStart, done: sDone })[end ? 'done' : id](ctx);
    if (my !== renderId) return;
    if (strip && !ctx.ownSync) poll(async () => strip.draw(await src.history()), 3000);
    const head = findEl(card, (e) => e.tagName === 'H1');
    if (head) head.setAttribute('id', 'setup-h');
    // A wide window splits in two: the harbour-blue side with the step's drawing and the five steps, and the step itself.
    // A narrow one shows only the step; its own header then says which step it is.
    const sea = h('aside', { class: 's-sea', 'aria-labelledby': 'sea-h' },
      h('div', { class: 'top' }, h('div', { class: 's-brand' }, HY.mark(), h('span', null, 'Halyard')),
        end ? null : h('span', { class: 'chip', 'aria-hidden': 'true' }, t('setup.count', { n: i + 1, all: SETUP.length }))),
      h('div', { class: 'art' }, HY.art(end ? 'done' : id)),
      h('h2', { class: 's-vh', id: 'sea-h' }, t('setup.path')),
      h('ol', { class: 's-path' }, SETUP.map((s, k) => h('li', { class: k < i ? 'done' : k === i ? 'now' : null, 'aria-current': k === i ? 'step' : null },
        HY.stepMark(s), h('span', null, t('setup.s.' + s))))));
    view.append(h('div', { class: 's-setup' }, sea, h('div', { class: 's-first' + (ctx.grow ? ' grow' : '') },
      h('header', { class: 'head' }, h('div', { class: 's-brand' }, HY.mark(), h('span', null, 'Halyard')),
        end ? null : h('div', { class: 's-count' }, h('span', null, t('setup.count', { n: i + 1, all: SETUP.length })),
          h('span', { class: 's-steps', 'aria-hidden': 'true' }, SETUP.map((_, k) => h('i', { class: k <= i ? 'on' : null }))))),
      strip ? strip.el : null,
      h('main', null, card),
      // the language choice on the first step (Settings has it too); Back on the steps after it; nothing back from the end
      h('div', { class: 'end' }, i === 0 ? langPick() : end ? h('span') : back, next))));
  }
  const disable = (btn, off) => btn.setAttribute('aria-disabled', off ? 'true' : 'false');

  function sWelcome({ card, next }) {
    const box = h('input', { type: 'checkbox', id: 'accept' });
    box.checked = !!setupMem.accepted;
    disable(next, !box.checked);
    box.addEventListener('change', () => { setupMem.accepted = box.checked; disable(next, !box.checked); });
    const pt = (icon, text, risk) => h('li', { class: risk ? 'risk' : null }, HY.ic(icon), h('span', null, text));
    card.append(title(t('w.title')), h('p', null, t('w.lead')),
      h('ul', { class: 's-points' }, pt('person', t('w.p.choose')), pt('you', t('w.p.approve') + except(shown && shown.st)), pt('unknown', t('w.p.risk'), true), pt('phone', t('w.p.local')), pt('plug', t('ai.provider')), pt('get', t('w.p.update'))),
      h('label', { class: 's-check', for: 'accept' }, box, h('span', null, t('w.accept'))));
    next.addEventListener('click', () => { if (!box.checked) { box.focus(); say(t('w.accept_first')); } });
  }

  function sLink({ card, next, forward, setLeave }) {
    disable(next, true); next.textContent = t('l.waiting');
    let os = setupMem.os || 'android';
    const code = h('div', { class: 'code', role: 'img', 'aria-label': t('l.qr_label') }, h('div', { class: 's-load' }, h('i')));
    const when = h('p', { class: 'when', 'aria-live': 'off' });
    const steps = h('ol');
    const drawSteps = () => steps.replaceChildren(...['1', '2', '3', '4'].map((n) => h('li', null, h('span', null, t('l.' + os + '.' + n)))));
    const seg = h('div', { class: 's-seg', role: 'radiogroup', 'aria-label': t('l.phone') });
    for (const [id, name] of [['android', 'Android'], ['iphone', 'iPhone']]) seg.append(h('button', { type: 'button', role: 'radio', 'aria-checked': String(os === id), 'data-id': id,
      onclick: () => { os = setupMem.os = id; for (const b of seg.children) b.setAttribute('aria-checked', String(b.dataset.id === os)); drawSteps(); } }, name));
    drawSteps();
    const qrPart = h('div', { class: 's-qr' }, code, when);
    const fail = h('div', { hidden: true });
    const wrap = h('div', { class: 's-link-wrap' }, qrPart, h('div', { class: 's-taps' }, seg, steps, h('p', { class: 's-dim' }, t('l.secret'))));
    const trust = h('div', { class: 's-trust' }, [['phone', 'l.trust.step'], ['done', 'l.trust.server'], ['person', 'l.trust.ai']].flatMap(([ic, k]) => [HY.ic(ic), h('p', null, t(k))]));
    card.append(title(t('l.title')), h('p', null, t('l.lead')), fail, wrap, trust);
    let expires = 0;
    every(() => { if (expires) when.textContent = t('l.next_code', { t: HY.mmss((expires - HY.now()) / 1000) }); }, 1000);
    const off = src.watch((e) => {
      if (e.type === 'pair.code') {
        fail.hidden = true; wrap.hidden = false;
        code.replaceChildren(qrSvg(e.grid)); code.setAttribute('class', 'code'); expires = e.expires_at;
        when.textContent = t('l.next_code', { t: HY.mmss((expires - HY.now()) / 1000) });
        if (e.n > 1) say(t('l.new_code'));
      } else if (e.type === 'pair.error') {
        const why = pairCode(e.code);
        code.replaceChildren(); expires = 0; wrap.hidden = true;
        when.textContent = '';
        fail.replaceChildren(pairFailure(why, () => { fail.hidden = true; wrap.hidden = false; code.replaceChildren(h('div', { class: 's-load' }, h('i'))); src.pairStart(); }));
        fail.hidden = false; say(t('pf.' + why + '.title'));
      } else if (e.type === 'pair.success') {
        code.replaceChildren(); say(t('l.linked')); forward();
      }
    });
    offs.push(off);
    // the code is a secret: drop it from the screen and stop linking when the person leaves this step
    setLeave(() => { code.replaceChildren(); src.pairCancel(); });
    timers.push(() => { code.replaceChildren(); src.pairCancel(); });
    src.pairStart();
  }
  function qrSvg(grid) {
    const n = grid.length, q = 4, d = [];
    for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (grid[y][x]) d.push('M' + (x + q) + ' ' + (y + q) + 'h1v1h-1z');
    return HY.svg('svg', { viewBox: '0 0 ' + (n + 2 * q) + ' ' + (n + 2 * q), 'shape-rendering': 'crispEdges', 'aria-hidden': 'true' },
      HY.svg('rect', { width: String(n + 2 * q), height: String(n + 2 * q), fill: '#ffffff' }), HY.svg('path', { d: d.join(''), fill: '#000000' }));
  }
  // the linking failures the page has texts for; any other code is shown as a refused link
  const PAIR_FAIL = ['expired', 'no_internet', 'outdated', 'too_many', 'phone_offline', 'refused', 'keychain', 'busy', 'passkey', 'blocked'];
  const pairCode = (c) => PAIR_FAIL.includes(c) ? c : 'refused';
  function pairFailure(code, retry) {
    return h('div', { class: 's-outcome bad', role: 'alert' }, HY.ic('stop', 'big'),
      h('h2', null, t('pf.' + code + '.title')), h('p', null, t('pf.' + code + '.body')),
      code === 'blocked' ? null : h('div', { class: 's-acts' }, h('button', { type: 'button', class: 's-btn', onclick: retry }, t(code === 'expired' ? 'pf.new_code' : 'act.try_again'))));
  }

  /** The sync strip: from linking on, on every later step, on Home and on Chats. A moving bar and how much has
   * arrived so far (never "0 messages"), and that the person can go on. When everything is here it says so for a
   * few seconds and leaves; a window that never saw it loading shows nothing. draw() returns whether to ask again. */
  const SYNC = { seen: false, doneAt: 0 }, DONE_SHOWN = 4000;
  function syncStrip() {
    const bar = h('div', { class: 's-load', role: 'progressbar', 'aria-label': t('hi.label') }, h('i'));
    const head = h('b'), now = h('span', { 'aria-live': 'off' }), more = h('span', { class: 'go' });
    const el = h('div', { class: 's-sync', hidden: true }, bar, h('p', null, head, ' ', now, ' ', more));
    return { el, draw(x) {
      if (x.state === 'done') {
        if (!SYNC.seen) { el.hidden = true; return false; }
        if (!SYNC.doneAt) { SYNC.doneAt = HY.now(); say(t('hi.done')); }
        const left = DONE_SHOWN - (HY.now() - SYNC.doneAt);
        el.hidden = left <= 0;
        el.setAttribute('class', 's-sync done');
        bar.hidden = true; head.textContent = t('hi.done'); now.textContent = ''; more.textContent = '';
        return left > 0;
      }
      SYNC.seen = true; SYNC.doneAt = 0;
      const slow = !x.messages && slowHistory();
      el.hidden = false; bar.hidden = false;
      el.setAttribute('class', 's-sync' + (slow ? ' slow' : ''));
      head.textContent = t('hi.label');
      const words = x.messages ? t('hi.count', { m: HY.num(x.messages), c: HY.num(x.chats) }) : t(slow ? 'hi.slow' : 'hi.wait');
      if (now.textContent !== words) now.textContent = words;
      more.textContent = slow ? '' : t('hi.go_on');
      return true;
    } };
  }
  const HISTORY_SLOW = 3 * 60000;
  /** No message for three minutes since this window first waited for them. */
  let waitingSince = 0;
  const slowHistory = () => { if (!waitingSince) waitingSince = HY.now(); return HY.now() - waitingSince >= HISTORY_SLOW; };

  /** Keeps a chat list up to date while messages arrive: new chats come in, the person's choices stay. */
  function fillChats(picker, strip) {
    poll(async () => {
      const x = await src.history(), more = strip.draw(x);
      picker.arrived(await src.chats(), x.state !== 'done');
      return more;
    }, 3000);
  }

  // connect your AI: Add and what to do next; no waiting here (the app sees Halyard only after it is reopened)
  async function sClient({ card, my }) {
    const [clients, snip] = await Promise.all([src.clients(), src.snippet()]);
    if (my !== renderId) return;
    const apps = clientPart(clients, snip.text, my);
    card.append(title(t('cl.title')), h('p', null, t('cl.lead')), apps.found, apps.more);
  }

  async function sChats(ctx) {
    const { st, card, next, forward, my, strip } = ctx;
    const list = await src.chats();
    if (my !== renderId) return;
    ctx.grow = ctx.ownSync = true;
    const note = h('p', { 'aria-live': 'polite' });
    // The switches show the real allow list. A first install has nothing readable, so nothing is on. When setup is
    // entered again (Link again, or after Disconnect) the chats allowed before are on, and a line says so; Continue
    // narrows every one of them the person switched off (applyChats), so the screen never shows less than the AI can read.
    const kept = list.filter((c) => c.readable).length;
    const label = (ch) => { const n = list.filter((c) => ch.has(c.jid) ? ch.get(c.jid) : c.readable).length; next.textContent = n ? HY.plural('c.allow', n) : t('c.none'); };
    const picker = chatPicker(list, { setup: true, changed: label });
    label(picker.changes);
    card.append(title(t('c.title')), h('div', { class: 's-intro' }, kept ? h('p', { 'data-kept': String(kept) }, HY.plural('c.kept', kept)) : h('p', null, t('c.lead')),
      h('p', null, t('ai.provider'))), picker.el, note);
    fillChats(picker, strip);
    next.onGo = async () => {
      const r = await applyChats(st, list, picker.changes);
      if (r.ok) forward(); else if (r.error !== 'cancelled') { note.setAttribute('class', 's-hot'); note.textContent = why(r); say(why(r)); }
    };
  }

  // start at sign-in, switched on by default; Continue does what the switch shows
  function sStart({ st, card, next, forward }) {
    const can = auto(st) !== undefined;
    if (setupMem.autostart === undefined) setupMem.autostart = true;
    const note = h('p', { 'aria-live': 'polite' });
    const sw = h('button', { type: 'button', class: 's-pick', role: 'switch', 'aria-checked': String(setupMem.autostart), onclick: () => {
      setupMem.autostart = !setupMem.autostart; sw.setAttribute('aria-checked', String(setupMem.autostart)); note.textContent = '';
    } }, h('span', { class: 'av' }, HY.ic('play')), h('span', { class: 'nm' }, h('b', null, t('as.switch'))), h('span', { class: 's-switch', 'aria-hidden': 'true' }));
    card.append(title(t('as.title')), h('p', null, t('as.lead')),
      can ? h('div', { class: 's-box' }, sw) : h('p', { class: 's-hot' }, t('as.na')), note, h('p', { class: 's-dim' }, t('as.later')));
    let tried = false;
    next.onGo = async () => {
      if (!can || tried || setupMem.autostart === auto(st)) { forward(); return; }
      const r = await src.setAutostart(setupMem.autostart);
      if (r.ok) { forward(); return; }
      tried = true; note.setAttribute('class', 's-hot'); note.textContent = t('as.failed'); say(t('as.failed'));
    };
  }

  // the end: what is connected, the one sentence to try in the AI app, what goes on in the background, one button
  async function sDone({ st, card, next, my }) {
    const [clients, list] = await Promise.all([src.clients(), src.chats()]);
    if (my !== renderId) return;
    const apps = clients.filter((c) => c.registered).map((c) => HY.shown(c.name)), n = list.filter((c) => c.readable).length;
    const item = (icon, head, value, hot) => h('div', { class: 's-row wrap' }, h('span', { class: 'av' }, HY.ic(icon)),
      h('div', null, h('h3', null, head), h('p', { class: hot ? 's-hot' : null }, value)), h('span'));
    const on = auto(st);
    card.append(title(t('d.title')),
      h('div', { class: 's-box' },
        item('phone', t('home.phone'), t('d.linked', { device: st.link.device_name })),
        item('plug', t('home.ai'), apps.length ? HY.list(apps) : t('d.ai_none'), !apps.length),
        item('person', t('nav.chats'), n ? HY.plural('home.reading_on', n) : t('d.chats_none'), !n),
        on === undefined ? null : item('play', t('d.background'), t(on === true ? 'd.autostart_on' : 'd.autostart_off'), on !== true)),
      h('p', null, t('d.try_lead')),
      h('div', { class: 's-try' }, h('q', null, t('d.ask')), copyButton(t('d.ask'))));
    next.textContent = t('d.open');
    next.onGo = () => go({ screen: 'home', step: '' });
  }

  // ---------------------------------------------------------------- the daemon is not there
  // what the last Start or Restart ended with, said once on the screen drawn after it (never a silent return)
  let startSaid = '';
  const START_RES = ['no_daemon', 'start', 'not_answering', 'restart_failed', 'stopped'];
  const startResult = (r, before) => !r || r.ok !== false ? ''
    : START_RES.includes(r.reason) ? t('f.res.' + r.reason)
    : r.reason === before ? t('f.res.again') : r.error === 'cancelled' ? '' : r.reason ? '' : t('f.res.stopped');
  // not running: Start; starting or restarting: what it does, no button; not answering: Restart; a reason: Try again
  const WAITS = ['starting', 'restarting'];
  // set by the first draw of this opening of the window (a new page): only that one may start the program by itself;
  // a start that fails, or a program that stops later, keeps the screens above with their button (no loop)
  let looked = false, selfStart = false;
  async function startOnce() {
    let r = null;
    try { r = await src.startDaemon(); } catch (_) { r = { ok: false, error: 'internal' }; }
    selfStart = false;
    // still on a "not there" screen: draw what is true now (with what the start ended with); a screen the program's
    // own events already drew (Home, the first run) is left as it is
    if (!shown.fault) return;
    startSaid = startResult(r, 'stopped');
    App.show(src, route);
  }
  async function fault(view, st) {
    const s = st ? st.daemon.state : 'stopped';
    const kids = [title(t('f.' + s + '.title')), h('p', null, t('f.' + s + '.body'))];
    // "not running" never claims start at sign-in while it is off
    const on = st ? auto(st) : undefined, more = s !== 'stopped' ? 'f.' + s + '.more' : on === true ? 'f.stopped.more_on' : on === false ? 'f.stopped.more_off' : 'f.stopped.more';
    const said = startSaid;
    startSaid = '';
    if (WAITS.includes(s)) kids.push(h('div', { class: 's-load', role: 'progressbar', 'aria-label': t('f.' + s + '.title') }, h('i')));
    else {
      const note = h('p', { class: 's-dim', role: 'status' }, said);
      const btn = h('button', { type: 'button', class: 's-btn', onclick: async () => {
        // a daemon that stopped with a reason is started again too: the screen then says what is true now
        if (s !== 'version') {
          btn.disabled = true;
          btn.setAttribute('aria-busy', 'true');
          note.textContent = t('f.checking');
          let r = null;
          try { r = await src.startDaemon(); } catch (_) { r = { ok: false, error: 'internal' }; }
          startSaid = startResult(r, s);
        }
        App.show(src, route);
      } }, t(s === 'stopped' ? 'f.start' : s === 'not_answering' ? 'f.restart' : 'act.try_again'));
      kids.push(h('div', { class: 's-acts' }, btn), note);
    }
    if (t(more)) kids.push(h('p', { class: 's-dim' }, t(more)));
    view.append(h('div', { class: 's-lone' }, h('main', { class: 's-say' }, h('div', { class: 's-brand' }, HY.mark(), h('span', null, 'Halyard')), ...kids)));
    if (said) say(said);
  }
})();
