// The chooser: the person ticks the chats their AI may read, inside a Halyard card (docs/DESIGN.md "Choosing chats on
// a card"). The setup card (setup-card.html) and the Send card (draft-card.html) both show it; halyard-mcp puts this
// file into each page where it says so (internal/card), inside the page's own script, after hidden.js: one source, no
// build step. It needs render() from hidden.js and HyCard from card.js.
//
// What it shows comes only from Halyard's app-only tools: halyard_chats_list gives the chats and a one-time value
// bound to exactly that list (in the result's _meta, which hosts keep from the model); halyard_chats_allow is the press.
// Names are chosen by other people: they are drawn as text only, hidden and direction-changing characters as boxes, cut
// visibly, one line each, inside their own row. Nothing is ticked in advance except what is already readable; a name
// from the AI only fills the search box, marked as its suggestion. The model learns only the number allowed.
function hyChooser(o) {
  "use strict";
  // o: { request, fill, texts (chatscard.* as the page got them), suggest, onOpen (optional: "Open Halyard"),
  //      onDone(count, paused) }
  const NAME_MAX = 60; // characters of a name shown before it is cut (with "…")
  const SEARCH_MS = 300;
  const T = Object.assign({
    title: "Choose chats your AI may read", search: "Search chats", suggested: "Suggested by your AI",
    list: "Your chats, the most recent first", readable: "Readable already", window_only: "Change in Halyard's window",
    group: "Group", person: "Person", members: "{n} members", last: "Last message {date}", no_number: "number not known",
    calls_self: "calls themself “{name}”", no_name: "No name", none_found: "No chat found.", more: "More chats exist: search to find them.",
    allow_n: "Allow reading ({n})", allow: "Allow", back: "Back", open: "Open Halyard", chosen_n: "{n} chosen",
    same_name: "another chat has the same name", max: "At most {n} chats at a time.", effect: "Your AI can then read these chats' messages, old and new. You can change this in Halyard's window.",
    remove: "To take a chat away, use Halyard's window.", confirm: "Allow your AI to read these chats?", loading: "Loading your chats…",
    allowing: "Allowing…", done: "Your AI may now read {n} more chats.", done_one: "Your AI may now read 1 more chat.",
    paused: "Reading is paused in Halyard's settings: your AI reads them once it is switched back on.",
    "model.allowed": "Halyard card: the person allowed {n} more chats for you to read. List them with wa_list_chats.",
    no_answer: "Halyard did not answer. Try again in a moment.", card_off: "Halyard's card is switched off in Halyard's settings.",
    "e.gone": "This list is no longer valid. Here it is again: check it and press again.",
    "e.stale": "The list changed while it was shown. Here it is again: check it and press again.",
    "e.list_changed": "A chat's name changed meanwhile. Here is the list again: check it and press again.",
    "e.policy_changed": "Your readable chats were changed meanwhile, in Halyard's window. Here is the list again.",
    "e.account_changed": "Another WhatsApp account was linked meanwhile. Nothing was allowed.",
    "e.list_broken": "Halyard cannot read its list of chosen chats. Open Halyard's window.",
    "e.readable": "One of these chats is readable already. Here is the list again.",
    "e.window_only": "One of these chats can only be changed in Halyard's window.",
    "e.too_many": "At most {n} chats at a time.", "e.none": "Choose at least one chat.",
    "e.updating": "Halyard is updating. Try again in a moment.", "e.failed": "Nothing was allowed. Try again, or use Halyard's window.",
  }, o.texts || {});
  const lang = document.documentElement.lang || "en";
  const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text !== undefined) e.textContent = text; return e; };
  const fold = (s) => String(s || "").replace(/[İIı]/g, "i").normalize("NFD").replace(/\p{M}/gu, "").toLowerCase().trim();
  // one line, cut visibly: white space of any kind becomes one space, so a name never breaks a row
  const oneLine = (s) => { const t = [...String(s || "").replace(/\s+/gu, " ").trim()]; return t.length > NAME_MAX ? t.slice(0, NAME_MAX).join("") + "…" : t.join(""); };
  const nameNode = (s) => { const b = el("bdi", "cn"); render(b, oneLine(s)); return b; }; // render: hidden.js
  const date = (ms) => { try { return new Intl.DateTimeFormat(lang, { dateStyle: "medium" }).format(new Date(ms)); } catch (e) { return new Date(ms).toISOString().slice(0, 10); } };

  // the page's own sail and answer marks, copied (no markup is ever written)
  const copy = (sel) => { const n = document.querySelector(sel); return n ? n.cloneNode(true) : el("span"); };
  // ---- the page parts
  const root = el("main", "card chooser"); root.setAttribute("aria-labelledby", "ch-title");
  const head = el("div", "head");
  head.append(copy(".head .sail"));
  const title = el("h2", "t ch-title", T.title); title.id = "ch-title"; title.tabIndex = -1;
  head.append(title);
  const pickFace = el("div", "ch-face"), confFace = el("div", "ch-face"); confFace.hidden = true;
  // search, with the AI's suggestion marked as such
  const sLabel = el("label", "ch-lbl", T.search); sLabel.htmlFor = "ch-q";
  const q = el("input", "ch-q"); q.id = "ch-q"; q.type = "search"; q.autocomplete = "off"; q.spellcheck = false; q.maxLength = 100; q.setAttribute("dir", "auto");
  const sugg = el("p", "ch-sugg"); sugg.id = "ch-sugg"; sugg.hidden = true;
  const listLbl = el("p", "ch-lbl", T.list); listLbl.id = "ch-list-lbl";
  const list = el("div", "ch-list"); list.id = "ch-list"; list.setAttribute("role", "group"); list.setAttribute("aria-labelledby", "ch-list-lbl");
  const more = el("p", "ch-note", T.more); more.hidden = true;
  const effect1 = el("p", "ch-effect", T.effect), remove = el("p", "ch-note", T.remove);
  const count = el("p", "ch-count"); count.setAttribute("role", "status"); count.setAttribute("aria-live", "polite");
  const row1 = el("div", "row");
  const openBtn = el("button", "btn quiet", T.open); openBtn.type = "button"; openBtn.id = "ch-open"; openBtn.hidden = !o.onOpen;
  const allowN = el("button", "btn main"); allowN.type = "button"; allowN.id = "ch-allow-n"; allowN.disabled = true;
  row1.append(openBtn, allowN);
  pickFace.append(sLabel, q, sugg, listLbl, list, more, effect1, remove, count, row1);
  // the second step: the chosen chats by name, then Allow
  const confTitle = el("p", "ch-conf", T.confirm); confTitle.tabIndex = -1;
  const confList = el("ul", "ch-chosen"); confList.id = "ch-chosen";
  const effect2 = el("p", "ch-effect", T.effect);
  const row2 = el("div", "row");
  const back = el("button", "btn quiet", T.back); back.type = "button"; back.id = "ch-back";
  const allow = el("button", "btn main", T.allow); allow.type = "button"; allow.id = "ch-allow";
  row2.append(back, allow);
  confFace.append(confTitle, confList, effect2, row2);
  const foot = el("div", "foot");
  foot.append(copy(".foot .mark"));
  const otext = el("div", "otext"), status = el("div", "status"); status.id = "ch-status"; status.setAttribute("role", "status"); status.setAttribute("aria-live", "polite");
  otext.append(status); foot.append(otext);
  root.append(head, pickFace, confFace, foot);

  // ---- state: the newest list (rows, value, hash), the ticked chats by id, what the search shows
  let cur = null, ticked = new Map(), asked = 0, timer = 0, busy = false, done = false, max = 20;
  // Allow works only a second after the names were shown, as Send does on the Send card: a double click or a held
  // Enter on the first step must not run through the second one unread. The second counts only while the card is on
  // screen with a size (a host may hide it or give it no height), and starts again whenever the names are drawn again
  // (Back and Allow reading again, or a list that came in while they were shown).
  const ARM_MS = 1000;
  const onScreen = () => document.visibilityState !== "hidden" && innerHeight > 0 && innerWidth > 0;
  let armTimer = 0, armed = false, loads = 0;
  function disarm() { clearTimeout(armTimer); armTimer = 0; armed = false; allow.disabled = true; }
  function arm() { disarm(); armWait(); }
  function armWait() {
    if (armed || armTimer || done || confFace.hidden || !onScreen()) return;
    armTimer = setTimeout(() => {
      armTimer = 0;
      if (done || confFace.hidden || !onScreen()) return; // shown again later: armWait starts the second again
      armed = true; if (!busy) allow.disabled = false;
    }, ARM_MS);
  }
  function armSeen() {
    if (onScreen()) armWait();
    else if (!armed) { clearTimeout(armTimer); armTimer = 0; }
  }
  addEventListener("resize", armSeen);
  document.addEventListener("visibilitychange", armSeen);
  function say(msg, kind) {
    status.textContent = msg || ""; foot.classList.toggle("has", !!msg);
    if (kind) foot.dataset.mark = kind; else delete foot.dataset.mark;
  }
  const rowParts = (c) => hyChatRow(c, T, o.fill, date);
  function nameLine(c, into) {
    const p = rowParts(c);
    const line = el("span", "cl");
    if (p.unsaved) line.append(el("bdi", "cn", p.main)); else line.append(nameNode(p.main));
    into.append(line);
    if (p.unsaved && c.name_source === "self" && c.name) {
      // a push name only as "calls themself …", drawn by the rule
      const s = el("span", "cs"), parts = String(T.calls_self).split("{name}");
      s.append(parts[0] || ""); s.append(nameNode(c.name)); s.append(parts.slice(1).join("{name}"));
      into.append(s);
    }
    into.append(el("span", "csub", p.sub));
  }
  function counts() {
    const n = ticked.size;
    allowN.textContent = o.fill(T.allow_n, { n }); allowN.disabled = n === 0 || busy || done;
    count.textContent = n ? o.fill(T.chosen_n, { n }) + (n >= max ? " " + o.fill(T.max, { n: max }) : "") : "";
  }
  function draw() {
    list.textContent = "";
    if (!cur) return;
    const f = fold(q.value), digits = q.value.replace(/[\s+\-]/g, "");
    const shown = cur.rows.filter((c) => ticked.has(c.jid) || !f || fold(c.name).includes(f) || (/^\d+$/.test(digits) && String(c.number || "").includes(digits)));
    if (!shown.length) list.append(el("p", "ch-empty", T.none_found));
    for (const c of shown) {
      const lab = el("label", "ch-row");
      const box = el("input"); box.type = "checkbox";
      const text = el("span", "ch-text");
      nameLine(c, text);
      if (c.readable) { box.checked = true; box.disabled = true; text.append(el("span", "ch-tag", T.readable)); lab.classList.add("is-readable"); }
      else if (c.window) { box.disabled = true; text.append(el("span", "ch-tag", T.window_only)); lab.classList.add("is-window"); }
      else {
        box.checked = ticked.has(c.jid);
        box.disabled = busy || done || (!box.checked && ticked.size >= max);
        box.addEventListener("change", () => {
          if (box.checked && ticked.size < max) ticked.set(c.jid, c); else ticked.delete(c.jid);
          counts(); draw(); const again = list.querySelector('input[data-jid="' + CSS.escape(c.jid) + '"]'); if (again) again.focus();
        });
      }
      box.dataset.jid = c.jid;
      lab.append(box, text);
      list.append(lab);
    }
    more.hidden = !cur.more;
    counts();
  }
  // a new list from Halyard: the ticked chats stay (keep), each with the row the new list shows for it
  async function load(query) {
    const mine = ++asked;
    let r = null;
    try { r = await o.request("tools/call", { name: "halyard_chats_list", arguments: { query, keep: [...ticked.keys()] } }, 15000); } catch (e) { r = null; }
    if (mine !== asked || done) return;
    const m = r && r._meta && r._meta["halyard/chats"];
    const code = r && r.structuredContent && r.structuredContent.outcome;
    if (!m || !Array.isArray(m.rows) || !m.token) {
      say(code === "card_off" ? T.card_off : code === "list_broken" ? T["e.list_broken"] : T.no_answer, "hot");
      if (code === "card_off") { done = true; q.disabled = true; }
      counts(); return;
    }
    cur = { rows: m.rows, token: m.token, hash: m.hash, more: !!m.more, paused: !!m.paused };
    if (m.max > 0) max = m.max;
    const now = new Map();
    for (const c of cur.rows) if (ticked.has(c.jid) && !c.readable && !c.window) now.set(c.jid, c);
    ticked = now;
    loads++;
    say(""); draw();
    // a list that came in while the chosen names were shown (a search typed just before Allow reading): the names
    // are drawn again from it and the second starts again, so Allow allows exactly what is shown
    if (!confFace.hidden && !busy) {
      if (ticked.size) { confDraw(); arm(); } else { disarm(); confFace.hidden = true; pickFace.hidden = false; }
    }
  }
  function confDraw() {
    confList.textContent = "";
    for (const c of ticked.values()) { const li = el("li", "ch-row"); const t = el("span", "ch-text"); nameLine(c, t); li.append(t); confList.append(li); }
  }
  q.addEventListener("input", () => {
    sugg.hidden = true; draw(); // at once on what is loaded, then Halyard's own search
    clearTimeout(timer); timer = setTimeout(() => load(q.value), SEARCH_MS);
  });
  allowN.addEventListener("click", () => {
    if (!ticked.size || busy || done) return;
    confDraw();
    pickFace.hidden = true; confFace.hidden = false; say(""); arm(); confTitle.focus();
  });
  back.addEventListener("click", () => { disarm(); confFace.hidden = true; pickFace.hidden = false; allowN.focus(); });
  openBtn.addEventListener("click", () => { if (o.onOpen) o.onOpen(say); });
  allow.addEventListener("click", async () => {
    if (busy || done || !armed || !cur || !ticked.size) return;
    busy = true; allow.disabled = back.disabled = true; allow.classList.add("busy"); say(T.allowing);
    const chosen = [...ticked.values()].map((c) => ({ jid: c.jid, name: c.name, number: c.number }));
    let r = null;
    try { r = await o.request("tools/call", { name: "halyard_chats_allow", arguments: { token: cur.token, hash: cur.hash, chosen } }, 20000); } catch (e) { r = null; }
    busy = false; allow.disabled = back.disabled = false; allow.classList.remove("busy");
    const sc = r && r.structuredContent;
    if (sc && sc.outcome === "allowed" && sc.count > 0) {
      done = true; q.disabled = true; confFace.hidden = true; pickFace.hidden = true; root.classList.add("done");
      say((sc.count === 1 ? T.done_one : o.fill(T.done, { n: sc.count })) + (sc.paused ? " " + T.paused : ""), "ok");
      foot.classList.remove("in"); void foot.offsetWidth; foot.classList.add("in");
      // only the number reaches the model; hosts may ignore this
      o.request("ui/update-model-context", { content: [{ type: "text", text: o.fill(T["model.allowed"], { n: sc.count }) }] }, 5000).catch(() => {});
      if (o.onDone) o.onDone(sc.count, !!sc.paused);
      return;
    }
    const code = sc ? sc.outcome : "no_answer";
    if (code === "card_off") { done = true; confFace.hidden = true; pickFace.hidden = true; say(T.card_off, "hot"); return; }
    if (code === "account_changed") { done = true; confFace.hidden = true; pickFace.hidden = true; say(T["e.account_changed"], "hot"); return; }
    // the value was used: a fresh list, back on the first step, the ticks kept where the chats still allow it
    confFace.hidden = true; pickFace.hidden = false;
    const msg = code === "no_answer" ? T.no_answer : (T["e." + code] ? o.fill(T["e." + code], { n: max }) : T["e.failed"]);
    await load(q.value);
    say(msg, "hot"); title.focus();
  });

  // ---- start: the suggestion only fills the search box
  function start(host) {
    host.append(root);
    if (o.suggest) {
      // the AI's words go into a text box, where no box can be drawn: hidden characters are left out
      q.value = [...String(o.suggest).replace(HIDDEN, "").replace(/\s+/gu, " ").trim()].slice(0, 100).join("");
      sugg.textContent = T.suggested; sugg.hidden = false; q.setAttribute("aria-describedby", "ch-sugg");
    }
    say(T.loading); counts();
    load(q.value);
    title.focus();
  }
  window.__chooser = { get ticked() { return [...ticked.keys()]; }, get rows() { return cur ? cur.rows.length : 0; }, get done() { return done; }, get armed() { return armed; }, get loads() { return loads; },
    get face() { return done ? "done" : !confFace.hidden ? "confirm" : "pick"; } }; // read by the test host only
  return { start, root };
}

// What a chooser row says besides its name: kind, members, the number where the name alone could mislead (a person
// whose name another chat has too), a mark on a group whose name another chat has too (a look-alike of the family
// group is not told apart by a number, and its message text is never shown), the last message. T: the chooser's texts,
// fill: the place-holder filler, date: the date format.
function hyChatRow(c, T, fill, date) {
  "use strict";
  const unsaved = c.kind === "direct" && (c.name_source === "self" || c.name_source === "none" || !c.name);
  const main = unsaved ? (c.number || T.no_number) : (c.name || T.no_name);
  const sub = [c.kind === "group" ? T.group : T.person];
  if (c.kind === "group" && c.members > 0) sub.push(fill(T.members, { n: c.members }));
  if (!unsaved && c.kind === "direct" && c.twin) sub.push(c.number || T.no_number);
  if (c.kind === "group" && c.twin) sub.push(T.same_name);
  if (c.last_at > 0) sub.push(fill(T.last, { date: date(c.last_at) }));
  return { main, unsaved, sub: sub.join(" · ") };
}
