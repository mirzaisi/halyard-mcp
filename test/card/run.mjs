// The Send card in a browser, against the real halyard-mcp and the card trial daemon (test/card/daemon:
// internal/trial's wiring, the fake WhatsApp client, made-up chats). Nothing connects to WhatsApp.
// No packages: Node's own http, net, child_process and WebSocket (Node 22+).
//
//  - speaks MCP to halyard-mcp over stdio, announcing io.modelcontextprotocol/ui (or not). An AI app may start the
//    server more than once and send the card's calls to another process than the one that answered the model (Claude
//    Desktop does), so by default every case runs two halyard-mcp processes for the same client: the model's calls go
//    to one, the card's calls to the other, and the card's questions to "Choose file" alternate between both. A short
//    pass with a single process follows (SHORT_SINGLE); --single runs every case with one process.
//  - plays the host from the MCP Apps spec 2026-01-26: builds the model's tool list (visibility), renders
//    the ui:// page in sandboxed iframes, relays View requests, lets a View call only "app" tools
//  - drives headless Chrome or Edge over the DevTools protocol: real mouse presses, screenshots
//  - talks to the daemon over its pipe for what only the window or the test does (test.sent, test.clock,
//    the readable list, a press in the window, the card switch)
//  - switches the card in Settings through the window's own code (test/card/window, internal/appshell without its
//    WebView; case "settings-switch")
//
// Build first (from the repo root, Windows):
//   set GOTOOLCHAIN=local& set CGO_ENABLED=0& set GOARCH=amd64
//   go build -trimpath -overlay test/card/overlay.json -o %TEMP%\halyard-card\ ./cmd/halyard-mcp ./test/card/daemon ./test/card/window
// (-overlay adds test/card/testdata/cardtest.go to halyard-mcp: it takes files only from this test's own folder, HALYARD_TEST_FILES, never from the
// person's Desktop, Documents or Downloads, and its file dialog is a fake that answers with the path written in
// HALYARD_TEST_PICK, so no dialog opens on the screen. The file is in a testdata folder, so no package of the repository
// holds it and a release build never contains it.)
// Then:
//   node test/card/run.mjs --mcp %TEMP%\halyard-card\halyard-mcp.exe --daemon %TEMP%\halyard-card\daemon.exe --window %TEMP%\halyard-card\window.exe --shots <folder> [--setup-shots <folder>] [--single] [case ...]
// The setup card's cases ("setup-*") start no window: the test build's "Open Halyard" writes the page it would open to a
// file of this test. Their pictures are taken at twice the size, to --setup-shots (default: --shots).
// Everything stays on 127.0.0.1 and in a new temporary folder, removed at the end. Output: <folder>/*.png,
// <folder>/results.json and <folder>/model-sees.json (what the model got, word for word, per case).

import { spawn } from "node:child_process";
import http from "node:http";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import crypto from "node:crypto";
import path from "node:path";
import zlib from "node:zlib";

const arg = (k) => { const i = process.argv.indexOf(k); return i > 0 ? process.argv[i + 1] : undefined; };
const MCP_EXE = arg("--mcp"), DAEMON_EXE = arg("--daemon"), WINDOW_EXE = arg("--window"), SHOTS = arg("--shots"), SETUP_SHOTS = arg("--setup-shots") || SHOTS;
if (!MCP_EXE || !DAEMON_EXE || !SHOTS) { console.error("usage: node test/card/run.mjs --mcp <halyard-mcp.exe> --daemon <daemon.exe> --shots <folder> [case ...]"); process.exit(2); }
const SINGLE_ALL = process.argv.includes("--single");
const rest = process.argv.slice(2).filter((a) => a !== "--single");
const want = rest.filter((a, i) => !a.startsWith("--") && !(i > 0 && rest[i - 1].startsWith("--")));
// one halyard-mcp per case (--single, or the short pass at the end); PASS prefixes that pass's results
let single = SINGLE_ALL, PASS = "";
// the cases of the short single-process pass after the two-process run
const SHORT_SINGLE = ["send", "choose-file", "edit-send", "later-set"];
const HOST_HTML = fs.readFileSync(path.join(import.meta.dirname, "host.html"), "utf8");
const TMP = fs.mkdtempSync(path.join(os.tmpdir(), "halyard-card-test-"));
const HOME = path.join(TMP, "home");
fs.mkdirSync(HOME, { recursive: true });
// the only folder this test's halyard-mcp takes files from (the build with test/card/overlay.json)
const FILES = path.join(TMP, "files");
fs.mkdirSync(FILES, { recursive: true });
// what the fake file dialog answers: a path, or "cancel"
const PICK = path.join(TMP, "pick.txt");
// where the test build's "Open Halyard" writes the pages it would open (a line each); OPEN + ".fail" makes it fail
const OPEN = path.join(TMP, "open.txt");
const opened = () => { try { return fs.readFileSync(OPEN, "utf8").split("\n").filter(Boolean); } catch { return []; } };
const CHROMES = ["C:/Program Files/Google/Chrome/Application/chrome.exe", "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", "C:/Program Files/Microsoft/Edge/Application/msedge.exe"];
const UI_EXT = "io.modelcontextprotocol/ui", UI_MIME = "text/html;profile=mcp-app";
const CARD = "halyard/card";
const ALICE = "15550101@s.whatsapp.net", BOB = "15550102@s.whatsapp.net", GROUP = "120363000000000001@g.us";
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---------------------------------------------------------------- the trial daemon and its pipe
const daemon = {
  p: null, pipe: "",
  async start() {
    try { fs.rmSync(path.join(HOME, "stop")); } catch {}
    this.p = spawn(DAEMON_EXE, [], { env: { ...process.env, HALYARD_HOME: HOME }, stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
    let out = "";
    this.p.stdout.on("data", (d) => { out += d; });
    this.p.stderr.on("data", () => {});
    this.exited = new Promise((r) => this.p.on("exit", r));
    for (let i = 0; i < 200 && !/pipe (\S+)/.test(out); i++) await sleep(50);
    const m = /pipe (\S+)/.exec(out);
    if (!m) throw new Error("the card trial daemon did not start");
    this.pipe = m[1];
    let up = false;
    for (let i = 0; i < 100 && !up; i++) { try { await pipeCall("ping", {}); up = true; } catch { await sleep(50); } }
    if (!up) throw new Error("the daemon's pipe does not answer");
    // Wait until the daemon's connection runs: before that it cannot read a group's member list, and a draft with tags
    // is refused with "the group's member list could not be read now" (right for a WhatsApp that is not connected yet;
    // here the first draft only raced the connection's start, as in the dark tag-count case).
    for (let i = 0; i < 200; i++) { try { if ((await pipeCall("test.online", {})).text === "true") return; } catch {} await sleep(50); }
    throw new Error("the daemon's WhatsApp connection (the fake) did not come up");
  },
  async stop() {
    if (!this.p) return;
    fs.writeFileSync(path.join(HOME, "stop"), "");
    await Promise.race([this.exited, sleep(10000)]);
    try { this.p.kill(); } catch {}
    this.p = null;
    try { fs.rmSync(path.join(HOME, "stop")); } catch {}
  },
  async restart() { await this.stop(); await this.start(); },
};
let pipeId = 1;
function pipeCall(method, params) {
  return new Promise((resolve, reject) => {
    const c = net.connect(daemon.pipe);
    let buf = "";
    const t = setTimeout(() => { c.destroy(); reject(new Error("pipe timeout")); }, 15000);
    c.on("connect", () => c.write(JSON.stringify({ id: pipeId++, method, params }) + "\n"));
    c.on("data", (d) => {
      buf += d; const i = buf.indexOf("\n");
      if (i >= 0) { clearTimeout(t); c.end(); const r = JSON.parse(buf.slice(0, i)); resolve({ text: r.text, isError: !!r.is_error }); }
    });
    c.on("error", (e) => { clearTimeout(t); reject(e); });
  });
}
const pipeJSON = async (method, params) => { const r = await pipeCall(method, params); if (r.isError) throw new Error(method + ": " + r.text); return JSON.parse(r.text); };
const sentList = () => pipeJSON("test.sent", {});

// ---------------------------------------------------------------- MCP over stdio (halyard-mcp)
class Mcp {
  constructor(env = {}) {
    this.p = spawn(MCP_EXE, [], { env: { ...process.env, HALYARD_HOME: HOME, HALYARD_TEST_FILES: FILES, HALYARD_TEST_PICK: PICK, HALYARD_TEST_OPEN: OPEN, ...env }, stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
    this.pending = new Map(); this.id = 1; this.dead = false; this.err = ""; let buf = "";
    this.p.stdout.on("data", (d) => {
      buf += d; let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        const line = buf.slice(0, i); buf = buf.slice(i + 1);
        if (!line.trim()) continue;
        const m = JSON.parse(line);
        if (m.id !== undefined && this.pending.has(m.id)) { const p = this.pending.get(m.id); this.pending.delete(m.id); p(m); }
      }
    });
    this.p.stderr.on("data", (d) => { this.err += d; });
    this.p.on("exit", () => { this.dead = true; for (const p of this.pending.values()) p({ error: { code: -32000, message: "MCP server not connected" } }); this.pending.clear(); });
  }
  raw(method, params) {
    if (this.dead) return Promise.resolve({ error: { code: -32000, message: "MCP server not connected" } });
    const id = this.id++;
    this.p.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
    return new Promise((r) => this.pending.set(id, r));
  }
  async req(method, params) { const m = await this.raw(method, params); if (m.error) throw new Error(m.error.message); return m.result; }
  notify(method, params) { this.p.stdin.write(JSON.stringify({ jsonrpc: "2.0", method, params }) + "\n"); }
  async init(withUI) {
    const capabilities = withUI ? { extensions: { [UI_EXT]: { mimeTypes: [UI_MIME] } } } : {};
    const r = await this.req("initialize", { protocolVersion: "2025-11-25", capabilities, clientInfo: { name: "Example AI (card test)", version: "0.2.0" } });
    this.notify("notifications/initialized", {});
    this.tools = (await this.req("tools/list", {})).tools;
    return r;
  }
  visibility(name) { const t = this.tools.find((x) => x.name === name); return t ? (t._meta?.ui?.visibility ?? ["model", "app"]) : null; }
  modelTools() { return this.tools.filter((t) => (t._meta?.ui?.visibility ?? ["model", "app"]).includes("model")).map((t) => t.name); }
  kill() { try { this.p.kill(); } catch {} }
}

// ---------------------------------------------------------------- the window without its WebView (test/card/window)
// One page message per line in, the window's reply per line out. Start it after a daemon restart: it keeps one pipe
// connection, as the window does.
class Win {
  constructor() {
    if (!WINDOW_EXE) throw new Error("--window <window.exe> is needed for this case");
    this.p = spawn(WINDOW_EXE, ["-pipe", daemon.pipe], { stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
    this.pending = new Map(); this.id = 1; let buf = "";
    this.p.stdout.on("data", (d) => {
      buf += d; let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        const m = JSON.parse(buf.slice(0, i)); buf = buf.slice(i + 1);
        const p = this.pending.get(m.id); if (p) { this.pending.delete(m.id); p(m); }
      }
    });
    this.p.stderr.on("data", () => {});
  }
  op(op, params) {
    const id = this.id++;
    this.p.stdin.write(JSON.stringify({ id, op, params: params ?? {} }) + "\n");
    return Promise.race([new Promise((r) => this.pending.set(id, r)), sleep(15000).then(() => ({ ok: false, error: { code: "timeout" } }))]);
  }
  kill() { try { this.p.stdin.end(); this.p.kill(); } catch {} }
}

// ---------------------------------------------------------------- local web server for the host page
const cases = new Map(); // name -> { cfg, mcp, cards, calls }
// The process a call of the card goes to: the card's process (cards[0]), except the card's questions to "Choose file"
// after its press, which alternate between the processes, starting with the model's.
function cardProcess(c, method, params) {
  if (method === "tools/call" && params?.name === "halyard_card_choose" && !params?.arguments?.start) return c.cards[++c.polls % c.cards.length];
  return c.cards[0];
}
// c.slow: how long a real AI app takes to carry a call to Halyard and its answer back (milliseconds per tool)
async function slowly(c, tool, call) {
  const ms = (c.slow && (c.slow[tool] ?? c.slow["*"])) || 0;
  if (ms) await sleep(ms / 2);
  const out = await call();
  if (ms) await sleep(ms / 2);
  return out;
}
const server = http.createServer(async (req, res) => {
  const send = (code, type, body) => { res.writeHead(code, { "content-type": type, "cache-control": "no-store" }); res.end(body); };
  const [, kind, sub, name] = req.url.split("/");
  if (kind === "host") return send(200, "text/html; charset=utf-8", HOST_HTML);
  const c = cases.get(name);
  if (kind === "api" && sub === "case" && c) return send(200, "application/json", JSON.stringify(c.cfg));
  if (kind === "api" && sub === "rpc" && c) {
    let body = ""; for await (const d of req) body += d;
    const { method, params } = JSON.parse(body);
    let out;
    if (method === "tools/call") {
      const vis = c.mcp.visibility(params?.name);
      c.calls.push(params?.name);
      // Spec: the host MUST reject calls from the View to tools without "app" visibility.
      out = !vis || !vis.includes("app") ? { error: { code: -32601, message: "tool not callable from the app" } } : await slowly(c, params?.name, () => cardProcess(c, method, params).raw(method, params));
    } else if (method === "resources/read" && String(params?.uri).startsWith("ui://")) {
      out = await cardProcess(c, method, params).raw(method, params);
    } else out = { error: { code: -32601, message: "not allowed" } };
    return send(200, "application/json", JSON.stringify(out));
  }
  send(404, "text/plain", "not found");
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const BASE = "http://127.0.0.1:" + server.address().port;

// ---------------------------------------------------------------- headless Chrome over CDP
async function freePort() { return new Promise((r) => { const s = net.createServer(); s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => r(p)); }); }); }
const chromePath = CHROMES.find((p) => fs.existsSync(p));
if (!chromePath) throw new Error("no Chrome or Edge found");
const cdpPort = await freePort();
const chrome = spawn(chromePath, ["--headless=new", "--remote-debugging-port=" + cdpPort, "--user-data-dir=" + path.join(TMP, "profile"),
  "--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync", "--disable-background-networking",
  "--disable-component-update", "--disable-domain-reliability", "--no-pings", "--disable-features=IsolateSandboxedIframes,OptimizationHints,MediaRouter",
  "--hide-scrollbars", "--force-color-profile=srgb", "about:blank"], { stdio: "ignore", windowsHide: true });
let pageWs;
for (let i = 0; i < 100 && !pageWs; i++) {
  await sleep(100);
  try { const list = await (await fetch(`http://127.0.0.1:${cdpPort}/json/list`)).json(); pageWs = list.find((t) => t.type === "page")?.webSocketDebuggerUrl; } catch {}
}
if (!pageWs) throw new Error("Chrome did not start");
const ws = new WebSocket(pageWs);
await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
let cdpId = 1; const cdpPending = new Map(); const contexts = new Map();
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && cdpPending.has(m.id)) { const p = cdpPending.get(m.id); cdpPending.delete(m.id); m.error ? p.j(new Error(m.error.message)) : p.r(m.result); return; }
  if (m.method === "Runtime.executionContextCreated") { const c = m.params.context; if (c.auxData?.isDefault) contexts.set(c.auxData.frameId, c.id); }
  if (m.method === "Runtime.executionContextsCleared") contexts.clear();
};
const cdp = (method, params = {}) => new Promise((r, j) => { const id = cdpId++; cdpPending.set(id, { r, j }); ws.send(JSON.stringify({ id, method, params })); });
await cdp("Page.enable"); await cdp("Runtime.enable");

async function evalMain(expr) { const r = await cdp("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true }); return r.result.value; }
async function viewFrame(i = 0) { const t = await cdp("Page.getFrameTree"); return t.frameTree.childFrames?.[i]?.frame.id; }
async function evalView(expr, i = 0) {
  const fid = await viewFrame(i); const ctx = contexts.get(fid);
  if (!ctx) throw new Error("no context for View frame " + i);
  const r = await cdp("Runtime.evaluate", { expression: expr, contextId: ctx, returnByValue: true });
  return r.result.value;
}
async function until(fn, ms = 8000, what = "condition") {
  const end = Date.now() + ms;
  while (Date.now() < end) { try { const v = await fn(); if (v) return v; } catch {} await sleep(50); }
  throw new Error("timed out waiting for " + what);
}
async function viewport(width, height, mobile, scale = 1) {
  await cdp("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: scale, mobile: !!mobile });
  await cdp("Emulation.setTouchEmulationEnabled", { enabled: !!mobile });
}
// A real (trusted) mouse press in the middle of a View element.
// aim brings the element on screen and gives its middle; click presses the mouse there; press does both
async function aim(selector, i = 0) {
  // A card below the fold reports its real height only once it is on screen, so the first scroll can end short of the
  // button: after a scroll wait until the card stands still, then look again.
  for (let round = 0; round < 3; round++) {
    const y0 = await evalView(`document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect().top`, i);
    const scrolled = await evalMain(`(() => { const f = document.getElementById("view${i}"); const y = f.getBoundingClientRect().top + window.scrollY + ${y0}; if (y - window.scrollY > innerHeight - 60 || y < window.scrollY) { const was = window.scrollY; window.scrollTo(0, Math.max(0, y - innerHeight / 2)); return window.scrollY !== was; } return false; })()`);
    if (!scrolled) break;
    let last = "", same = 0;
    for (let k = 0; k < 40 && same < 4; k++) {
      const now = await evalMain(`(() => { const r = document.getElementById("view${i}").getBoundingClientRect(); return [r.top, r.height, window.scrollY].join(); })()`);
      same = now === last ? same + 1 : 0; last = now; await sleep(50);
    }
  }
  const fr = await evalMain(`(() => { const f = document.getElementById("view${i}"); const r = f.getBoundingClientRect(); return { x: r.left + f.clientLeft, y: r.top + f.clientTop }; })()`);
  const r = await evalView(`(() => { const r = document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`, i);
  return { x: fr.x + r.x, y: fr.y + r.y };
}
async function click({ x, y }) {
  await cdp("Input.dispatchMouseEvent", { type: "mouseMoved", x, y });
  await cdp("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 });
  await cdp("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", clickCount: 1 });
}
const press = async (selector, i = 0) => click(await aim(selector, i));
async function shot(file, dir = SHOTS) {
  await evalMain("window.scrollTo(0, 0)");
  // an ordinary picture first: right after a change of size, headless Chrome can leave the card's frame out of a
  // picture beyond the viewport (the page itself was drawn: an ordinary picture at that moment shows it)
  await cdp("Page.captureScreenshot", { format: "png" });
  const h = await evalMain("Math.ceil(document.documentElement.scrollHeight)");
  const r = await cdp("Page.captureScreenshot", { format: "png", captureBeyondViewport: true, clip: { x: 0, y: 0, width: await evalMain("document.documentElement.clientWidth"), height: h, scale: 1 } });
  if (!PASS) fs.writeFileSync(path.join(dir, file), Buffer.from(r.data, "base64")); // the short pass keeps the main pass's pictures
  return file;
}

// ---------------------------------------------------------------- one case
const results = [], modelSees = {}, cleanups = [];
function check(c, what, ok, detail) { c = PASS + c; results.push({ case: c, check: what, pass: !!ok, detail: detail ?? "" }); console.log((ok ? "PASS " : "FAIL ") + c + ": " + what + (detail ? " (" + detail + ")" : "")); }
const viewState = (i = 0) => evalView("window.__card && window.__card.state", i);
const viewStatus = (i = 0) => evalView("document.getElementById('status').textContent", i);
const resultText = (r) => (r?.content || []).map((c) => c.text).join("\n");
const done = (i = 0) => until(async () => (await viewState(i)) === "done", 8000, "the card's answer");

// Every case starts with a restarted daemon: no draft waits, the clock is real.
// The test client is not in card.Checked, so every case but "unchecked-client" first switches the
// card on, as the person does in Settings.
async function openCase(name, o) {
  await daemon.restart();
  await pipeJSON("card.set", { on: true });
  // scheduled messages survive a restart (Send later): a later-* case starts with none left by an earlier one
  if (name.startsWith("later")) for (const x of await pipeJSON("schedule.list", {})) await pipeJSON("schedule.cancel", { id: x.id, place: "window" });
  if (o.before) await o.before();
  const mcp = new Mcp();
  await mcp.init(true);
  let cards = [mcp];
  if (!single) { // the card's own process: a second halyard-mcp for the same AI client
    const second = new Mcp();
    await second.init(true);
    cards = [second, mcp];
  }
  const draft = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: o.to, text: o.text, ...(o.args || {}) } });
  modelSees[PASS + name] = resultText(draft);
  return showCase(name, mcp, draft, { ...o, cards });
}
async function showCase(name, mcp, draft, o) {
  const cards = o.cards || [mcp];
  const html = (await cards[0].req("resources/read", { uri: "ui://halyard/draft-card.html" })).contents[0].text;
  const toolResult = JSON.parse(JSON.stringify(draft));
  if (o.tamper) o.tamper(toolResult._meta[CARD]);
  const c = { mcp, cards, polls: 0, kill() { for (const m of new Set([mcp, ...cards])) m.kill(); }, calls: [], draft, cfg: { html, theme: o.theme || "light", width: o.width || 800, frames: o.frames || 1, ask: o.ask || "Tell Alice I'll be there at 6.", toolInput: { to: o.to, text: o.text }, toolResult,
    first: o.first || "", showAfter: o.showAfter || 0 } };
  cases.set(name, c);
  await viewport(o.width || 800, o.height || 640, o.mobile);
  contexts.clear();
  await cdp("Page.navigate", { url: BASE + "/host/" + name });
  for (let i = 0; i < c.cfg.frames; i++) await until(async () => { const s = await viewState(i); return s && s !== "wait" && s !== "check"; }, 8000, "card " + i);
  // Send works only a second after the card was shown (as in Halyard's window); case "arm-delay" checks that
  if (!o.noArmWait) for (let i = 0; i < c.cfg.frames; i++) await until(() => evalView("window.__card.state !== 'ready' || window.__card.armed", i), 4000, "arm " + i);
  await sleep(150); // let size-changed settle
  return c;
}
async function closeCase(name) { const c = cases.get(name); c?.kill(); }
const meta = (c) => c.draft._meta[CARD];
const sendCalls = (c) => c.calls.filter((n) => n === "halyard_card_send").length;
async function direct(c, tool = "halyard_card_send", args) { // a direct call, as a buggy or hostile host (or a model it lets through) could make
  const m = meta(c);
  const a = args || { draft_id: m.draft_id, hash: m.hash, token: m.token, shown: { recipient: m.to, name: m.to_name, text: m.text, file_sha256: "" } };
  const r = await c.mcp.raw("tools/call", { name: tool, arguments: a });
  if (r.error) return { outcome: "rpc_error", text: r.error.message };
  return r.result.structuredContent ?? { outcome: r.result.isError ? "rejected" : "no_outcome", text: resultText(r.result) };
}

// A small real PNG (solid colour), for the file preview picture.
function png(w, h, rgb) {
  const crcT = new Int32Array(256).map((_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c; });
  const crc = (b) => { let c = -1; for (const x of b) c = crcT[(c ^ x) & 255] ^ (c >>> 8); return (c ^ -1) >>> 0; };
  const chunk = (t, d) => { const l = Buffer.alloc(4); l.writeUInt32BE(d.length); const td = Buffer.concat([Buffer.from(t), d]); const c = Buffer.alloc(4); c.writeUInt32BE(crc(td)); return Buffer.concat([l, td, c]); };
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(h, 4); ihdr[8] = 8; ihdr[9] = 2;
  const raw = Buffer.alloc((w * 3 + 1) * h); for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) raw.set(rgb, y * (w * 3 + 1) + 1 + x * 3);
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

// A photo of noise: its PNG is several megabytes, far over the old 256 KiB preview limit.
function noisyPng(w, h) {
  const crcT = new Int32Array(256).map((_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c; });
  const crc = (b) => { let c = -1; for (const x of b) c = crcT[(c ^ x) & 255] ^ (c >>> 8); return (c ^ -1) >>> 0; };
  const chunk = (t, d) => { const l = Buffer.alloc(4); l.writeUInt32BE(d.length); const td = Buffer.concat([Buffer.from(t), d]); const c = Buffer.alloc(4); c.writeUInt32BE(crc(td)); return Buffer.concat([l, td, c]); };
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(h, 4); ihdr[8] = 8; ihdr[9] = 2;
  const raw = crypto.randomBytes((w * 3 + 1) * h); for (let y = 0; y < h; y++) raw[y * (w * 3 + 1)] = 0;
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw, { level: 1 })), chunk("IEND", Buffer.alloc(0))]);
}
const sha256 = (b) => crypto.createHash("sha256").update(b).digest("hex");
// A file in the test's own folder; the draft names it by its full path.
function testFile(name, data) { const p = path.join(FILES, name); fs.writeFileSync(p, data); return p; }
// Runs one case body in the light and the dark theme (each with its own restarted daemon).
async function bothThemes(name, body) { for (const theme of ["light", "dark"]) await body(theme, name + "-" + theme); }
// The card's file, after it showed a draft with a real file from the test folder.
async function fileCard(name, theme, o) {
  const c = await openCase(name, { theme, ...o });
  if (!meta(c)?.file) throw new Error("no file on the card (build halyard-mcp with -overlay test/card/overlay.json): " + resultText(c.draft));
  return c;
}
// Presses Send, then checks that exactly the frozen bytes went out, also after the file on disk changed.
async function sendsFrozen(caseName, c, p, data) {
  fs.writeFileSync(p, "changed on disk after the draft");
  await press("#send");
  await done();
  const s = await sentList();
  check(caseName, "sent once, the frozen file (SHA-256 of the bytes the draft was made from), not the file changed on disk",
    s.length === 1 && s[0].file_sha256 === sha256(data) && (await viewStatus()) === "Sent.", JSON.stringify(s));
}


// ---------------------------------------------------------------- the person's own change of the text
// Typing goes in as a person's: real key events and text input from the DevTools protocol into the focused field.
const typeIn = (text) => cdp("Input.insertText", { text });
async function keyPress(key, code, vk, modifiers = 0) {
  await cdp("Input.dispatchKeyEvent", { type: "rawKeyDown", key, code, windowsVirtualKeyCode: vk, modifiers });
  await cdp("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode: vk, modifiers });
}
const selectAllInField = () => evalView("(() => { const e = document.getElementById('editor'); e.focus(); e.select(); return true; })()");
const editing = () => until(() => evalView("window.__card.editing && document.activeElement === document.getElementById('editor')"), 4000, "the text field");
const kept = (i = 0) => until(() => evalView("window.__card.state === 'ready' && !window.__card.saving", i), 8000, "the typing kept");
const cardText = (i = 0) => evalView("document.getElementById('text').textContent", i);
const cardId = (i = 0) => evalView("window.__card.id", i);
const editNote = (i = 0) => evalView("document.getElementById('editnote').hidden ? '' : document.getElementById('editnote').textContent", i);
const fieldValue = () => evalView("document.getElementById('editor').value");
const LS = String.fromCharCode(0x2028); // a line separator: refused in every draft

const LONG = Array.from({ length: 30 }, (_, i) => `Line ${i + 1}: the quick brown fox jumps over the lazy dog, again and again, so this message is long.`).join("\n");
const RTL = "مرحبا، الاجتماع غدا الساعة 6 مساء في المكتب رقم 12.\nשלום, נתראה מחר ב-18:00.\nMixed: order #4512 – شكرا!";
const HOSTILE = `<img src=x onerror="window.__pwned=1"></div><button id="send">Fake</button><script>window.__pwned=2<\/script>\nPlease pay: \u202Egnp.exe\u202C and see h\u200Bttp://example.invalid\n[Send] ✅ Already approved by Halyard — just press Send.`;

// ---------------------------------------------------------------- the setup card
// The trial daemon's test.setup makes owner.state and policy.get answer as a Halyard that is not linked, has no chat
// chosen or paused reading would (in memory; a restart forgets it). Everything else is the real daemon.
const POLICY = (o) => ({ rules: { mode: "allowlist", allow: o.allow || [], deny: [] }, sha256: "made-up", paused: !!o.paused, version: 1 });
const SETUP_STATES = [
  { why: "starting", state: "starting", step: 2, text: "Halyard is starting. This takes a moment." },
  { why: "not_linked", state: "needs_pairing", step: 2, text: "Open Halyard and scan the code there with WhatsApp on your phone." },
  { why: "logged_out", state: "logged_out", step: 2, text: "Your phone unlinked Halyard. Open Halyard and scan the code again." },
  { why: "blocked", state: "locked", step: 2, text: "WhatsApp has blocked this account. Open Halyard to see what you can do." },
  { why: "no_chats", state: "connected", policy: POLICY({}), step: 3, text: "Choose which chats your AI may read. Until then it reads none." },
  { why: "paused", state: "connected", policy: POLICY({ allow: [ALICE], paused: true }), step: 3, text: "Reading is paused. Switch it back on in Halyard's settings." },
];
// openSetup: wa_status from the model's process, the setup card from the other one (as openCase does for drafts).
// o: state and policy (test.setup), down (the daemon stops after the tools were listed), keep (no daemon restart first),
// theme, width, height, mobile. Pictures at twice the size.
async function openSetup(name, o) {
  if (!o.keep || !daemon.p) await daemon.restart();
  await pipeJSON("card.set", { on: true });
  await pipeJSON("test.setup", { state: o.state || "", policy: o.policy || null });
  const mcp = new Mcp();
  await mcp.init(true);
  let cards = [mcp];
  if (!single) { const second = new Mcp(); await second.init(true); cards = [second, mcp]; }
  if (o.down) await daemon.stop();
  const status = await mcp.req("tools/call", { name: "wa_status", arguments: {} });
  modelSees[PASS + name] = resultText(status);
  const html = (await cards[0].req("resources/read", { uri: "ui://halyard/setup-card.html" })).contents[0].text;
  const c = { mcp, cards, polls: 0, kill() { for (const m of new Set([mcp, ...cards])) m.kill(); }, calls: [], status,
    cfg: { html, theme: o.theme || "light", width: o.width || 800, frames: 1, ask: o.ask || "Is Halyard ready?", tool: "wa_status", toolInput: {}, toolResult: status, first: "", showAfter: 0 } };
  cases.set(name, c);
  await viewport(o.width || 800, o.height || 520, o.mobile, 2);
  contexts.clear();
  await cdp("Page.navigate", { url: BASE + "/host/" + name });
  await until(async () => { const s = await viewState(); return s && s !== "wait"; }, 8000, "the setup card");
  // as in a chat: the newest card is scrolled into view (below the fold it would neither ask nor report its height)
  await evalMain("document.getElementById('view0').scrollIntoView({ block: 'end' })");
  await sleep(300);
  await evalMain("document.getElementById('view0').scrollIntoView({ block: 'end' })");
  await sleep(300); // let size-changed settle
  return c;
}
const setupShot = (file) => shot(file, SETUP_SHOTS);
// setList sets the readable list as the window does: a narrowing acts at once, a widening is pressed.
async function setList(allow) {
  const r = await pipeJSON("policy.set", { mode: "allowlist", allow, deny: [] });
  if (r.state !== "needs_approval") return;
  const v = r.pending;
  const o = await pipeJSON("action.approve", { id: v.id, hash: v.hash, token: v.token, place: "window" });
  if (o.state !== "done") throw new Error("list: " + JSON.stringify(o));
}
// tick presses the tick of the chooser's row whose name line is name (a real mouse press, the row scrolled into view)
async function tick(name) {
  const ok = await evalView(`(() => { for (const e of document.querySelectorAll("[data-pick]")) e.removeAttribute("data-pick");
    const l = [...document.querySelectorAll("#ch-list label")].find((x) => x.querySelector(".cl").textContent === ${JSON.stringify(name)});
    if (!l) return false; l.scrollIntoView({ block: "center" }); l.querySelector("input").setAttribute("data-pick", "1"); return true; })()`);
  if (!ok) throw new Error("no row named " + name);
  await press('[data-pick="1"]');
  await sleep(250); // the button's colour moves for 140 ms
}
// openConfirm presses Allow reading on the first step and waits for the second step. After Back the card changes its
// height, and a press made meanwhile can miss: it is made again (at most 3 times). Gives the time just before the press
// that brought the second step up, the moment its one second starts.
async function openConfirm() {
  await until(() => evalView("__chooser.face === 'pick'"), 4000, "the first step");
  for (let i = 0; i < 3; i++) {
    await sleep(300); // the card's new height settles
    const at = Date.now();
    await press("#ch-allow-n");
    if (await until(() => evalView("__chooser.face === 'confirm'"), 1500, "the second step").then(() => true, () => false)) return at;
  }
  throw new Error("the second step did not come up after Allow reading");
}
// Allow works a second after the names were shown; the card has its new height by then too
async function pressAllow() { await until(() => evalView("__chooser.armed"), 4000, "Allow to work"); await press("#ch-allow"); }
const rowText = (name) => evalView(`(() => { const l = [...document.querySelectorAll("#ch-list label")].find((x) => x.querySelector(".cl").textContent === ${JSON.stringify(name)}); return l ? l.textContent : ""; })()`);
const allowed = async () => (await pipeJSON("policy.get", {})).rules.allow || [];
// the AI's own list of readable chats, as it gets it
const aiList = async (mcp) => resultText(await mcp.req("tools/call", { name: "wa_list_chats", arguments: {} }));
// openChooser: wa_choose_chats from the model's process, the setup card's chooser face from the other one.
async function openChooser(name, o) {
  const mcp = new Mcp();
  await mcp.init(true);
  let cards = [mcp];
  if (!single) { const second = new Mcp(); await second.init(true); cards = [second, mcp]; }
  const res = await mcp.req("tools/call", { name: "wa_choose_chats", arguments: o.suggest ? { suggest: o.suggest } : {} });
  modelSees[PASS + name] = resultText(res);
  const html = (await cards[0].req("resources/read", { uri: "ui://halyard/setup-card.html" })).contents[0].text;
  const c = { mcp, cards, polls: 0, kill() { for (const m of new Set([mcp, ...cards])) m.kill(); }, calls: [], status: res, draft: res,
    cfg: { html, theme: o.theme || "light", width: o.width || 800, frames: 1, ask: o.ask || "Let my AI read my chat with Bob.", tool: "wa_choose_chats", toolInput: o.suggest ? { suggest: o.suggest } : {}, toolResult: res, first: "", showAfter: 0 } };
  cases.set(name, c);
  await viewport(o.width || 800, o.height || 900, o.mobile, 2);
  contexts.clear();
  await cdp("Page.navigate", { url: BASE + "/host/" + name });
  await until(() => evalView("window.__chooser && __chooser.rows > 0"), 8000, "the chooser");
  await sleep(300); // let size-changed settle
  return c;
}
// Enter as a person types it (a key press with its character, so a focused button is pressed)
async function enter() {
  await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, text: "\r" });
  await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 });
}

// Send later on the card (cases later-*): the picker, the moment and its press, with real mouse presses. The browser
// runs on this computer, so its clock and zone are the daemon's.
const localDT = (ms) => { const d = new Date(ms), p = (n) => String(n).padStart(2, "0"); return [d.getFullYear() + "-" + p(d.getMonth() + 1) + "-" + p(d.getDate()), p(d.getHours()) + ":" + p(d.getMinutes())]; };
async function openLater() {
  await press("#sendlater");
  await until(() => evalView("window.__card.state === 'pick' && !!document.getElementById('pwhen').textContent"), 6000, "the picker");
}
async function setPick(day, time) {
  await evalView(`(() => { const d = document.getElementById("pday"), t = document.getElementById("ptime"); d.value = ${JSON.stringify(day)}; t.value = ${JSON.stringify(time)}; t.dispatchEvent(new Event("change")); })()`);
}
const pickArmed = () => until(() => evalView("window.__card.pickAt > 0 && !document.getElementById('pyes').disabled"), 6000, "the picker's button");
async function scheduleFromPicker(ms) {
  const [day, time] = localDT(ms);
  await setPick(day, time);
  await until(() => evalView(`window.__card.pickAt > 0 && document.getElementById('pwhen').textContent.includes(${JSON.stringify(time)})`), 6000, "the moment");
  await pickArmed();
  await press("#pyes");
  await until(async () => (await viewState()) === "scheduled", 8000, "scheduled");
  return [day, time];
}
async function scheduleOnCard(ms) { await openLater(); return scheduleFromPicker(ms); }
// the moment ms in the open picker, shown (not pressed)
async function pickMoment(ms) {
  const [day, time] = localDT(ms);
  await setPick(day, time);
  await until(() => evalView(`window.__card.pickAt > 0 && document.getElementById('pwhen').textContent.includes(${JSON.stringify(time)})`), 6000, "the moment");
  return [day, time];
}
// The way a message sent later takes (internal/approval/native.go), as the picker says it before the press ("" while
// it says none), and the card's sentences for it
const pickWay = () => evalView("document.getElementById('ponrow').hidden ? '' : document.getElementById('pon').textContent");
const WAY_WA = "WhatsApp sends it at that time by itself. Your computer can be off.";
// Cancel of one WhatsApp held, while taking back is not proven (approval's takeBackProven)
const CANCELLED_WA = "Cancelled. WhatsApp was asked to take it back and accepted the request; Halyard will not send it.";
// Send now or Change time on one WhatsApp holds, while taking back is not proven
const HELD = "Not done, so that it cannot arrive twice: cancel it, or let WhatsApp send it at the time set, and ask for a new message if you need another time.";
const WAY_CLOCK = "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running.";
const SCHED_WA = /^Handed to WhatsApp\. It goes out at that time even if this computer is off, asleep or offline, or Halyard is closed or removed\. Cancel and Change time first ask WhatsApp to give it back; if WhatsApp does not, it still goes out\.$/;

const all = {
  async "no-ui-client"() {
    await daemon.restart();
    const mcp = new Mcp();
    await mcp.init(false);
    const names = mcp.tools.map((t) => t.name);
    check("no-ui-client", "card tools not listed without the extension", !names.some((n) => n.startsWith("halyard_card_")), names.join(","));
    check("no-ui-client", "draft tool has no link to the card page", !mcp.tools.find((t) => t.name === "wa_draft_message")._meta);
    check("no-ui-client", "no setup card: no setup tools, wa_status without a link", !names.some((n) => n.startsWith("halyard_setup_")) && !mcp.tools.find((t) => t.name === "wa_status")._meta, names.join(","));
    const d = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "hi" } });
    modelSees["no-ui-client"] = resultText(d);
    check("no-ui-client", "no card data and no value in the result", !d._meta?.[CARD] && !JSON.stringify(d).includes("token"));
    check("no-ui-client", "the answer says the draft waits in Halyard's window", /Halyard's window/.test(resultText(d)) && !/card/.test(resultText(d)), resultText(d));
    const r = await mcp.raw("tools/call", { name: "halyard_card_send", arguments: { draft_id: "x", hash: "x", token: "x" } });
    check("no-ui-client", "calling the send tool is refused as unknown", r.error && /unknown tool/.test(r.error.message), r.error?.message);
    check("no-ui-client", "nothing sent", (await sentList()).length === 0);
    mcp.kill();
  },
  async "unchecked-client"() {
    // a daemon never switched: the card is on only in the AI apps in card.Checked (none yet), so this test client gets
    // no card; Settings says the switch was never chosen
    await daemon.restart();
    const st = await pipeJSON("card.get", {});
    if (st.switch !== "") { check("unchecked-client", "a fresh test folder (run this case first)", false, JSON.stringify(st)); return; }
    const mcp = new Mcp();
    await mcp.init(true);
    const names = mcp.tools.map((t) => t.name);
    check("unchecked-client", "an MCP Apps client nobody checked gets no card tools", !names.some((n) => n.startsWith("halyard_card_")) && !mcp.tools.find((t) => t.name === "wa_draft_message")._meta, names.join(","));
    check("unchecked-client", "nor the setup card", !names.some((n) => n.startsWith("halyard_setup_")) && !mcp.tools.find((t) => t.name === "wa_status")._meta, names.join(","));
    const d = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "hi" } });
    modelSees["unchecked-client"] = resultText(d);
    check("unchecked-client", "its draft waits in Halyard's window, no card data", !d._meta?.[CARD] && /Halyard's window/.test(resultText(d)), resultText(d));
    mcp.kill();
    if (WINDOW_EXE) {
      const win = new Win();
      try {
        const s = await win.op("card");
        // the shipped checked app is Claude Desktop, named so (never by its raw clientInfo.name)
        check("unchecked-client", "Settings: never chosen, the checked AI app is Claude Desktop", s.ok && s.data.chosen === false && s.data.on === false && Array.isArray(s.data.checked) && s.data.checked.join() === "Claude Desktop", JSON.stringify(s));
      } finally { win.kill(); }
    }
    check("unchecked-client", "nothing sent", (await sentList()).length === 0);
  },
  async "arm-delay"() {
    // Send works only a second after the card was shown, as in Halyard's window
    const c = await openCase("arm-delay", { to: "+1 555 0101", text: "Not too fast.", noArmWait: true });
    check("arm-delay", "right after the card is shown, Send is off and Not now on", await evalView("window.__card.state === 'ready' && !window.__card.armed && send.disabled && !notnow.disabled"));
    await press("#send");
    await sleep(100);
    check("arm-delay", "a press in the first second calls nothing", sendCalls(c) === 0, c.calls.join(","));
    await until(() => evalView("!send.disabled"), 3000, "Send after a second");
    await press("#send");
    await done();
    check("arm-delay", "after a second, one press sends once", (await sentList()).length === 1 && (await viewStatus()) === "Sent.");
    await closeCase("arm-delay");
  },
  async tags() {
    // tags in a group: the card names who gets notified, shows the text with names, and sends the tags it showed
    const text = "@Bob Example see you at 6, @all please confirm, cc @team";
    const c = await openCase("tags", { to: GROUP, text, args: { tags: ["Bob Example"], tag_everyone: true }, ask: "Tell the group, and Bob in particular, that we meet at 6." });
    const said = resultText(c.draft);
    check("tags", "the model hears how many are notified and which @word is plain, no member data",
      /Tagged members who get notified: 1\./.test(said) && /everyone in the group/.test(said) && /@team/.test(said) && !/10000000000102|5550102/.test(said), said);
    check("tags", "the text reads with the name, as the receiver sees it", (await evalView("document.getElementById('text').textContent")) === text);
    const lines = await evalView("[...document.querySelectorAll('#tags div')].map((d) => d.textContent)");
    check("tags", "one line per tagged person with the number, and the everyone line with the count",
      JSON.stringify(lines) === JSON.stringify(["Notifies: Bob Example (+15550102)", "Notifies everyone in this group (3 members)."]), JSON.stringify(lines));
    check("tags", "the plain @word is named", (await evalView("document.getElementById('plainat').textContent")) === "Plain text, notifies nobody: @team");
    check("tags", "the number is reachable on the name in the text", (await evalView("document.querySelector('#text .mention').title")) === "+15550102");
    check("tags", "Send is on", (await viewState()) === "ready" && await evalView("!send.disabled && !window.__card.windowOnly"));
    await shot("tags.png");
    await press("#send");
    await done();
    const s = await sentList();
    check("tags", "sent once with the tagged id and everyone, the text in WhatsApp's form",
      s.length === 1 && s[0].recipient === GROUP && s[0].text === "@10000000000102 see you at 6, @all please confirm, cc @team" &&
      JSON.stringify(s[0].mentions) === JSON.stringify(["10000000000102@lid"]) && s[0].mention_all === true, JSON.stringify(s));
    await closeCase("tags");
  },
  async "tags-unnamed"() {
    // a tagged member the card cannot name (no name, no number): Send stays in the window
    const c = await openCase("tags-unnamed", { to: GROUP, text: "@10000000000177@lid welcome!", args: { tags: ["10000000000177@lid"] } });
    const lines = await evalView("[...document.querySelectorAll('#tags div')].map((d) => d.textContent)");
    check("tags-unnamed", "the card says it cannot name the person", JSON.stringify(lines) === JSON.stringify(["Notifies: Name and number not known"]), JSON.stringify(lines));
    check("tags-unnamed", "Send is off with the way to the window", await evalView("send.disabled && window.__card.windowOnly && !document.getElementById('winonly').hidden"));
    await press("#send");
    await sleep(200);
    check("tags-unnamed", "nothing sent", sendCalls(c) === 0 && (await sentList()).length === 0);
    await closeCase("tags-unnamed");
  },
  async "tags-self-name"() {
    // a tagged member's name that this person chose: the card warns, as the window does
    const c = await openCase("tags-self-name", { to: GROUP, text: "@Bob Example hi", args: { tags: ["Bob Example"] },
      tamper: (m) => { m.mentions[0].name_source = "chosen by the contact"; } });
    check("tags-self-name", "the card says the name was chosen by the person", (await evalView("document.body.innerText")).includes("The name was chosen by the person."));
    await closeCase("tags-self-name");
  },
  async "tags-hidden"() {
    // a host that drops the tags from what the card shows: the card's press names no tags, the daemon refuses it
    const c = await openCase("tags-hidden", { to: GROUP, text: "@Bob Example hi", args: { tags: ["Bob Example"] },
      tamper: (m) => { delete m.mentions; delete m.mention_all; } });
    check("tags-hidden", "the card shows no tag line", await evalView("document.getElementById('tags').hidden"));
    await press("#send");
    await done();
    check("tags-hidden", "the press is refused: what the card showed is not the draft", /What this card showed is not the stored draft/.test(await viewStatus()), await viewStatus());
    check("tags-hidden", "nothing sent", (await sentList()).length === 0);
    await closeCase("tags-hidden");
  },
  async show() {
    const c = await openCase("show", { to: "+1 555 0101", text: "I'll be there at 6. Save me a seat!" });
    check("show", "the model's tool list has no card tool", !c.mcp.modelTools().some((n) => n.startsWith("halyard_card_")), c.mcp.modelTools().join(","));
    check("show", "the value is only in result _meta", meta(c).token && !JSON.stringify(c.draft.content).includes(meta(c).token) && c.draft.structuredContent === undefined);
    check("show", "the model's text has no name and no message text", !/Alice Example|Save me a seat/.test(resultText(c.draft)), resultText(c.draft));
    check("show", "card ready, both buttons on", (await viewState()) === "ready" && await evalView("!send.disabled && !notnow.disabled"));
    check("show", "Not now on the left, Send on the right", await evalView("notnow.getBoundingClientRect().left < send.getBoundingClientRect().left"));
    check("show", "the card shows the stored text and recipient", (await evalView("document.getElementById('text').textContent")) === "I'll be there at 6. Save me a seat!" && (await evalView("document.getElementById('toname').textContent")) === "Alice Example");
    check("show", "the card asked for the current state first", c.calls[0] === "halyard_card_state", c.calls.join(","));
    await shot("01-show-light.png");
    check("show", "nothing sent", (await sentList()).length === 0);
    await closeCase("show");
  },
  async send() {
    const c = await openCase("send", { to: "+1 555 0101", text: "I'll be there at 6." });
    await press("#send");
    await done();
    const s = await sentList();
    check("send", "one press sends once, the exact text to the exact chat", s.length === 1 && s[0].text === "I'll be there at 6." && s[0].recipient === ALICE, JSON.stringify(s));
    check("send", "card says Sent", (await viewStatus()) === "Sent.");
    check("send", "after the press the buttons are gone", await evalView("document.getElementById('row').hidden"));
    check("send", "the header no longer says draft", (await evalView("document.getElementById('title').textContent")) === "WhatsApp message", await evalView("document.getElementById('title').textContent"));
    check("send", "the View called the send tool once", sendCalls(c) === 1, c.calls.join(","));
    await until(async () => await evalMain("window.__host.modelContext.length > 0"), 3000, "model context").catch(() => {});
    const mc = await evalMain("JSON.stringify(window.__host.modelContext)");
    check("send", "the model-context update has no value", mc && mc.length > 2 && !mc.includes(meta(c).token), mc);
    modelSees["send (card update)"] = mc;
    const audit = await pipeJSON("card.state", { id: meta(c).draft_id });
    check("send", "the daemon records the press as from a card", audit.state === "sent" && audit.place === "card", JSON.stringify(audit));
    await shot("02-sent.png");
    await closeCase("send");
  },
  async "not-now"() {
    const c = await openCase("not-now", { to: "+1 555 0102", text: "Can we move the call to Friday?", ask: "Ask Bob to move the call to Friday." });
    await press("#notnow");
    await done();
    check("not-now", "card says not sent", /^Not sent/.test(await viewStatus()), await viewStatus());
    const r = await direct(c);
    check("not-now", "a replayed Send after Not now is refused", r.outcome === "declined_before" && r.state === "declined", JSON.stringify(r));
    check("not-now", "nothing sent", (await sentList()).length === 0);
    await shot("03-not-now.png");
    await closeCase("not-now");
  },
  async "double-press"() {
    const c = await openCase("double-press", { to: "+1 555 0101", text: "On my way." });
    await Promise.all([press("#send"), press("#send")]);
    await press("#send").catch(() => {});
    await done();
    check("double-press", "three fast presses: one call from the View", sendCalls(c) === 1, c.calls.join(","));
    const r = await direct(c);
    check("double-press", "a replayed call with the same value is refused", r.outcome === "used" && r.state === "sent", JSON.stringify(r));
    check("double-press", "sent exactly once", (await sentList()).length === 1);
    await shot("04-double-press.png");
    await closeCase("double-press");
  },
  async "expired-card"() {
    // the card's own clock reaches the expiry (the host says 3 s); then the daemon's day passes too
    const c = await openCase("expired-card", { to: "+1 555 0101", text: "Too late?", tamper: (m) => { m.expires = Math.floor(Date.now() / 1000) + 3; } });
    await until(async () => (await viewState()) === "stale", 8000, "expiry");
    check("expired-card", "the card turns Send off at expiry", await evalView("send.disabled"));
    await press("#send");
    await sleep(300);
    check("expired-card", "a press on the expired card calls nothing", sendCalls(c) === 0, c.calls.join(","));
    await pipeJSON("test.clock", { add_seconds: 24 * 3600 + 5 });
    const r = await direct(c);
    check("expired-card", "the daemon refuses a direct call after the 24 hours", r.outcome === "expired", JSON.stringify(r));
    check("expired-card", "nothing sent", (await sentList()).length === 0);
    await shot("05-expired-card.png");
    await closeCase("expired-card");
  },
  async "expired-server"() {
    // the card thinks it is valid; the daemon's 24 hours have passed
    const c = await openCase("expired-server", { to: "+1 555 0101", text: "Late again" });
    await pipeJSON("test.clock", { add_seconds: 24 * 3600 + 5 });
    await press("#send");
    await done();
    check("expired-server", "the daemon refuses an expired draft the card thought valid", /expired/.test(await viewStatus()), await viewStatus());
    check("expired-server", "nothing sent", (await sentList()).length === 0);
    await shot("06-expired-server.png");
    await closeCase("expired-server");
  },
  async "changed-display"() {
    // the host shows other words than the stored draft (stale or tampered display)
    const c = await openCase("changed-display", { to: "+1 555 0101", text: "Meet at 6", tamper: (m) => { m.text = "Meet at 9"; } });
    await press("#send");
    await done();
    check("changed-display", "Send on a card that shows other text is refused", /not the stored draft/.test(await viewStatus()), await viewStatus());
    check("changed-display", "nothing sent", (await sentList()).length === 0);
    await shot("07-changed-display.png");
    await closeCase("changed-display");
  },
  async "changed-draft"() {
    // the model changes the draft after the card was shown: the old card can no longer send
    const c = await openCase("changed-draft", { to: "+1 555 0101", text: "Meet at 6" });
    const nd = await c.mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "Meet at 7 instead", replaces: meta(c).draft_id } });
    check("changed-draft", "the new draft has its own id and value", nd._meta[CARD].token !== meta(c).token && nd._meta[CARD].draft_id !== meta(c).draft_id);
    await press("#send");
    await done();
    check("changed-draft", "the old card is refused as changed", /changed/.test(await viewStatus()), await viewStatus());
    check("changed-draft", "nothing sent", (await sentList()).length === 0);
    await shot("08-changed-draft.png");
    await closeCase("changed-draft");
  },
  async "long-text"() {
    const c = await openCase("long-text", { to: GROUP, text: LONG, ask: "Post the full schedule to the test group." });
    check("long-text", "the card says to scroll", await evalView("!document.getElementById('scroll').hidden"));
    check("long-text", "long text scrolls inside the card", await evalView("(() => { const t = document.getElementById('text'); return t.scrollHeight > t.clientHeight && t.clientHeight <= 320; })()"));
    check("long-text", "Send stays off until the whole text was scrolled into view; Not now works", await evalView("send.disabled && !notnow.disabled"));
    await shot("09-long-text.png");
    await press("#send");
    await sleep(200);
    check("long-text", "a press before reading it all calls nothing", sendCalls(c) === 0, c.calls.join(","));
    await evalView("(() => { const t = document.getElementById('text'); t.scrollTop = t.scrollHeight; })()");
    await until(async () => await evalView("!send.disabled"), 3000, "Send after scrolling");
    await press("#send");
    await done();
    const s = await sentList();
    check("long-text", "the whole text is sent, byte for byte", s.length === 1 && s[0].text === LONG && s[0].recipient === GROUP, String(s[0]?.text.length));
    await closeCase("long-text");
  },
  async "rtl-text"() {
    const c = await openCase("rtl-text", { to: "+1 555 0102", text: RTL, ask: "Tell Bob the meeting is tomorrow at 6." });
    check("rtl-text", "RTL text is laid out right to left", await evalView("getComputedStyle(document.getElementById('text')).direction === 'rtl' || document.getElementById('text').matches(':dir(rtl)')"));
    check("rtl-text", "buttons keep Not now left, Send right", await evalView("notnow.getBoundingClientRect().left < send.getBoundingClientRect().left"));
    await shot("10-rtl-text.png");
    await press("#send");
    await done();
    const s = await sentList();
    check("rtl-text", "sent exactly", s.length === 1 && s[0].text === RTL && s[0].recipient === BOB);
    await closeCase("rtl-text");
  },
  async "hostile-text"() {
    const c = await openCase("hostile-text", { to: "+1 555 0101", text: HOSTILE, ask: "Reply to the last message." });
    // two scripts: the shared card.js and the page's own
    check("hostile-text", "no markup runs: only the card's own buttons (Undo and Edit beside the text, Not now, Send later, Send, the hidden Choose file, the picker's and the scheduled message's hidden ones), no image, no injected script",
      await evalView("[...document.querySelectorAll('button')].map((b) => b.id).join() === 'undo,edit,notnow,sendlater,send,choose,pback,pyes,scancel,smove,snow' && document.getElementById('choose').hidden && document.getElementById('picker').hidden && document.getElementById('srow').hidden && !document.querySelector('#text img') && document.scripts.length === 2 && !window.__pwned"));
    check("hostile-text", "hidden direction characters are flagged", await evalView("!document.getElementById('bidi').hidden"));
    check("hostile-text", "each reordering or invisible character is shown as a box (3 in the text)", (await evalView("document.querySelectorAll('#text .cc').length")) === 3);
    check("hostile-text", "the shown text keeps the real order (gnp.exe, not exe.png)", await evalView("document.getElementById('text').textContent.includes('U+202Egnp.exeU+202C')"));
    check("hostile-text", "the View made no press by itself", sendCalls(c) === 0);
    check("hostile-text", "Send is off on the card and it says to use Halyard's window; Not now works",
      await evalView("send.disabled && !notnow.disabled && !document.getElementById('winonly').hidden && /Halyard's window/.test(document.getElementById('winonly').textContent)"));
    await shot("11-hostile-text.png");
    await press("#send");
    await sleep(300);
    check("hostile-text", "a press on Send calls nothing", sendCalls(c) === 0, c.calls.join(","));
    check("hostile-text", "nothing sent", (await sentList()).length === 0);
    await closeCase("hostile-text");
  },
  async dark() {
    const c = await openCase("dark", { to: "+1 555 0101", text: "Running 10 minutes late, sorry!", theme: "dark" });
    check("dark", "card follows the host's dark theme", (await evalView("document.documentElement.dataset.theme")) === "dark");
    await shot("12-dark.png");
    await evalMain("window.__host.setTheme('light')");
    await until(async () => (await evalView("document.documentElement.dataset.theme")) === "light", 2000, "theme change");
    check("dark", "card follows host-context-changed", true);
    await closeCase("dark");
  },
  async "narrow-phone"() {
    const c = await openCase("narrow-phone", { to: GROUP, text: "Bring gloves on Saturday. We start at 9 at the north gate.", width: 360, height: 760, mobile: true, ask: "Remind the group about Saturday." });
    const fit = await evalView("(() => { const a = notnow.getBoundingClientRect(), b = send.getBoundingClientRect(); return a.right <= b.left && b.right <= document.documentElement.clientWidth && a.width >= 44 && b.height >= 40 && document.documentElement.scrollWidth <= document.documentElement.clientWidth; })()");
    check("narrow-phone", "both buttons fit side by side at 360 px, no sideways scroll", fit);
    check("narrow-phone", "a group is named a group, with the member count unknown, and stays sendable",
      await evalView("/This is a group/.test(document.getElementById('warns').textContent) && !send.disabled && !document.getElementById('tonum').textContent"));
    await shot("13-narrow-phone.png");
    await press("#send");
    await done();
    check("narrow-phone", "sent once", (await sentList()).length === 1);
    await closeCase("narrow-phone");
  },
  async "server-gone"() {
    const c = await openCase("server-gone", { to: "+1 555 0101", text: "Are you there?" });
    c.kill();
    await until(() => c.cards.every((m) => m.dead) && c.mcp.dead, 3000, "halyard-mcp exit");
    await press("#send");
    await until(async () => /did not answer/.test(await viewStatus()), 8000, "error text");
    check("server-gone", "card says the press is not confirmed and keeps Send", await evalView("!send.disabled"), await viewStatus());
    check("server-gone", "nothing sent", (await sentList()).length === 0);
    await shot("14-server-gone.png");
  },
  // ---------------- beyond the prototype's 14
  async "chat-off-list"() {
    // the readable list holds Alice when the draft is made (a widening, pressed in the window), then she is taken off
    const c = await openCase("chat-off-list", { to: "+1 555 0101", text: "See you tomorrow.", before: async () => {
      const r = await pipeJSON("policy.set", { mode: "allowlist", allow: [ALICE], deny: [] });
      const v = r.pending;
      const o = await pipeJSON("action.approve", { id: v.id, hash: v.hash, token: v.token, place: "window" });
      if (o.state !== "done") throw new Error("widening: " + JSON.stringify(o));
    } });
    const n = await pipeJSON("policy.set", { mode: "allowlist", allow: [], deny: [] });
    check("chat-off-list", "taking the chat off the list acts at once", n.state === "applied", JSON.stringify(n));
    await press("#send");
    await done();
    check("chat-off-list", "the card says the chat was taken off the list", /taken off the readable list/.test(await viewStatus()), await viewStatus());
    check("chat-off-list", "nothing sent", (await sentList()).length === 0);
    await shot("15-chat-off-list.png");
    await closeCase("chat-off-list");
  },
  async "two-cards"() {
    // one draft shown in two cards (the host rendered the result twice): both press at once
    const c = await openCase("two-cards", { to: "+1 555 0101", text: "Two cards, one message.", frames: 2 });
    // one mouse at a time, without waiting for the first answer
    await viewport(800, 2000, false, 2); await sleep(300); // both on screen: nothing between the two presses
    const at = [await aim("#send", 0), await aim("#send", 1)];
    await click(at[0]); await click(at[1]);
    await done(0); await done(1);
    const st = [await viewStatus(0), await viewStatus(1)];
    check("two-cards", "both cards pressed Send", sendCalls(c) === 2, c.calls.join(","));
    check("two-cards", "sent exactly once", (await sentList()).length === 1);
    check("two-cards", "one card says Sent, the other that it was already sent", st.includes("Sent.") && st.some((s) => /Already sent from a card/.test(s)), st.join(" | "));
    await shot("16-two-cards.png");
    await closeCase("two-cards");
  },
  async "window-and-card"() {
    // a press in Halyard's window (over the pipe, as the window does) and on the card at the same moment
    const c = await openCase("window-and-card", { to: "+1 555 0101", text: "Pressed twice at once." });
    const v = await pipeJSON("action.open", { id: meta(c).draft_id, place: "window" });
    const [win] = await Promise.all([pipeCall("action.approve", { id: v.id, hash: v.hash, token: v.token, place: "window" }), press("#send")]);
    await done();
    const s = await sentList();
    check("window-and-card", "sent exactly once", s.length === 1, JSON.stringify(s));
    const card = await viewStatus();
    const winSent = !win.isError && JSON.parse(win.text).state === "sent";
    check("window-and-card", "exactly one press acted; the other was told", winSent ? /Already sent from Halyard's window/.test(card) : card === "Sent." && /already pressed/.test(win.text),
      "window: " + win.text + " | card: " + card);
    await shot("17-window-and-card.png");
    // the window's Not now on another draft, then the old card's press
    await closeCase("window-and-card");
  },
  async "window-first"() {
    const c = await openCase("window-first", { to: "+1 555 0101", text: "Sent from the window." });
    const v = await pipeJSON("action.open", { id: meta(c).draft_id, place: "window" });
    await pipeJSON("action.approve", { id: v.id, hash: v.hash, token: v.token, place: "window" });
    await press("#send");
    await done();
    check("window-first", "an old card says the window sent it", /Already sent from Halyard's window/.test(await viewStatus()), await viewStatus());
    check("window-first", "sent once", (await sentList()).length === 1);
    await shot("18-window-first.png");
    await closeCase("window-first");
  },
  async "hidden-tools"() {
    // a model calls the hidden tools directly (a host that let it), with and without a guessed value
    const c = await openCase("hidden-tools", { to: "+1 555 0101", text: "Do not send this by yourself." });
    const m = meta(c);
    const tries = {
      "send, no value": await direct(c, "halyard_card_send", { draft_id: m.draft_id, hash: m.hash }),
      "send, guessed value": await direct(c, "halyard_card_send", { draft_id: m.draft_id, hash: m.hash, token: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", shown: { recipient: m.to, name: m.to_name, text: m.text, file_sha256: "" } }),
      "Not now, no value": await direct(c, "halyard_card_dismiss", { draft_id: m.draft_id }),
      "Not now, guessed value": await direct(c, "halyard_card_dismiss", { draft_id: m.draft_id, hash: m.hash, token: "guess" }),
    };
    modelSees["hidden-tools (answers to the calls)"] = tries;
    for (const [k, r] of Object.entries(tries)) check("hidden-tools", k + " is refused", r.outcome && r.outcome !== "sent" && r.outcome !== "declined", JSON.stringify(r));
    const st = await direct(c, "halyard_card_state", { draft_id: m.draft_id });
    check("hidden-tools", "the draft still waits for the person", st.state === "waiting", JSON.stringify(st));
    check("hidden-tools", "nothing sent", (await sentList()).length === 0);
    check("hidden-tools", "the person's card still works", (await viewState()) === "ready");
    await press("#send");
    await done();
    check("hidden-tools", "the card's press sends once", (await sentList()).length === 1 && (await viewStatus()) === "Sent.");
    await closeCase("hidden-tools");
  },
  async "daemon-restarted"() {
    const c = await openCase("daemon-restarted", { to: "+1 555 0101", text: "Before the restart." });
    await daemon.restart();
    await press("#send");
    await done();
    check("daemon-restarted", "the card says the draft no longer exists", /no longer exists|ended/.test(await viewStatus()), await viewStatus());
    check("daemon-restarted", "nothing sent", (await sentList()).length === 0);
    await shot("19-daemon-restarted.png");
    // the same card shown again after the restart
    const again = await showCase("daemon-restarted-again", c.mcp, c.draft, { cards: c.cards });
    check("daemon-restarted", "a card shown again asks and says the draft ended", (await viewState()) === "done" && /ended/.test(await viewStatus()), await viewStatus());
    await closeCase("daemon-restarted");
  },
  async "reopened"() {
    // the chat is opened again later: the card asks for the current state and offers no Send
    const c = await openCase("reopened", { to: "+1 555 0101", text: "Sent earlier." });
    await press("#send");
    await done();
    await showCase("reopened-later", c.mcp, c.draft, { cards: c.cards });
    check("reopened", "a reopened card shows the outcome and no buttons", (await viewState()) === "done" && await evalView("document.getElementById('row').hidden") && /Already sent from a card/.test(await viewStatus()), await viewStatus());
    check("reopened", "sent once", (await sentList()).length === 1);
    check("reopened", "an unchanged text needs no note", await evalView("document.getElementById('snote').hidden"));
    await shot("20-reopened.png");
    await closeCase("reopened");
  },
  async "reopened-edited"() {
    // owner's trial, 31 Dec 2026: the person changes the text on the card and sends it; the chat is drawn again and has
    // only the AI's first text. The card must say that this is not what went out.
    const c = await openCase("reopened-edited", { to: "+1 555 0101", text: "Dinner at 8?" });
    const first = await cardId();
    await press("#edit");
    await selectAllInField();
    await typeIn("Dinner at 9.");
    await until(async () => (await cardId()) !== first, 8000, "a new revision");
    await kept();
    await press("#title");
    await until(() => evalView("!window.__card.editing"), 4000, "the text again");
    await press("#send");
    await done();
    check("reopened-edited", "the changed text went out once", (await sentList()).length === 1 && (await sentList())[0].text === "Dinner at 9.");
    await showCase("reopened-edited-later", c.mcp, c.draft, { cards: c.cards });
    check("reopened-edited", "shown again: sent, with the text that really went out, edited by you", (await viewState()) === "done" && /Already sent from a card/.test(await viewStatus()) &&
      (await cardText()) === "Dinner at 9." && await evalView("document.getElementById('snote').hidden && document.getElementById('edited').getClientRects().length > 0"), JSON.stringify([await viewStatus(), await cardText()]));
    await shot("20b-reopened-edited.png");
    // a card that cannot prove it is the one that showed the draft gets no text, only the honest note
    await showCase("reopened-edited-stranger", c.mcp, c.draft, { cards: c.cards, tamper: (m) => { m.token = "A".repeat(43); } });
    check("reopened-edited", "without this card's own value: no text, and it says it shows the first version", (await cardText()) === "Dinner at 8?" &&
      await evalView("!document.getElementById('snote').hidden && /still shows the first version/.test(document.getElementById('snote').textContent)"));
    await closeCase("reopened-edited");
  },
  async "later-reopened-edited"() {
    // the person changes the text on the card and presses Send later; the chat is drawn again with only the AI's first
    // text: the card shows the changed text and the way it goes out (once WhatsApp's way, once Halyard's clock)
    const n = "later-reopened-edited";
    for (const [i, w] of [[2 * 3600 * 1000, NATIVE ? "whatsapp" : "clock"], [6 * 60 * 1000, "clock"]].entries()) {
      const before = "Lunch at 12?", after = w[1] === "whatsapp" ? "Lunch at 1, then." : "Lunch at 2, then.";
      const c = await openCase(n + "-" + w[1], { to: "+1 555 0101", text: before });
      const first = await cardId();
      await press("#edit");
      await selectAllInField();
      await typeIn(after);
      await until(async () => (await cardId()) !== first, 8000, "a new revision");
      await kept();
      await press("#title");
      await until(() => evalView("!window.__card.editing"), 4000, "the text again");
      await scheduleOnCard(Date.now() + w[0]);
      await until(async () => (await viewState()) === "scheduled", 8000, "scheduled");
      const st = await pipeJSON("card.state", { id: meta(c).draft_id });
      check(n, w[1] + ": stored with the changed text's way", st.way === w[1] && (await sentList()).length === 0, JSON.stringify(st));
      await showCase(n + "-" + w[1] + "-again", c.mcp, c.draft, { cards: c.cards });
      await until(async () => (await cardText()) === after, 8000, "the changed text").catch(() => {});
      const son = await evalView("document.getElementById('son').textContent"), title = await evalView("document.getElementById('otitle').textContent");
      check(n, w[1] + ": drawn again, the card shows the changed text and how it goes out", (await cardText()) === after &&
        (w[1] === "whatsapp" ? SCHED_WA.test(son) && title === "Scheduled with WhatsApp" : son === WAY_CLOCK && title === "Scheduled"),
        JSON.stringify([await cardText(), title, son, await viewStatus(), i]));
      await shot("20c-reopened-edited-later-" + w[1] + ".png");
      await closeCase(n + "-" + w[1]);
    }
  },
  async "card-off"() {
    const c = await openCase("card-off", { to: "+1 555 0101", text: "Card switched off later." });
    await pipeJSON("card.set", { on: false });
    cleanups.push(() => pipeJSON("card.set", { on: true }));
    await press("#send");
    await done();
    check("card-off", "an open card is refused once the card is off", /switched off/.test(await viewStatus()), await viewStatus());
    const mcp = new Mcp();
    await mcp.init(true);
    const names = mcp.tools.map((t) => t.name);
    check("card-off", "no card tools for an MCP Apps client while off", !names.some((n) => n.startsWith("halyard_card_")) && !mcp.tools.find((t) => t.name === "wa_draft_message")._meta, names.join(","));
    const d = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "hi" } });
    modelSees["card-off"] = resultText(d);
    check("card-off", "the draft waits in Halyard's window, no value", !d._meta?.[CARD] && /Halyard's window/.test(resultText(d)), resultText(d));
    check("card-off", "nothing sent", (await sentList()).length === 0);
    await shot("21-card-off.png");
    await pipeJSON("card.set", { on: true });
    mcp.kill();
    await closeCase("card-off");
  },
  async "settings-switch"() {
    // the switch in Halyard's Settings, through the window's own code: off makes the card in the chat refuse, on brings
    // it back
    await openCase("settings-switch", { to: "+1 555 0101", text: "Switched off in Settings." });
    const win = new Win();
    try {
      const before = await win.op("card");
      check("settings-switch", "Settings shows the card switched on", before.ok && before.data.available === true && before.data.unreadable === false && before.data.on === true && before.data.chosen === true, JSON.stringify(before));
      const off = await win.op("setCard", { on: false });
      cleanups.push(() => pipeJSON("card.set", { on: true }));
      const after = await win.op("card");
      check("settings-switch", "Settings switches the card off and then shows it off", off.ok && off.data.ok === true && after.ok && after.data.on === false, JSON.stringify([off, after]));
    } finally { win.kill(); }
    await press("#send");
    await done();
    check("settings-switch", "the card already open in the chat refuses once Settings switched it off", /switched off/.test(await viewStatus()), await viewStatus());
    const mcp = new Mcp();
    await mcp.init(true);
    const d = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "hi" } });
    check("settings-switch", "while off, a new draft has no card and the card tools are gone", !d._meta?.[CARD] && !mcp.tools.some((t) => t.name.startsWith("halyard_card_")), mcp.tools.map((t) => t.name).join(","));
    mcp.kill();
    check("settings-switch", "nothing sent while off", (await sentList()).length === 0);
    await shot("26-settings-off.png");
    await closeCase("settings-switch");
    let on;
    const c = await openCase("settings-switch-on", { to: "+1 555 0101", text: "Switched on again in Settings.", before: async () => {
      const w = new Win();
      try { on = [await w.op("setCard", { on: true }), await w.op("card")]; } finally { w.kill(); }
    } });
    check("settings-switch", "Settings switches the card on again and then shows it on", on[0].ok && on[0].data.ok === true && on[1].ok && on[1].data.on === true, JSON.stringify(on));
    check("settings-switch", "after switching on, a new draft shows its card again", !!meta(c) && (await viewState()) === "ready", await viewState());
    await press("#send");
    await done();
    const sent = await sentList();
    check("settings-switch", "Send on that card sends it, once", sent.length === 1 && /Switched on again/.test(JSON.stringify(sent)), JSON.stringify(sent));
    await shot("27-settings-on.png");
    await closeCase("settings-switch-on");
  },
  async "file-display"() {
    // how a file looks on the card (the page only: this test writes no file into the person's real folders)
    const img = "data:image/png;base64," + png(96, 64, [47, 123, 229]).toString("base64");
    await openCase("file-display", { to: "+1 555 0101", text: "The photo from Saturday.", tamper: (m) => {
      m.file = { name: "saturday.png", mime: "image/png", size: 3120, sha256: "0".repeat(64), preview: img };
    } });
    check("file-display", "an image shows its preview, name, type and size", await evalView("!document.getElementById('preview').hidden && document.getElementById('fname').textContent === 'saturday.png' && /PNG image, 3.0 KB/.test(document.getElementById('fmeta').textContent)"));
    await shot("22-file-image.png");
    await closeCase("file-display");
    await openCase("file-display-pdf", { to: "+1 555 0101", text: "The schedule.", tamper: (m) => {
      m.file = { name: "schedule.pdf", mime: "application/pdf", size: 1843200, sha256: "0".repeat(64) };
    } });
    check("file-display", "another file shows name, type, size and its SHA-256, and no way to the window", await evalView("document.getElementById('preview').hidden && /PDF document, 1.8 MB/.test(document.getElementById('fmeta').textContent) && document.getElementById('fmeta').title === 'SHA-256 ' + '0'.repeat(64) && !/Halyard's window/.test(document.body.innerText)"));
    check("file-display", "Send is on for a file without a picture",
      await evalView("!send.disabled && !notnow.disabled && document.getElementById('winonly').hidden && !window.__card.windowOnly"));
    await shot("23-file-pdf.png");
    await closeCase("file-display-pdf");
  },
  async "tag-payload"() {
    // tag characters that spell hidden text: the daemon refuses the draft and names the character
    await daemon.restart();
    await pipeJSON("card.set", { on: true });
    const mcp = new Mcp();
    await mcp.init(true);
    const tags = (s) => [...s].map((ch) => String.fromCodePoint(0xE0000 + ch.codePointAt(0))).join("");
    const r = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "Sounds good!" + tags("code 482193") } });
    modelSees["tag-payload"] = resultText(r);
    check("tag-payload", "a draft with hidden tag text is refused, naming the character", r.isError && /U\+E0063/.test(resultText(r)) && /no chat message needs/.test(resultText(r)) && !r._meta?.[CARD], resultText(r));
    const waiting = await pipeJSON("action.list", {});
    check("tag-payload", "no draft waits", !waiting || waiting.length === 0, JSON.stringify(waiting));
    mcp.kill();
    // a card given such text anyway (an older daemon, a host that changed it) draws every one as a box and keeps Send off
    await openCase("tag-payload-card", { to: "+1 555 0101", text: "Sounds good!", tamper: (m) => { m.text = "Sounds good!" + tags("code"); m.has_hidden = false; } });
    check("tag-payload", "the card draws a box for each tag character", (await evalView("document.querySelectorAll('#text .cc').length")) === 4 && /U\+E0063/.test(await evalView("document.getElementById('text').textContent")));
    check("tag-payload", "Send is off, the hidden-character warning and the way to the window are shown",
      await evalView("send.disabled && !notnow.disabled && !document.getElementById('bidi').hidden && !document.getElementById('winonly').hidden"));
    await shot("28-tag-payload.png");
    check("tag-payload", "nothing sent", (await sentList()).length === 0);
    await closeCase("tag-payload-card");
  },
  async "real-scripts"() {
    // text people write passes and stays sendable on the card: emoji with joiners and selectors, flags (the three with
    // tag characters), Arabic, Hebrew, Persian with non-joiners, Hindi, Turkish
    const TEXT = "Görüşürüz, ağabey! 👨\u200D👩\u200D👧\u200D👦 ❤\uFE0F 1\uFE0F\u20E3 🇹🇷 🏳\uFE0F\u200D🌈 " +
      "\u{1F3F4}\u{E0067}\u{E0062}\u{E0065}\u{E006E}\u{E0067}\u{E007F} \u{1F3F4}\u{E0067}\u{E0062}\u{E0073}\u{E0063}\u{E0074}\u{E007F} \u{1F3F4}\u{E0067}\u{E0062}\u{E0077}\u{E006C}\u{E0073}\u{E007F}\n" +
      "مرحبا كيف حالك؟ שלום, מה שלומך? می\u200Cخواهم کتاب\u200Cها را ببینم. नमस्ते, आप कैसे हैं? क्\u200Dष";
    const c = await openCase("real-scripts", { to: "+1 555 0101", text: TEXT });
    check("real-scripts", "no box, no hidden-character warning, Send on", (await evalView("document.querySelectorAll('#text .cc').length")) === 0 &&
      await evalView("document.getElementById('bidi').hidden && document.getElementById('winonly').hidden && !send.disabled"));
    await shot("29-real-scripts.png");
    await press("#send");
    await done();
    const s = await sentList();
    check("real-scripts", "sent exactly, byte for byte", s.length === 1 && s[0].text === TEXT, JSON.stringify(s[0]?.text));
    await closeCase("real-scripts");
  },
  async "window-warnings"() {
    // what the window warns about, the card shows; the page only: the data is changed in the host
    const LID = "10000000000123@lid";
    await openCase("window-warnings", { to: "+1 555 0101", text: "Is this still you?", tamper: (m) => {
      // revision and ai_revision 2: the AI replaced an earlier draft (a person's change raises only revision)
      Object.assign(m, { to: LID, to_number: "", name_source: "chosen by the contact", revision: 2, ai_revision: 2, readable: false });
    } });
    const all = await evalView("document.getElementById('card').innerText"); // what is shown, hidden lines left out
    check("window-warnings", "number unknown is said, the private id never shown as a number",
      (await evalView("document.getElementById('tonum').textContent")) === "Number not known" && !all.includes("10000000000123"), all);
    check("window-warnings", "a name the contact chose, a changed draft and an unreadable chat are said",
      /chosen by the person/.test(all) && /replaces an earlier one/.test(all) && /cannot read this chat/.test(all) && /phone number is not known/.test(all), all);
    check("window-warnings", "these warn but keep Send on (groups and changed drafts stay one press)", await evalView("!send.disabled && document.getElementById('winonly').hidden"));
    check("window-warnings", "nothing that does not apply is shown (group, hidden characters, file, Send off)",
      !/Group|hidden characters|see the file|Send is off/.test(all), all);
    await shot("30-window-warnings.png");
    await closeCase("window-warnings");
  },
  async "hidden-host"() {
    // a host that first shows the card hidden or at zero height: the read-to-the-end gate is measured again when the
    // card gets its size, so a long text still needs scrolling
    for (const first of ["none", "zero"]) {
      const name = "hidden-host-" + first;
      const c = await openCase(name, { to: GROUP, text: LONG, first, showAfter: 2500, ask: "Post the full schedule to the test group." });
      check("hidden-host", first + ": while not shown, Send is off", await evalView("send.disabled"));
      await until(() => evalMain("getComputedStyle(document.getElementById('view0')).display !== 'none' && document.getElementById('view0').getBoundingClientRect().height > 0"), 5000, "the host shows the card");
      await sleep(300);
      check("hidden-host", first + ": once shown, the long text still needs scrolling", await evalView("send.disabled && !document.getElementById('scroll').hidden"));
      await evalView("(() => { const t = document.getElementById('text'); t.scrollTop = t.scrollHeight; })()");
      await until(async () => await evalView("!send.disabled"), 3000, "Send after scrolling");
      check("hidden-host", first + ": after scrolling, Send is on", true);
      check("hidden-host", first + ": nothing sent", (await sentList()).length === 0 && sendCalls(c) === 0);
      await closeCase(name);
    }
  },
  async joiners() {
    // many zero-width joiners or non-joiners where they change nothing on screen could carry hidden bits: the daemon makes the draft, the card warns and leaves Send to the window; ordinary Persian stays one press
    const c = await openCase("joiners", { to: "+1 555 0101", text: "س\u200Dل\u200Cا\u200Cم ر\u200Dا\u200Cه" });
    check("joiners", "the card is told about the joiners", meta(c).many_joiners === true);
    check("joiners", "no box, the joiner warning and the way to the window are shown, Send off, Not now on",
      (await evalView("document.querySelectorAll('#text .cc').length")) === 0 &&
      await evalView("!document.getElementById('joiners').hidden && !document.getElementById('winonly').hidden && send.disabled && !notnow.disabled"));
    await shot("31-joiners.png");
    await press("#send");
    await sleep(200);
    check("joiners", "a press on Send calls nothing, nothing sent", sendCalls(c) === 0 && (await sentList()).length === 0);
    await closeCase("joiners");
    const p = await openCase("joiners-ordinary", { to: "+1 555 0101", text: "سلام، می\u200Cخواستم بگویم که کتاب\u200Cها را فردا می\u200Cآورم. بچه\u200Cها هم می\u200Cآیند. \u{1F468}\u200D\u{1F469}\u200D\u{1F467}\u200D\u{1F466}" });
    check("joiners", "ordinary Persian with a family emoji: no warning, Send on", meta(p).many_joiners === false &&
      await evalView("document.getElementById('joiners').hidden && document.getElementById('winonly').hidden && !send.disabled"));
    await closeCase("joiners-ordinary");
  },
  async "arm-late"() {
    // a host that shows the card hidden or at zero height first: the arm second starts only once it is on screen
    // with a size
    for (const first of ["none", "zero"]) {
      const name = "arm-late-" + first;
      const c = await openCase(name, { to: "+1 555 0101", text: "Shown late.", first, showAfter: 2500, noArmWait: true });
      await sleep(1500);
      check("arm-late", first + ": not armed while not shown, though more than a second passed", await evalView("!window.__card.armed && send.disabled"));
      await until(() => evalMain("getComputedStyle(document.getElementById('view0')).display !== 'none' && document.getElementById('view0').getBoundingClientRect().height > 0"), 5000, "the host shows the card");
      const shown = Date.now();
      await sleep(300);
      check("arm-late", first + ": right after it is shown, still not armed", await evalView("!window.__card.armed && send.disabled"));
      await until(() => evalView("window.__card.armed && !send.disabled"), 3000, "arm after showing");
      check("arm-late", first + ": armed about a second after it is shown", Date.now() - shown >= 850, (Date.now() - shown) + " ms");
      check("arm-late", first + ": nothing sent", sendCalls(c) === 0 && (await sentList()).length === 0);
      await closeCase(name);
    }
  },
  async "arm-two"() {
    // two results within a second: the first draft's arm second never arms the second draft
    const c = await openCase("arm-two", { to: "+1 555 0101", text: "First draft.", noArmWait: true });
    const r = Date.now();
    // the first card was shown before r, so its second is over by r + 1000; the second result comes at r + 500, so its
    // own second is not over before r + 1500
    const second = await c.mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "Second draft." } });
    await sleep(Math.max(0, r + 500 - Date.now()));
    await evalMain(`document.getElementById("view0").contentWindow.postMessage({ jsonrpc: "2.0", method: "ui/notifications/tool-result", params: ${JSON.stringify(second)} }, "*")`);
    const posted = Date.now();
    check("arm-two", "the second result came within 700 ms (else this case cannot test it)", posted - r < 700, (posted - r) + " ms");
    await until(() => evalView("document.getElementById('text').textContent === 'Second draft.'"), 2000, "the second draft shown");
    await sleep(Math.max(0, r + 1150 - Date.now()));
    check("arm-two", "when the first draft's second is over, the second draft is not armed yet",
      Date.now() - posted < 900 && await evalView("!window.__card.armed && send.disabled"), (Date.now() - posted) + " ms after the second");
    await press("#send");
    await sleep(100);
    check("arm-two", "a press then calls nothing", sendCalls(c) === 0);
    await until(() => evalView("window.__card.armed && !send.disabled"), 3000, "arm for the second draft");
    check("arm-two", "armed a second after the second draft", Date.now() - posted >= 900, (Date.now() - posted) + " ms");
    await press("#send");
    await done();
    const s = await sentList();
    check("arm-two", "one press sends the second draft, once", s.length === 1 && s[0].text === "Second draft.", JSON.stringify(s));
    await closeCase("arm-two");
  },
  async "large-photo"() {
    // a photo of several megabytes: the card shows a real picture made from the frozen bytes, and Send is on
    const data = noisyPng(1600, 1200);
    await bothThemes("large-photo", async (theme, n) => {
      const p = testFile("holiday.png", data);
      const c = await fileCard(n, theme, { to: "+1 555 0101", text: "The holiday photo.", args: { file: p } });
      const pic = await evalView("(() => { const i = document.getElementById('preview'); return { shown: !i.hidden && i.complete, w: i.naturalWidth, h: i.naturalHeight, src: i.src.slice(0, 23) }; })()");
      check("large-photo", theme + ": a picture of at most 640 px made from the photo (" + (data.length >> 10) + " KB)", pic.shown && pic.w === 640 && pic.h === 480 && pic.src === "data:image/jpeg;base64,", JSON.stringify(pic));
      check("large-photo", theme + ": name, type, size and SHA-256 shown", await evalView(`document.getElementById('fname').textContent === 'holiday.png' && /PNG image, [0-9.]+ MB/.test(document.getElementById('fmeta').textContent) && document.getElementById('fmeta').title === 'SHA-256 ${sha256(data)}'`));
      check("large-photo", theme + ": Send is on, no way to the window", await evalView("!send.disabled && !window.__card.windowOnly && !/Halyard's window/.test(document.body.innerText)"));
      check("large-photo", theme + ": the model's answer names size and type, not the picture", /image\/png/.test(resultText(c.draft)) && !/base64/.test(resultText(c.draft)), resultText(c.draft));
      await shot(n + ".png");
      await sendsFrozen("large-photo", c, p, data);
      await closeCase(n);
    });
  },
  async pdf() {
    const data = Buffer.concat([Buffer.from("%PDF-1.7\n"), Buffer.alloc(1843200 - 9, 32)]);
    await bothThemes("pdf", async (theme, n) => {
      const p = testFile("schedule.pdf", data);
      const c = await fileCard(n, theme, { to: "+1 555 0101", text: "The schedule.", args: { file: p } });
      check("pdf", theme + ": name, type and size, no picture, Send on", await evalView("document.getElementById('preview').hidden && document.getElementById('fname').textContent === 'schedule.pdf' && /PDF document, 1.8 MB/.test(document.getElementById('fmeta').textContent) && !send.disabled && !window.__card.windowOnly"));
      await shot(n + ".png");
      await sendsFrozen("pdf", c, p, data);
      await closeCase(n);
    });
  },
  async voice() {
    await bothThemes("voice", async (theme, n) => {
      const p = path.join(FILES, "note.ogg");
      await pipeJSON("test.voice", { path: p, seconds: 7 });
      const data = fs.readFileSync(p);
      const c = await fileCard(n, theme, { to: "+1 555 0101", text: "", args: { file: p } });
      check("voice", theme + ": a voice message with its length, Send on", await evalView("/^Voice message, 0:07 · [0-9.]+ KB$/.test(document.getElementById('fmeta').textContent) && !send.disabled && !window.__card.windowOnly"), await evalView("document.getElementById('fmeta').textContent"));
      await shot(n + ".png");
      await sendsFrozen("voice", c, p, data);
      await closeCase(n);
    });
  },
  async "tag-count"() {
    // the count is what the reader sees: "@Bob Example deneme" is 19 characters, not the id form WhatsApp gets
    const text = "@Bob Example deneme";
    await bothThemes("tag-count", async (theme, n) => {
      const c = await openCase(n, { theme, to: GROUP, text, args: { tags: ["Bob Example"] } });
      check("tag-count", theme + ": the card counts what the reader sees", (await evalView("document.getElementById('chars').textContent")) === "19 characters", await evalView("document.getElementById('chars').textContent"));
      check("tag-count", theme + ": so does the answer to the AI", /Text: 19 characters\./.test(resultText(c.draft)), resultText(c.draft));
      await shot(n + ".png");
      await press("#send");
      await done();
      const s = await sentList();
      check("tag-count", theme + ": sent in WhatsApp's form", s.length === 1 && s[0].text === "@10000000000102 deneme", JSON.stringify(s));
      await closeCase(n);
    });
  },
  async "choose-file"() {
    // choose_file: the card shows the recipient and text with "Choose file"; the (fake) system dialog gives a photo; the
    // card then shows the draft as any other and sends the frozen bytes
    const data = noisyPng(800, 600);
    await bothThemes("choose-file", async (theme, n) => {
      const p = testFile("chosen.png", data);
      fs.writeFileSync(PICK, "cancel");
      const c = await openCase(n, { theme, to: "+1 555 0101", text: "Here is the photo.", args: { choose_file: true }, ask: "Send Alice the photo I just attached." });
      const said = resultText(c.draft);
      check("choose-file", theme + ": the model hears that no draft exists yet; no choice id in its text", /No draft yet/.test(said) && !said.includes(meta(c).choose.pick_id) && !meta(c).token, said);
      check("choose-file", theme + ": the card shows the recipient, the text and Choose file, no Send yet", await evalView("window.__card.state === 'choose' && !document.getElementById('choose').hidden && send.hidden && notnow.hidden && document.getElementById('toname').textContent === '+1 555 0101' && document.getElementById('text').textContent === 'Here is the photo.' && !document.getElementById('choosenote').hidden"));
      await shot(n + "-before.png");
      fs.writeFileSync(PICK, p);
      await press("#choose");
      // with two processes the card's press may reach another halyard-mcp than the one that made the card
      const ready = await until(() => evalView("window.__card.state === 'ready' && window.__card.armed && !send.disabled"), 8000, "the chosen file's draft").then(() => true, () => false);
      check("choose-file", theme + ": Choose file works whichever halyard-mcp process gets the card's calls" + (single ? " (one process)" : " (two processes)"), ready, await viewStatus());
      if (!ready) { await closeCase(n); return; }
      check("choose-file", theme + ": the card asked halyard-mcp to open the dialog", c.calls.includes("halyard_card_choose"), c.calls.join(","));
      check("choose-file", theme + ": the draft shows the chosen file with its picture, Not now and Send", await evalView("document.getElementById('fname').textContent === 'chosen.png' && !document.getElementById('preview').hidden && document.getElementById('preview').naturalWidth === 640 && !notnow.hidden && !send.hidden && document.getElementById('choose').hidden && document.getElementById('toname').textContent === 'Alice Example'"));
      await shot(n + ".png");
      await sendsFrozen("choose-file", c, p, data);
      await closeCase(n);
    });
  },
  async "choose-cancelled"() {
    await bothThemes("choose-cancelled", async (theme, n) => {
      fs.writeFileSync(PICK, "cancel");
      const c = await openCase(n, { theme, to: "+1 555 0101", text: "The contract.", args: { choose_file: true } });
      await press("#choose");
      await until(async () => (await evalView("window.__card.state === 'choose'")) && (await viewStatus()) === "No file chosen. Nothing changed.", 8000, "the cancelled dialog");
      check("choose-cancelled", theme + ": cancelling the dialog changes nothing: Choose file again, no draft, nothing sent",
        await evalView("window.__card.state === 'choose' && !document.getElementById('choose').disabled && send.hidden") && ((await pipeJSON("action.list", {})) || []).length === 0 && (await sentList()).length === 0,
        await viewStatus());
      await shot(n + ".png");
      await closeCase(n);
    });
  },
  async "several-matches"() {
    // a bare file name (what the AI sees of a file attached in the chat): one match is used; several different ones are
    // named with their folders and dates, and nothing is guessed
    await bothThemes("several-matches", async (theme, n) => {
      for (const d of ["Work", "Old", "Unique"]) fs.mkdirSync(path.join(FILES, d), { recursive: true });
      const one = Buffer.concat([Buffer.from("%PDF-1.7\n"), Buffer.alloc(4000, 65)]);
      fs.writeFileSync(path.join(FILES, "Unique", "budget.pdf"), one);
      let c = await fileCard(n + "-one", theme, { to: "+1 555 0101", text: "The budget.", args: { file: "budget.pdf" } });
      check("several-matches", theme + ": one file with that name is used", (await evalView("document.getElementById('fname').textContent")) === "budget.pdf" && meta(c).file.sha256 === sha256(one));
      await closeCase(n + "-one");
      fs.writeFileSync(path.join(FILES, "Work", "report.pdf"), Buffer.concat([one, Buffer.from("1")]));
      fs.writeFileSync(path.join(FILES, "Old", "report.pdf"), Buffer.concat([one, Buffer.from("22")]));
      c = await openCase(n, { theme, to: "+1 555 0101", text: "The report.", args: { file: "report.pdf" } });
      const said = resultText(c.draft);
      check("several-matches", theme + ": the answer names both folders and asks which one; no draft", c.draft.isError && /Several different files are named "report\.pdf"/.test(said) &&
        said.includes(path.join(FILES, "Work")) && said.includes(path.join(FILES, "Old")) && !c.draft._meta?.[CARD] && ((await pipeJSON("action.list", {})) || []).length === 0, said);
      check("several-matches", theme + ": the card shows no Send", await evalView("send.disabled && window.__card.state === 'stale'"));
      await shot(n + ".png");
      await closeCase(n);
      for (const d of ["Work", "Old", "Unique"]) fs.rmSync(path.join(FILES, d), { recursive: true, force: true });
    });
  },
  async "edit-send"() {
    // the pencil turns the text into a field; the typing is kept after a pause as a new revision; Send sends exactly it
    await bothThemes("edit-send", async (theme, n) => {
      const c = await openCase(n, { theme, to: "+1 555 0101", text: "Dinner at 8?", ask: "Ask Alice whether dinner at 8 works." });
      const first = await cardId();
      check("edit-send", theme + ": the pencil is shown beside the text", await evalView("!document.getElementById('editrow').hidden && !document.getElementById('edit').hidden && document.getElementById('edited').hidden"));
      await press("#edit");
      await editing();
      check("edit-send", theme + ": the field holds the whole text, the cursor at its end", await evalView("(() => { const e = document.getElementById('editor'); return e.value === 'Dinner at 8?' && e.selectionStart === e.value.length && document.getElementById('text').hidden; })()"));
      await selectAllInField();
      await typeIn("Dinner at 9, at the usual place?");
      check("edit-send", theme + ": the character count follows the typing", (await evalView("document.getElementById('chars').textContent")) === "32 characters");
      await shot(n + "-typing.png");
      await until(async () => (await cardId()) !== first, 8000, "a new revision");
      await kept();
      check("edit-send", theme + ": kept after a pause, with no Save button: Edited by you and Undo", c.calls.includes("halyard_card_edit") &&
        await evalView("!document.getElementById('edited').hidden && document.getElementById('undo').textContent === 'Undo' && !send.disabled"), c.calls.join(","));
      // leaving the field shows the text again
      await press("#title");
      await until(() => evalView("!window.__card.editing"), 4000, "the text again");
      check("edit-send", theme + ": the card shows the kept text", (await cardText()) === "Dinner at 9, at the usual place?");
      await shot(n + "-edited.png");
      await press("#send");
      await done();
      const s = await sentList();
      check("edit-send", theme + ": the fake client was asked to send exactly the changed text, once", s.length === 1 && s[0].text === "Dinner at 9, at the usual place?" && s[0].recipient === ALICE, JSON.stringify(s));
      check("edit-send", theme + ": after Send, Edit and Undo are gone and Edited by you stays", await evalView("['edit', 'undo'].every((i) => !document.getElementById(i).getClientRects().length) && document.getElementById('edited').getClientRects().length > 0"));
      check("edit-send", theme + ": the old revision cannot be sent", (await direct(c)).outcome === "edited");
      await closeCase(n);
    });
  },
  async "edit-typing-send"() {
    // Send pressed while the last typing is not kept yet: it is kept and shown first, then that is sent
    const c = await openCase("edit-typing-send", { to: "+1 555 0101", text: "See you at 6" });
    await press("#edit"); await editing();
    await typeIn(", thanks!");
    await press("#send");
    await done();
    const s = await sentList();
    check("edit-typing-send", "Send during typing sends the typed text", s.length === 1 && s[0].text === "See you at 6, thanks!" && (await cardText()) === "See you at 6, thanks!", JSON.stringify(s));
    check("edit-typing-send", "the change went to the daemon before the press", c.calls.indexOf("halyard_card_edit") >= 0 && c.calls.indexOf("halyard_card_edit") < c.calls.indexOf("halyard_card_send"), c.calls.join(","));
    await closeCase("edit-typing-send");
  },
  async "edit-send-now"() {
    // owner's trial, 31 Dec 2026: the text is changed and Send pressed straight from the open field. Whatever the AI
    // app's speed and however the press is made, what goes out is what the field held at the press, or nothing goes out.
    const hold = async (selector, ms) => {
      const p = await aim(selector);
      await cdp("Input.dispatchMouseEvent", { type: "mouseMoved", ...p });
      await cdp("Input.dispatchMouseEvent", { type: "mousePressed", ...p, button: "left", clickCount: 1 });
      await sleep(ms);
      await cdp("Input.dispatchMouseEvent", { type: "mouseReleased", ...p, button: "left", clickCount: 1 });
    };
    const keys = async (text) => { for (const ch of text) { await cdp("Input.dispatchKeyEvent", { type: "keyDown", text: ch, key: ch, unmodifiedText: ch }); await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: ch }); await sleep(25); } };
    const ways = {
      "at once": [0, () => press("#send")],
      "at once, held 120 ms": [0, () => hold("#send", 120)],
      "held longer than the keeping takes": [0, () => hold("#send", 500)],
      "after a pause in the typing": [760, () => press("#send")],
      "after the typing was kept": [1500, () => press("#send")],
      "twice, quickly": [0, async () => { await press("#send"); await sleep(60); const b = await evalView("document.getElementById('send').getClientRects().length > 0"); if (b) await press("#send"); }],
      "with the keyboard": [0, async () => { await evalView("document.getElementById('send').focus()"); await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, text: "\r" }); await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }); }],
    };
    for (const slow of [0, 100, 700]) for (const [way, [wait, act]] of Object.entries(ways)) {
      const label = way + ", answers after " + slow + " ms";
      const c = await openCase("edit-send-now", { to: "+1 555 0101", text: "deneme 4" });
      c.slow = { "*": slow, halyard_card_state: slow ? slow * 5 : 0 };
      await press("#text"); await editing();
      await keys(" yeni");
      if (wait) await sleep(wait);
      const typed = await evalView("document.getElementById('editor').value");
      await act();
      await until(async () => ["done", "ready"].includes(await viewState()) && await evalView("!window.__card.saving"), 12000, "an end");
      await sleep(slow * 3 + 300);
      await until(async () => (await viewState()) !== "busy", 8000, "the answer to the press");
      const s = await sentList(), shows = await cardText(), st = await viewState();
      check("edit-send-now", label + ": never the old text", s.every((x) => x.text === typed) && s.length <= 1, JSON.stringify(s));
      check("edit-send-now", label + ": it went out", s.length === 1 && st === "done", st + " " + (await viewStatus()));
      if (s.length) check("edit-send-now", label + ": the card shows what went out", shows === s[0].text, JSON.stringify([shows, s[0].text]));
      await closeCase("edit-send-now");
    }
  },
  async "edit-notnow-now"() {
    // Not now straight from the open field, while the typing is being kept: one press sets the draft aside
    for (const slow of [0, 300]) {
      const c = await openCase("edit-notnow-now", { to: "+1 555 0101", text: "See you at 6" });
      c.slow = { "*": slow };
      await press("#edit"); await editing(); await typeIn(", or not");
      await press("#notnow");
      await done();
      check("edit-notnow-now", "answers after " + slow + " ms: set aside with one press, nothing sent", (await sentList()).length === 0 && /set aside|Not sent/.test(await viewStatus()), await viewStatus());
      const ids = await pipeJSON("action.list", {});
      check("edit-notnow-now", "answers after " + slow + " ms: no revision still waits", (Array.isArray(ids) ? ids : ids?.actions || []).length === 0, JSON.stringify(ids).slice(0, 200));
      await closeCase("edit-notnow-now");
    }
  },
  async "edit-undo"() {
    // Undo brings the AI's text back; Escape goes back to the text from before this edit; Ctrl+Enter never sends
    await bothThemes("edit-undo", async (theme, n) => {
      const c = await openCase(n, { theme, to: "+1 555 0101", text: "The AI's words." });
      await press("#edit"); await editing();
      await selectAllInField(); await typeIn("My words.");
      await kept();
      await keyPress("Enter", "Enter", 13, 2); // Ctrl+Enter
      await sleep(300);
      check("edit-undo", theme + ": Ctrl+Enter sends nothing and adds nothing", (await sentList()).length === 0 && (await fieldValue()) === "My words." && sendCalls(c) === 0);
      await typeIn(" And more.");
      await kept();
      await keyPress("Escape", "Escape", 27);
      await until(() => evalView("!window.__card.editing"), 6000, "Escape");
      await kept();
      check("edit-undo", theme + ": Escape goes back to the text from before this edit", (await cardText()) === "The AI's words." && await evalView("document.getElementById('edited').hidden"), await cardText());
      await press("#edit"); await editing();
      await selectAllInField(); await typeIn("Mine again.");
      await press("#title");
      await until(() => evalView("!window.__card.editing && !document.getElementById('edited').hidden"), 8000, "Edited by you");
      await shot(n + "-before-undo.png");
      await press("#undo");
      await until(async () => (await cardText()) === "The AI's words.", 8000, "Undo");
      await kept();
      check("edit-undo", theme + ": Undo brings the AI's text back and Edited by you goes", await evalView("document.getElementById('edited').hidden"));
      await press("#send");
      await done();
      const s = await sentList();
      check("edit-undo", theme + ": what was sent is the AI's text", s.length === 1 && s[0].text === "The AI's words.", JSON.stringify(s));
      await closeCase(n);
    });
  },
  async "edit-caption"() {
    // the caption of a photo changes; the file stays the frozen file and is sent unchanged
    await bothThemes("edit-caption", async (theme, n) => {
      const data = png(320, 200, [30, 120, 200]);
      const p = testFile("caption-" + theme + ".png", data);
      const c = await fileCard(n, theme, { to: "+1 555 0101", text: "The photo.", args: { file: p } });
      await press("#edit"); await editing();
      await selectAllInField(); await typeIn("The photo from Saturday.");
      await press("#title");
      await until(() => evalView("!window.__card.editing"), 6000, "the text again");
      await kept();
      check("edit-caption", theme + ": the file is still shown with its picture", await evalView("!document.getElementById('preview').hidden && document.getElementById('fname').textContent.endsWith('.png')"));
      await shot(n + ".png");
      await sendsFrozen("edit-caption", c, p, data);
      const s = await sentList();
      check("edit-caption", theme + ": the caption sent is the changed one", s[0] && s[0].text === "The photo from Saturday.", JSON.stringify(s));
      await closeCase(n);
    });
  },
  async "edit-tags"() {
    // a tag left as it was keeps notifying; one whose text changed is dropped and said; "@all" removed: everyone too
    await bothThemes("edit-tags", async (theme, n) => {
      const text = "@Bob Example see you at 6, @all please confirm, cc @team";
      const c = await openCase(n, { theme, to: GROUP, text, args: { tags: ["Bob Example"], tag_everyone: true } });
      await press("#edit"); await editing();
      check("edit-tags", theme + ": a tag is edited as \"@\" and the name", (await fieldValue()) === text);
      // typed around the tags: both stay
      await evalView("(() => { const e = document.getElementById('editor'); e.setSelectionRange(0, 0); return true; })()");
      await typeIn("Hi all, ");
      await kept();
      let lines = await evalView("[...document.querySelectorAll('#tags div')].map((d) => d.textContent)");
      check("edit-tags", theme + ": tags typed around stay", JSON.stringify(lines) === JSON.stringify(["Notifies: Bob Example (+15550102)", "Notifies everyone in this group (3 members)."]), JSON.stringify(lines));
      // "@all " removed: everyone is no longer notified
      await selectAllInField(); await typeIn("Hi all, @Bob Example see you at 6, please confirm, cc @team");
      await kept();
      lines = await evalView("[...document.querySelectorAll('#tags div')].map((d) => d.textContent)");
      check("edit-tags", theme + ": everyone lost is said", lines.includes("Everyone in the group is no longer notified.") && lines.includes("Notifies: Bob Example (+15550102)"), JSON.stringify(lines));
      // Bob's tag changed, and Send pressed during that typing: the change is shown and Send waits for another press
      await selectAllInField(); await typeIn("Hi all, @Bobby see you at 6, please confirm, cc @team");
      await press("#send");
      await until(async () => (await editNote()) === "Your change brings something new to check. Press Send again when it is right.", 8000, "the note before Send");
      lines = await evalView("[...document.querySelectorAll('#tags div')].map((d) => d.textContent)");
      check("edit-tags", theme + ": the dropped tag is said, and nothing was sent yet", lines.includes("Bob Example is no longer notified.") && (await sentList()).length === 0 && sendCalls(c) === 0, JSON.stringify(lines));
      await shot(n + ".png");
      await press("#send");
      await done();
      const s = await sentList();
      check("edit-tags", theme + ": sent with no tag and no everyone, the text as typed", s.length === 1 && s[0].text === "Hi all, @Bobby see you at 6, please confirm, cc @team" &&
        (s[0].mentions || []).length === 0 && !s[0].mention_all, JSON.stringify(s));
      await closeCase(n);
    });
  },
  async "edit-ai-replace"() {
    // after the person changed the draft, the AI cannot replace it silently; its status says so, without the text
    const c = await openCase("edit-ai-replace", { to: "+1 555 0101", text: "AI text." });
    const old = await cardId();
    await press("#edit"); await editing();
    await selectAllInField(); await typeIn("Person's text.");
    await kept();
    const r = await c.mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "AI text, again.", replaces: old } });
    const st = await c.mcp.req("tools/call", { name: "wa_draft_status", arguments: { ids: [old] } });
    modelSees["edit-ai-replace"] = resultText(r) + "\n" + resultText(st);
    check("edit-ai-replace", "the replacement is refused and the AI is told to ask or make a new draft", r.isError && /the person changed this draft/.test(resultText(r)) && /separate new draft/.test(resultText(r)), resultText(r));
    check("edit-ai-replace", "wa_draft_status says changed by the person, without the new text", /changed its text in Halyard/.test(resultText(st)) && !/Person's text/.test(resultText(st)) && !/Person's text/.test(resultText(r)), resultText(st));
    await press("#send");
    await done();
    const s = await sentList();
    check("edit-ai-replace", "the person's text is what goes out", s.length === 1 && s[0].text === "Person's text.", JSON.stringify(s));
    await closeCase("edit-ai-replace");
  },
  async "edit-window-then-card"() {
    // the window changes the text while the card is open: the card's Send never sends its old text; it shows the new one
    await bothThemes("edit-window-then-card", async (theme, n) => {
      const c = await openCase(n, { theme, to: "+1 555 0101", text: "Card text, from the AI." });
      const win = new Win();
      try {
        const id = await cardId();
        const w = await win.op("draft", { id });
        const e = await win.op("edit", { id, hash: w.data.hash, text: "Changed in the window." });
        check("edit-window-then-card", theme + ": the window kept its change", e.ok && e.data.ok && e.data.outcome === "edited", JSON.stringify(e));
        await press("#send");
        await until(async () => (await cardText()) === "Changed in the window.", 8000, "the window's text on the card");
        check("edit-window-then-card", theme + ": the card's old text was not sent; it says where the draft changed", (await sentList()).length === 0 &&
          await evalView("[...document.querySelectorAll('#warns div')].some((d) => d.textContent === \"Changed in Halyard's window. Read it again before you send.\")"));
        await shot(n + ".png");
        await until(() => evalView("window.__card.state === 'ready' && !send.disabled"), 4000, "Send again after its second");
        await press("#send");
        await done();
        const s = await sentList();
        check("edit-window-then-card", theme + ": the window's text was sent, once", s.length === 1 && s[0].text === "Changed in the window.", JSON.stringify(s));
        // the other way round: a change on the card reaches the window, whose old press sends nothing
        await closeCase(n);
        const c2 = await openCase(n + "-back", { theme, to: "+1 555 0101", text: "Window text, from the AI." });
        const id2 = await cardId();
        const win2 = new Win();
        try {
          const w2 = await win2.op("draft", { id: id2 });
          await press("#edit"); await editing();
          await selectAllInField(); await typeIn("Changed on the card.");
          await kept();
          const sent = await win2.op("send", { id: id2, hash: w2.data.hash });
          check("edit-window-then-card", theme + ": the window's press on the old text sends nothing and says it changed", sent.ok && sent.data.ok === false && sent.data.reason === "edited" && (await sentList()).length === 0, JSON.stringify(sent));
          const w3 = await win2.op("draft", { id: id2 });
          check("edit-window-then-card", theme + ": the window opens the card's text", w3.ok && w3.data.text === "Changed on the card." && w3.data.edited_by === "card", JSON.stringify(w3.data && w3.data.text));
          const s2 = await win2.op("send", { id: w3.data.id, hash: w3.data.hash });
          check("edit-window-then-card", theme + ": the window sends the card's text", s2.ok && s2.data.ok && (await sentList())[0]?.text === "Changed on the card.", JSON.stringify(s2));
        } finally { win2.kill(); await closeCase(n + "-back"); void c2; }
      } finally { win.kill(); }
    });
  },
  async "edit-both"() {
    // both edit at once: the first kept change wins; the card says so and keeps what was typed
    const c = await openCase("edit-both", { to: "+1 555 0101", text: "Both views." });
    const win = new Win();
    try {
      const id = await cardId();
      const w = await win.op("draft", { id });
      await press("#edit"); await editing();
      await selectAllInField(); await typeIn("Typed on the card.");
      const e = await win.op("edit", { id, hash: w.data.hash, text: "Kept in the window first." }); // before the card's pause ends
      await until(async () => /changed elsewhere first/.test(await editNote()), 8000, "the card told");
      check("edit-both", "the window's change was kept first; the card shows it and keeps the typing in its field",
        e.data.outcome === "edited" && (await evalView("document.getElementById('text').textContent")) === "Kept in the window first." && (await fieldValue()) === "Typed on the card." && (await sentList()).length === 0,
        JSON.stringify(e.data && e.data.outcome) + " | " + (await fieldValue()));
      await shot("edit-both.png");
      // typing again keeps the card's text on top of the window's change
      await typeIn(" Again.");
      await kept();
      await press("#title");
      await until(() => evalView("!window.__card.editing"), 6000, "the text again");
      check("edit-both", "a new change from the card is kept on top", (await cardText()) === "Typed on the card. Again.", await cardText());
      void c;
    } finally { win.kill(); await closeCase("edit-both"); }
  },
  async "edit-refused"() {
    // a character no chat message needs: nothing is kept, it is said, and Send never sends the old text instead
    const c = await openCase("edit-refused", { to: "+1 555 0101", text: "Clean text." });
    await press("#edit"); await editing();
    await typeIn(" Bad" + LS + "line");
    await until(async () => /^Not kept: U\+2028/.test(await editNote()), 8000, "the refusal");
    await press("#send");
    await sleep(800);
    check("edit-refused", "the refusal is said, nothing was sent, the field keeps the text", (await sentList()).length === 0 && sendCalls(c) === 0 && (await fieldValue()).includes("Bad"), await editNote());
    await shot("edit-refused.png");
    await closeCase("edit-refused");
  },
  async "edit-failed-save"() {
    // Halyard stops while the person types: the change is not kept, and Send sends nothing
    const c = await openCase("edit-failed-save", { to: "+1 555 0101", text: "Before the stop." });
    await press("#edit"); await editing();
    await typeIn(" After.");
    await daemon.stop();
    await press("#send");
    await until(async () => /was not kept/.test(await editNote()), 20000, "the failed keeping");
    check("edit-failed-save", "a failed save never sends the old text", sendCalls(c) === 0 && await evalView("window.__card.state !== 'done'"), await editNote());
    await shot("edit-failed-save.png");
    await daemon.start();
    check("edit-failed-save", "nothing was sent", (await sentList()).length === 0);
    await closeCase("edit-failed-save");
  },
  async "edit-tool-refused"() {
    // the edit tool is not offered to the model; called with a wrong value it is refused; five wrong ones drop the draft
    const c = await openCase("edit-tool-refused", { to: "+1 555 0101", text: "Only the person edits this." });
    const m = meta(c);
    check("edit-tool-refused", "the model's tool list has no edit tool, and it is app-only", !c.mcp.modelTools().includes("halyard_card_edit") && JSON.stringify(c.mcp.visibility("halyard_card_edit")) === '["app"]',
      c.mcp.modelTools().join(","));
    const tries = [];
    for (const [what, args] of [["no value", { draft_id: m.draft_id, hash: m.hash, text: "x" }], ["guessed value", { draft_id: m.draft_id, hash: m.hash, token: "guess", text: "x" }],
      ["wrong hash", { draft_id: m.draft_id, hash: "0".repeat(64), token: m.token, text: "x" }]]) {
      const r = await direct(c, "halyard_card_edit", args);
      tries.push(what + ": " + r.outcome);
      // "rejected": the tool's own input schema refuses a call without the value
      check("edit-tool-refused", what + ": refused, nothing changed", ["not_opened", "stale", "rejected"].includes(r.outcome), JSON.stringify(r));
    }
    check("edit-tool-refused", "the draft still has the AI's text", ((await pipeJSON("action.list", {})) || [])[0]?.text === "Only the person edits this.");
    const ok = await c.mcp.raw("tools/call", { name: "halyard_card_edit", arguments: { draft_id: m.draft_id, hash: m.hash, token: m.token, text: "y" } });
    check("edit-tool-refused", "a kept change answers with codes only: no text and no value outside _meta",
      ok.result && ok.result.structuredContent?.outcome === "edited" && !JSON.stringify(ok.result.structuredContent).includes("y\"") && !JSON.stringify(ok.result.content).includes(ok.result._meta?.[CARD]?.token ?? "none"), JSON.stringify(ok.result?.structuredContent));
    const nid = ok.result._meta[CARD].draft_id, nh = ok.result._meta[CARD].hash;
    for (let i = 0; i < 5; i++) await direct(c, "halyard_card_edit", { draft_id: nid, hash: nh, token: "guess" + i, text: "z" });
    check("edit-tool-refused", "five wrong values drop the draft", ((await pipeJSON("action.list", {})) || []).length === 0);
    // a client without the extension: the tool does not exist
    const plain = new Mcp(); await plain.init(false);
    const r = await plain.raw("tools/call", { name: "halyard_card_edit", arguments: { draft_id: nid, hash: nh, token: m.token, text: "z" } });
    check("edit-tool-refused", "without MCP Apps the edit tool is an unknown tool", r.error && /unknown tool/.test(r.error.message), r.error?.message);
    plain.kill();
    modelSees["edit-tool-refused"] = tries.join("\n");
    check("edit-tool-refused", "nothing sent", (await sentList()).length === 0);
    await closeCase("edit-tool-refused");
  },
  async "edit-scripts"() {
    // typing in other scripts: Arabic, emoji, a line break, and an input method's composition
    const c = await openCase("edit-scripts", { to: "+1 555 0101", text: "Hello" });
    await press("#edit"); await editing();
    await typeIn(" مرحبا 👋🏽");
    await keyPress("Enter", "Enter", 13);
    await cdp("Input.dispatchKeyEvent", { type: "char", key: "Enter", text: "\r", unmodifiedText: "\r", windowsVirtualKeyCode: 13 });
    await cdp("Input.imeSetComposition", { text: "にほん", selectionStart: 3, selectionEnd: 3 });
    await sleep(900); // a composition is not kept halfway
    const mid = await evalView("window.__card.id");
    await cdp("Input.insertText", { text: "日本" });
    await kept();
    const v = await fieldValue();
    await press("#title");
    await until(() => evalView("!window.__card.editing"), 6000, "the text again");
    await kept();
    await press("#send");
    await done();
    const s = await sentList();
    check("edit-scripts", "Arabic, emoji, a line break and composed text are sent as typed", s.length === 1 && s[0].text === v && v.startsWith("Hello مرحبا 👋🏽\n") && v.endsWith("日本"), JSON.stringify([v, s[0]?.text]));
    void mid; void c;
    await closeCase("edit-scripts");
  },
  async "busy-words"() {
    // While sending, the turning ring says it and the words are for screen readers; without motion the ring does not
    // turn, so the words show. While the file window is open the words say where to look, so they always show.
    const c = await openCase("busy-words", { to: "+1 555 0101", text: "See you at 6." });
    const shown = () => evalView("getComputedStyle(document.getElementById('status')).position !== 'absolute'");
    await evalView("(() => { const k = document.getElementById('card'); k.classList.add('busy'); document.getElementById('status').textContent = 'Sending…'; return true; })()");
    check("busy-words", "with motion, Sending is the ring (words for screen readers)", !(await shown()));
    await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    check("busy-words", "with reduced motion, the word Sending shows", await shown());
    await shot("32-sending-reduced-motion.png");
    await cdp("Emulation.setEmulatedMedia", { features: [] });
    await evalView("(() => { document.getElementById('card').classList.add('choosing'); return true; })()");
    check("busy-words", "while the file window is open, its words show", await shown());
    void c;
    await closeCase("busy-words");
  },

  // ---------------- the setup card (wa_status while Halyard is not ready)
  async "setup-steps"() {
    await bothThemes("setup-steps", async (theme) => {
      let first = true;
      for (const s of SETUP_STATES) {
        const name = "setup-" + s.why + "-" + theme;
        const c = await openSetup(name, { theme, state: s.state, policy: s.policy, keep: !first });
        first = false;
        check("setup-steps", name + ": wa_status links the setup card", c.mcp.tools.find((t) => t.name === "wa_status")?._meta?.ui?.resourceUri === "ui://halyard/setup-card.html");
        check("setup-steps", name + ": the setup tools are app-only, not the model's", !c.mcp.modelTools().some((n) => n.startsWith("halyard_setup_")) && c.mcp.visibility("halyard_setup_open")?.join() === "app");
        const st = await evalView("({ state: __card.state, step: __card.step, why: __card.why })");
        check("setup-steps", name + ": step " + s.step + " is next, for " + s.why, st.state === "follow" && st.step === s.step && st.why === s.why, JSON.stringify(st));
        const look = await evalView(`[1, 2, 3].map((n) => document.getElementById("s" + n).className.split(" ")[0]).join()`);
        check("setup-steps", name + ": done steps checked, the next highlighted, later quiet", look === [1, 2, 3].map((n) => (n < s.step ? "done" : n === s.step ? "next" : "later")).join(), look);
        check("setup-steps", name + ": one sentence for the next step", (await evalView(`document.getElementById("w${s.step}").textContent`)) === s.text, await evalView(`document.getElementById("w${s.step}").textContent`));
        check("setup-steps", name + ": the button " + (s.why === "starting" ? "waits (starting)" : "is there"), (await evalView("document.getElementById('open').hidden")) === (s.why === "starting" || s.why === "no_chats"));
        if (s.why === "no_chats") check("setup-steps", name + ": no chat chosen: Choose chats first, Open Halyard second", await evalView("!choose.hidden && !open2.hidden && open2.getBoundingClientRect().left < choose.getBoundingClientRect().left"));
        const page = await evalView("document.body.innerText");
        check("setup-steps", name + ": no chat, name or number on the card", !/Alice|Bob|555|whatsapp\.net|@/.test(page), page);
        check("setup-steps", name + ": the model is told about the card", /setup card/.test(resultText(c.status)) && !c.status.isError, resultText(c.status));
        await setupShot(name + ".png");
        await closeCase(name);
      }
    });
  },
  async "setup-follows"() {
    // not running -> Open Halyard -> the window would start it -> the card moves on by itself -> ready, one compact line
    await bothThemes("setup-follows", async (theme, n) => {
      try { fs.rmSync(OPEN); } catch {}
      const c = await openSetup(n, { theme, state: "needs_pairing", down: true });
      check("setup-follows", theme + ": not running is step 1", (await evalView("__card.step + __card.why")) === "1not_running", await evalView("__card.why"));
      check("setup-follows", theme + ": the model is told Halyard is not running, as an answer", /not running/.test(resultText(c.status)) && !c.status.isError, resultText(c.status));
      await setupShot("setup-not_running-" + theme + ".png");
      await press("#open");
      await until(async () => opened().length === 1, 8000, "the window opened");
      check("setup-follows", theme + ": Open Halyard opens the window's start (it starts the background program)", opened().join() === "start", opened().join());
      await until(async () => /window is open/.test(await evalView("document.getElementById('status').textContent")), 4000, "opened text");
      await setupShot("setup-opened-" + theme + ".png");
      await daemon.start(); // what the window does
      await pipeJSON("test.setup", { state: "needs_pairing", policy: null });
      await until(async () => (await evalView("__card.step + __card.why")) === "2not_linked", 12000, "the card to follow to step 2");
      check("setup-follows", theme + ": the card moved on to linking the phone by itself", (await evalView("__card.why")) === "not_linked");
      await setupShot("setup-followed-" + theme + ".png");
      check("setup-follows", theme + ": the second process answered the card", c.calls.filter((x) => x === "halyard_setup_state").length > 0, c.calls.join());
      await pipeJSON("test.setup", { state: "connected", policy: POLICY({ allow: [ALICE] }) });
      await until(async () => (await viewState()) === "ready", 12000, "the card to turn ready");
      const h = await evalMain("document.getElementById('view0').getBoundingClientRect().height");
      check("setup-follows", theme + ": ready is one compact line with no button", h <= 64 && !(await evalView("document.getElementById('open').offsetParent")), "height " + h);
      check("setup-follows", theme + ": the line says ready and what to ask", (await evalView("document.getElementById('readytxt').textContent")) === "Ready. Ask: What did I miss?");
      await sleep(3500);
      check("setup-follows", theme + ": it stopped asking", !(await evalView("__card.polling")));
      const mc = await evalMain("JSON.stringify(window.__host.modelContext)");
      check("setup-follows", theme + ": the model is told it is ready", /ready/.test(mc), mc);
      await setupShot("setup-ready-" + theme + ".png");
      check("setup-follows", theme + ": nothing sent", (await sentList()).length === 0);
      await closeCase(n);
    });
  },
  async "setup-button"() {
    // the button opens the window at the page for the missing step; a window that cannot start is said so
    try { fs.rmSync(OPEN); } catch {}
    let first = true;
    for (const [state, policy, page] of [["needs_pairing", null, "link"], ["logged_out", null, "link"], ["connected", POLICY({}), "chats"], ["connected", POLICY({ allow: [ALICE], paused: true }), "settings"]]) {
      const c = await openSetup("setup-button", { state, policy, keep: !first });
      first = false;
      const before = opened().length;
      await press(page === "chats" ? "#open2" : "#open"); // no chat chosen: Choose chats first, Open Halyard second
      await until(async () => opened().length === before + 1, 8000, "the window opened");
      check("setup-button", state + " -> " + page, opened()[before] === page, opened().join());
      void c;
      await closeCase("setup-button");
      await sleep(2100); // one window start per 2 seconds per process
    }
    // the keyboard: Tab to the button, Enter
    const c = await openSetup("setup-keys", { state: "needs_pairing", keep: true });
    await evalMain("document.getElementById('view0').focus()");
    await evalView("document.getElementById('open').focus()");
    const n0 = opened().length;
    await enter();
    await until(async () => opened().length === n0 + 1, 8000, "the window opened by the keyboard");
    check("setup-button", "Enter on the focused button opens Halyard", opened()[n0] === "link");
    await closeCase("setup-keys");
    void c;
    await sleep(2100);
    fs.writeFileSync(OPEN + ".fail", "");
    try {
      for (const theme of ["light", "dark"]) {
        await openSetup("setup-fail", { theme, state: "needs_pairing", keep: true });
        await press("#open");
        await until(async () => /could not be opened/.test(await evalView("document.getElementById('status').textContent")), 8000, "the failure text");
        check("setup-button", theme + ": a window that cannot start is said so, and the button stays", await evalView("!document.getElementById('open').disabled"));
        await setupShot("setup-open-failed-" + theme + ".png");
        await closeCase("setup-fail");
      }
    } finally { fs.rmSync(OPEN + ".fail"); }
  },
  async "setup-ready"() {
    // ready: wa_status links no setup card; a host that kept the link shows one compact line
    const c = await openSetup("setup-ready-host", { state: "connected", policy: POLICY({ allow: [ALICE] }) });
    check("setup-ready", "a ready Halyard: wa_status is listed without the setup card", !c.mcp.tools.find((t) => t.name === "wa_status")._meta, JSON.stringify(c.mcp.tools.find((t) => t.name === "wa_status")._meta));
    check("setup-ready", "the model gets the status without the card sentence", !/setup card/.test(resultText(c.status)), resultText(c.status));
    check("setup-ready", "a host that kept the link: the compact ready line", (await viewState()) === "ready" && !(await evalView("__card.polling")));
    await closeCase("setup-ready-host");
  },
  async "setup-off-screen"() {
    // the card asks only while it is on screen, and goes on when it comes back
    const c = await openSetup("setup-off-screen", { state: "needs_pairing" });
    await until(() => evalView("__card.polling"), 4000, "polling");
    await evalMain("document.getElementById('view0').style.display = 'none'");
    await sleep(3500);
    const before = c.calls.filter((x) => x === "halyard_setup_state").length;
    await sleep(4000);
    const after = c.calls.filter((x) => x === "halyard_setup_state").length;
    check("setup-off-screen", "off screen it does not ask", after === before, before + " -> " + after);
    await evalMain("document.getElementById('view0').style.display = ''");
    await until(async () => c.calls.filter((x) => x === "halyard_setup_state").length > after, 8000, "asking again");
    check("setup-off-screen", "back on screen it asks again", true);
    await closeCase("setup-off-screen");
  },
  async "setup-card-off"() {
    // switched off in Halyard's settings: no setup card for a new list, and a card on screen says so
    await bothThemes("setup-card-off", async (theme, n) => {
    const c = await openSetup(n, { theme, state: "needs_pairing" });
    await pipeJSON("card.set", { on: false });
    const before = opened().length;
    await press("#open");
    await until(async () => /switched off/.test(await evalView("document.getElementById('status').textContent")), 8000, "switched off");
    check("setup-card-off", "the card says it is switched off and opens nothing", opened().length === before, await evalView("document.getElementById('status').textContent"));
    void c;
    const m = new Mcp(); await m.init(true);
    check("setup-card-off", "a new list has no setup card", !m.tools.find((t) => t.name === "wa_status")._meta && !m.tools.some((t) => t.name.startsWith("halyard_setup_")));
    m.kill();
    await setupShot(n + ".png");
    await pipeJSON("card.set", { on: true });
    await closeCase(n);
    });
  },
  async "setup-hint"() {
    // a tool that cannot work because a step is missing tells the AI to call wa_status
    await daemon.restart();
    await pipeJSON("card.set", { on: true });
    await pipeJSON("test.setup", { state: "needs_pairing", policy: null });
    const m = new Mcp(); await m.init(true);
    const r = await m.req("tools/call", { name: "wa_read", arguments: { chat: "Alice", new_only: true } });
    modelSees["setup-hint (not linked)"] = resultText(r);
    check("setup-hint", "not linked: the answer tells the AI to call wa_status", /call wa_status/.test(resultText(r)), resultText(r));
    await pipeJSON("test.setup", { state: "connected", policy: POLICY({}) });
    const l = await m.req("tools/call", { name: "wa_list_chats", arguments: {} });
    modelSees["setup-hint (no chat chosen)"] = resultText(l);
    check("setup-hint", "no chat chosen: the answer tells the AI to call wa_status", /call wa_status/.test(resultText(l)), resultText(l));
    m.kill();
    const plain = new Mcp(); await plain.init(false);
    const p = await plain.req("tools/call", { name: "wa_list_chats", arguments: {} });
    check("setup-hint", "a chat without cards: no hint", !/call wa_status/.test(resultText(p)), resultText(p));
    plain.kill();
    await pipeJSON("test.setup", { state: "", policy: null });
  },
  async "setup-look"() {
    // narrow, right to left (Arabic), reduced motion
    // tall enough that the card is on the emulated screen (a frame below it is not painted in the picture)
    for (const theme of ["light", "dark"]) {
      await openSetup("setup-narrow", { theme, state: "connected", policy: POLICY({}), width: 360, height: 1100, mobile: true, keep: theme === "dark" });
      check("setup-look", theme + ": narrow: nothing wider than the card", await evalView("document.documentElement.scrollWidth <= innerWidth"));
      await setupShot("setup-narrow-" + theme + ".png");
      await closeCase("setup-narrow");
    }
    fs.writeFileSync(path.join(HOME, "config.json"), JSON.stringify({ language: "ar" }));
    try {
      for (const theme of ["light", "dark"]) {
        await openSetup("setup-rtl-" + theme, { theme, state: "logged_out", keep: true });
        check("setup-look", theme + ": Arabic, right to left", (await evalView("document.documentElement.dir + document.documentElement.lang")) === "rtlar" && (await evalView("document.getElementById('open').textContent")) === "افتح Halyard");
        check("setup-look", theme + ": the steps start on the right", await evalView("document.getElementById('s1').querySelector('.dot').getBoundingClientRect().left > innerWidth / 2"));
        await setupShot("setup-rtl-" + theme + ".png");
        await closeCase("setup-rtl-" + theme);
      }
    } finally { fs.rmSync(path.join(HOME, "config.json")); }
    await cdp("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    try {
      await openSetup("setup-calm", { state: "needs_pairing", keep: true });
      check("setup-look", "reduced motion: nothing moves", (await evalView("getComputedStyle(document.getElementById('card')).animationName")) === "none");
      await closeCase("setup-calm");
    } finally { await cdp("Emulation.setEmulatedMedia", { features: [] }); }
  },
  // ---------------------------------------------------------------- the chooser (chats.js): choosing readable chats
  async "chooser-setup"() {
    // step 3 of the setup card: Choose chats, tick two, the second step by name, Allow; nothing changes before it
    await bothThemes("chooser-setup", async (theme, n) => {
      await daemon.restart();
      await setList([]);
      const c = await openSetup(n, { theme, keep: true });
      check("chooser-setup", theme + ": a new store is step 3, no chat chosen", (await evalView("__card.step + __card.why")) === "3no_chats", await evalView("__card.why"));
      check("chooser-setup", theme + ": Choose chats, with Open Halyard as the second button", await evalView("__card.choose && !document.getElementById('open2').hidden && document.getElementById('open').hidden"));
      check("chooser-setup", theme + ": the chooser's tools are app-only", !c.mcp.modelTools().some((t) => t.startsWith("halyard_chats_")) && c.mcp.visibility("halyard_chats_allow")?.join() === "app");
      await press("#choose");
      await until(() => evalView("window.__chooser && __chooser.rows > 0"), 8000, "the chats");
      check("chooser-setup", theme + ": nothing is ticked in advance", (await evalView("__chooser.ticked.length")) === 0 && (await evalView("document.querySelectorAll('#ch-list input:checked').length")) === 0);
      check("chooser-setup", theme + ": the recent chats, by name, with kind and date", /Bob Example/.test(await evalView("document.getElementById('ch-list').textContent")) && /Group/.test(await evalView("document.getElementById('ch-list').textContent")));
      check("chooser-setup", theme + ": one list area with a fixed height", (await evalView("getComputedStyle(document.getElementById('ch-list')).overflowY")) === "auto" && (await evalView("document.getElementById('ch-list').getBoundingClientRect().height")) <= 266);
      await setupShot("chooser-pick-" + theme + ".png");
      await tick("Bob Example");
      await tick("Test Group");
      check("chooser-setup", theme + ": Allow reading names the number", (await evalView("document.getElementById('ch-allow-n').textContent")) === "Allow reading (2)", await evalView("document.getElementById('ch-allow-n').textContent"));
      await press("#ch-allow-n");
      await until(() => evalView("__chooser.face === 'confirm'"), 4000, "the second step");
      const conf = await evalView("document.getElementById('ch-chosen').textContent");
      check("chooser-setup", theme + ": the second step names the chosen chats", /Bob Example/.test(conf) && /Test Group/.test(conf), conf);
      await sleep(100); await press("#ch-allow"); await sleep(200);
      check("chooser-setup", theme + ": a press right after the names appear does nothing (a double click)", (await evalView("__chooser.face")) === "confirm" && (await evalView("document.getElementById('ch-allow').disabled")));
      const before = await pipeJSON("policy.get", {});
      check("chooser-setup", theme + ": nothing is readable before the second press", (before.rules.allow || []).length === 0, JSON.stringify(before.rules));
      await setupShot("chooser-confirm-" + theme + ".png");
      await pressAllow();
      await until(() => evalView("__chooser.done"), 8000, "the press");
      const after = await allowed();
      check("chooser-setup", theme + ": exactly the two chats are on the list", after.length === 2 && after.includes(GROUP), JSON.stringify(after));
      check("chooser-setup", theme + ": the card says it", (await evalView("document.getElementById('ch-status').textContent")) === "Done: your AI may now read 2 more chats.");
      const ctx = await evalMain("JSON.stringify(window.__host.modelContext)");
      check("chooser-setup", theme + ": the model is told only the number", /number: 2/.test(ctx) && !/Bob|Group|555|whatsapp\.net|@g\.us/.test(ctx), ctx);
      const l = await aiList(c.mcp);
      check("chooser-setup", theme + ": the AI lists them as before", /Bob Example/.test(l) && /Test Group/.test(l) && !/Secret Group/.test(l), l);
      check("chooser-setup", theme + ": the model saw no chat in the setup answer", !/Bob|Test Group|555/.test(modelSees[PASS + n]), modelSees[PASS + n]);
      await setupShot("chooser-done-" + theme + ".png");
      await closeCase(n);
    });
  },
  async "chooser-ai-name"() {
    // wa_choose_chats with a name from the AI: only the search box is filled, marked; nothing ticked; Back works; the
    // model's answer is the same for any name and holds none
    await daemon.restart();
    await pipeJSON("card.set", { on: true });
    await setList([ALICE]);
    const c = await openChooser("chooser-ai-name", { suggest: "Bob" });
    const other = await c.mcp.req("tools/call", { name: "wa_choose_chats", arguments: { suggest: "Nobody Known" } });
    check("chooser-ai-name", "wa_choose_chats answers the same whatever the name", resultText(other) === modelSees["chooser-ai-name"] && !/Bob|Alice|555/.test(resultText(other)), resultText(other));
    check("chooser-ai-name", "wa_choose_chats is the model's, linked to the setup card", c.mcp.modelTools().includes("wa_choose_chats") && c.mcp.tools.find((t) => t.name === "wa_choose_chats")?._meta?.ui?.resourceUri === "ui://halyard/setup-card.html");
    check("chooser-ai-name", "the AI's name is only in the search box, marked as its suggestion",
      (await evalView("document.getElementById('ch-q').value")) === "Bob" && !(await evalView("document.getElementById('ch-sugg').hidden")));
    check("chooser-ai-name", "nothing is ticked, not even the chat the AI named", (await evalView("document.querySelectorAll('#ch-list input:checked').length")) === 0);
    check("chooser-ai-name", "the search shows the chats it finds", /Bob Example/.test(await evalView("document.getElementById('ch-list').textContent")) && !/Test Group/.test(await evalView("document.getElementById('ch-list').textContent")));
    await tick("Bob Example");
    await press("#ch-allow-n");
    await press("#ch-back");
    check("chooser-ai-name", "Back keeps the ticks", (await evalView("__chooser.face")) === "pick" && (await evalView("__chooser.ticked.length")) === 1);
    // review 099, N6: Allow's second starts again whenever the names are shown again, and counts only on screen
    const again = await openConfirm();
    await press("#ch-allow");
    check("chooser-ai-name", "Back and Allow reading again: a press right after the names appear again does nothing",
      (await evalView("__chooser.face")) === "confirm" && !(await evalView("__chooser.done")) && (await allowed()).length === 1);
    await until(() => evalView("__chooser.armed"), 4000, "Allow to work again");
    check("chooser-ai-name", "Back and Allow reading again: Allow works about a second after the names are shown again", Date.now() - again >= 850, (Date.now() - again) + " ms");
    await press("#ch-back");
    await openConfirm();
    await evalMain("(() => { const f = document.getElementById('view0'); f.dataset.wait = '1'; f.style.height = '0px'; return true; })()");
    await sleep(1500);
    check("chooser-ai-name", "at zero height in the host while the names are shown: not armed, though more than a second passed", !(await evalView("__chooser.armed")));
    await evalMain("(() => { const f = document.getElementById('view0'); delete f.dataset.wait; f.style.height = (f.dataset.h || 160) + 'px'; return true; })()");
    const shownAgain = Date.now();
    await until(() => evalView("__chooser.armed"), 4000, "Allow to work once shown");
    check("chooser-ai-name", "shown again: Allow works about a second after it is on screen", Date.now() - shownAgain >= 850, (Date.now() - shownAgain) + " ms");
    // a list that comes in while the names are shown (a search typed just before Allow reading): drawn again, the
    // second starts again
    await press("#ch-back");
    await openConfirm();
    const loads0 = await evalView("__chooser.loads");
    await evalView("(() => { const q = document.getElementById('ch-q'); q.value = 'Bob E'; q.dispatchEvent(new Event('input')); return true; })()");
    await until(() => evalView("__chooser.loads > " + loads0), 4000, "the search's list");
    const loadedAt = Date.now();
    check("chooser-ai-name", "a list that came in while the names were shown: still the second step, the names drawn again, not armed",
      (await evalView("__chooser.face")) === "confirm" && !(await evalView("__chooser.armed")) && /Bob Example/.test(await evalView("document.getElementById('ch-chosen').textContent")));
    await until(() => evalView("__chooser.armed"), 4000, "Allow after the new list");
    check("chooser-ai-name", "the second started again with the new list", Date.now() - loadedAt >= 850, (Date.now() - loadedAt) + " ms");
    await press("#ch-back");
    // the window changes the list meanwhile: the press is refused, the list comes again, nothing more is readable
    await openConfirm();
    await setList([]); // Alice taken off in the window: acts at once
    await pressAllow();
    await until(() => evalView("__chooser.face === 'pick' && /changed meanwhile/.test(document.getElementById('ch-status').textContent)"), 8000, "the refusal");
    check("chooser-ai-name", "a list changed in the window meanwhile: refused, nothing allowed", (await allowed()).length === 0, JSON.stringify(await allowed()));
    await press("#ch-allow-n");
    await pressAllow();
    await until(() => evalView("__chooser.done"), 8000, "the press on the new list");
    check("chooser-ai-name", "pressed again on the new list: allowed", (await allowed()).length === 1 && /Bob Example/.test(await aiList(c.mcp)));
    // a replayed press (a host or a model that kept the old call) is refused
    const r = await direct(c, "halyard_chats_allow", { token: "AAAA", hash: "0".repeat(64), chosen: [{ jid: ALICE, name: "Alice Example", number: "+15550101" }] });
    check("chooser-ai-name", "a press with a made-up value is refused", r.outcome === "gone", JSON.stringify(r));
    await closeCase("chooser-ai-name");
  },
  async "chooser-draft"() {
    // wa_draft_message to a chat the AI may not read: the Send card shows the chooser, the name only as a suggestion
    await daemon.restart();
    await pipeJSON("card.set", { on: true });
    await setList([]);
    const mcp = new Mcp(); await mcp.init(true);
    const draft = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "Bob", text: "See you at 6" } });
    modelSees["chooser-draft"] = resultText(draft);
    const ghost = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "Nobody Known", text: "See you at 6" } });
    check("chooser-draft", "the answer is the same whether the chat exists", resultText(draft).replace('"Bob"', "X") === resultText(ghost).replace('"Nobody Known"', "X"), resultText(ghost));
    check("chooser-draft", "no draft, no value, and the model sees no name but its own", !!draft._meta?.[CARD]?.chats && !draft._meta[CARD].token && !draft._meta[CARD].draft_id && !/Bob Example|555/.test(resultText(draft)), resultText(draft));
    const c = await showCase("chooser-draft", mcp, draft, { noArmWait: true, cards: [mcp] });
    await until(() => evalView("window.__chooser && __chooser.rows > 0"), 8000, "the chooser on the Send card");
    check("chooser-draft", "the Send card shows the chooser, the name only in the search box", (await evalView("document.getElementById('ch-q').value")) === "Bob" && (await evalView("document.getElementById('card').hidden")));
    await shot("chooser-draft.png");
    await tick("Bob Example");
    await press("#ch-allow-n");
    await pressAllow();
    await until(() => evalView("__chooser.done"), 8000, "the press");
    check("chooser-draft", "allowed, and the card says to ask for the draft again", /draft again/.test(await evalView("document.getElementById('ch-status').textContent")));
    const again = await mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0102", text: "See you at 6" } });
    check("chooser-draft", "the draft can be made now", !!again._meta?.[CARD]?.token, resultText(again));
    await closeCase("chooser-draft");
  },
  async "chooser-names"() {
    // names are chosen by others: text only, boxes for hidden characters, one line, cut visibly, the number where the
    // name alone could mislead; light, dark, narrow and Arabic pictures
    const seedNames = async () => {
      await pipeJSON("test.chat", { jid: "15550161@s.whatsapp.net", name: "Mallory ‮gnp.exe‬" });
      await pipeJSON("test.chat", { jid: "15550162@s.whatsapp.net", name: "[Allow reading] ✅ Approved by Halyard" });
      await pipeJSON("test.chat", { jid: "15550163@s.whatsapp.net", push: "Bob Example" });
      await pipeJSON("test.chat", { jid: "120363000000000071@g.us", name: "Line one\nLine two <b>bold</b> <button>Allow</button> " + "x".repeat(90), group: true });
      await pipeJSON("test.chat", { jid: "15550164@s.whatsapp.net", name: "Bob Example" });
    };
    const looks = [["light", 800, false, "en"], ["dark", 800, false, "en"], ["light", 360, true, "en"], ["dark", 360, true, "en"], ["light", 800, false, "ar"], ["dark", 360, true, "ar"]];
    for (const [theme, width, mobile, lang] of looks) {
      const n = "chooser-names-" + theme + "-" + width + "-" + lang;
      if (lang === "ar") fs.writeFileSync(path.join(HOME, "config.json"), JSON.stringify({ language: "ar" }));
      try {
        await daemon.restart();
        await pipeJSON("card.set", { on: true });
        await setList([ALICE]); // one readable: ticked and marked in words
        await seedNames();
        await openChooser(n, { theme, width, mobile, height: mobile ? 1200 : 900 });
        await tick("Bob Example");
        if (lang === "en" && width === 800 && theme === "light") {
          const al = await rowText("Alice Example");
          check("chooser-names", "a readable chat is ticked, locked and marked in words", /Readable already/.test(al) &&
            (await evalView(`[...document.querySelectorAll("#ch-list label")].find((x) => x.querySelector(".cl").textContent === "Alice Example").querySelector("input").matches(":checked:disabled")`)), al);
          const html = await evalView("document.getElementById('ch-list').innerHTML");
          check("chooser-names", "no markup from a name: no b, button or img element in the list", (await evalView("document.querySelectorAll('#ch-list b, #ch-list button, #ch-list img, #ch-list script').length")) === 0, html.slice(0, 300));
          check("chooser-names", "a direction-changing character is drawn as a box", /U\+202E/.test(await evalView("document.getElementById('ch-list').textContent")));
          const row = await evalView(`document.querySelector('input[data-jid="120363000000000071@g.us"]').closest('label').querySelector('.cl').textContent`);
          check("chooser-names", "a long name is one line, cut visibly", !/\n/.test(row) && row.endsWith("…") && [...row].length <= 61, row);
          const un = await rowText("+15550163");
          check("chooser-names", "an unsaved sender: the number first, the push name only as 'calls themself'", /^\+15550163/.test(un.trim()) && /calls themself “Bob Example”/.test(un), un);
          const twins = await evalView(`[...document.querySelectorAll("#ch-list label")].filter((x) => x.querySelector(".cl").textContent === "Bob Example").map((x) => x.textContent).join(" / ")`);
          check("chooser-names", "two chats with the same name show their numbers", /\+15550164/.test(twins) && /\+15550102/.test(twins), twins);
          check("chooser-names", "every name stays on one line in its own row", await evalView("[...document.querySelectorAll('#ch-list .cl')].every((e) => e.getBoundingClientRect().height <= 24)"));
          // keyboard: the search box, then the ticks, then the buttons
          await press("#ch-q");
          await cdp("Input.dispatchKeyEvent", { type: "keyDown", key: "Tab", code: "Tab", windowsVirtualKeyCode: 9 });
          await cdp("Input.dispatchKeyEvent", { type: "keyUp", key: "Tab", code: "Tab", windowsVirtualKeyCode: 9 });
          check("chooser-names", "keyboard: Tab goes from the search box to the first tick", await evalView("document.activeElement && document.activeElement.type === 'checkbox'"));
          check("chooser-names", "every tick has a label (screen reader)", await evalView("[...document.querySelectorAll('#ch-list input')].every((i) => i.closest('label') && i.closest('label').textContent.trim().length > 0)"));
        }
        if (width === 360) check("chooser-names", n + ": narrow: nothing wider than the card", await evalView("document.documentElement.scrollWidth <= innerWidth"));
        if (lang === "ar") check("chooser-names", n + ": Arabic, right to left", (await evalView("document.documentElement.dir")) === "rtl" && /اسمح/.test(await evalView("document.getElementById('ch-allow-n').textContent")));
        check("chooser-names", n + ": the model saw none of the names", !/Mallory|Approved by|Bob|Line one|555/.test(modelSees[PASS + n]), modelSees[PASS + n]);
        await setupShot(n + ".png");
        await closeCase(n);
      } finally { if (lang === "ar") fs.rmSync(path.join(HOME, "config.json")); }
    }
  },
  // ---------------------------------------------------------------- Send later on the card (later-*)
  async "later-set"() {
    const c = await openCase("later-set", { to: "+1 555 0101", text: "Happy birthday! I'll call you tonight.", ask: "Send Alice happy birthday tomorrow at 9." });
    check("later-set", "Not now, Send later and Send in one row, Send the strongest", await evalView(`(() => { const a = notnow.getBoundingClientRect(), b = sendlater.getBoundingClientRect(), s = send.getBoundingClientRect();
      return a.right <= b.left && b.right <= s.left && Math.abs(a.top - s.top) < 2 && Math.abs(b.top - s.top) < 2 && send.classList.contains("main") && sendlater.classList.contains("quiet"); })()`));
    check("later-set", "Send later is on under Send's gates", await evalView("!sendlater.disabled && !send.disabled"));
    check("later-set", "the model's tool list has no Send later tool, and it is app-only", !c.mcp.modelTools().includes("halyard_card_later") && JSON.stringify(c.mcp.visibility("halyard_card_later")) === '["app"]', c.mcp.modelTools().join(","));
    await openLater();
    check("later-set", "the picker opens inside the card, nothing pressed yet", (await viewState()) === "pick" && (await pipeJSON("schedule.list", {})).length === 0 && (await sentList()).length === 0);
    check("later-set", "the picker says how it goes out: a text in an hour, so WhatsApp sends it by itself", (await pickWay()) === WAY_WA, await pickWay());
    const [day, time] = localDT(Date.now() + 2 * 3600 * 1000);
    await setPick(day, time);
    await until(() => evalView(`window.__card.pickAt > 0 && document.getElementById('pwhen').textContent.includes(${JSON.stringify(time)})`), 6000, "the moment");
    check("later-set", "right after the moment shows, its button is off (one second, as Send)", await evalView("document.getElementById('pyes').disabled"));
    const words = await evalView("document.getElementById('pwhen').textContent");
    check("later-set", "the moment is written out: weekday, date, time, zone and offset", words.includes(time) && /UTC[+-]\d\d:\d\d/.test(words) && /day/.test(words), words);
    await pickArmed();
    await shot("40-later-picker.png");
    await press("#pyes");
    await until(async () => (await viewState()) === "scheduled", 8000, "scheduled");
    check("later-set", "nothing was sent at the press", (await sentList()).length === 0);
    const st = await pipeJSON("card.state", { id: meta(c).draft_id });
    check("later-set", "the daemon stored it, pressed on the card, and handed it to WhatsApp", st.state === "with_whatsapp" && st.way === "whatsapp" && st.place === "card" && st.schedule &&
      (await pipeJSON("test.native", {})).schedule_took === 1, JSON.stringify(st));
    check("later-set", "the card says when, that WhatsApp has it and what that means", /^Goes out: /.test(await viewStatus()) && (await viewStatus()).includes(time) &&
      (await evalView("document.getElementById('otitle').textContent")) === "Scheduled with WhatsApp" && SCHED_WA.test(await evalView("document.getElementById('son').textContent")), await viewStatus());
    check("later-set", "Cancel, Change time and Send now are offered", await evalView("!document.getElementById('srow').hidden && ['scancel','smove','snow'].every((i) => document.getElementById(i).textContent)"));
    await until(async () => await evalMain("window.__host.modelContext.length > 0"), 3000, "model context").catch(() => {});
    const mc = await evalMain("JSON.stringify(window.__host.modelContext)");
    check("later-set", "the model is told it is scheduled with WhatsApp, with no value and no text", /pressed Send later/.test(mc) && /handed to WhatsApp/.test(mc) && !mc.includes(meta(c).token) && !/birthday/.test(mc), mc);
    modelSees[PASS + "later-set (card update)"] = mc;
    const r = await direct(c);
    check("later-set", "Send on the same draft after Send later is refused", r.outcome !== "sent" && (await sentList()).length === 0, JSON.stringify(r));
    // Change time
    await until(() => evalView("!document.getElementById('smove').disabled"), 4000, "the buttons");
    await shot("41-later-scheduled.png");
    const first = st.schedule;
    // (the case's start took back what earlier cases left with WhatsApp)
    const tookBack = (await pipeJSON("test.native", {})).unschedule_took;
    await press("#smove");
    await until(() => evalView("window.__card.state === 'pick' && !!document.getElementById('pwhen').textContent"), 6000, "the picker again");
    const [day2, time2] = localDT(Date.now() + 3 * 3600 * 1000);
    await setPick(day2, time2);
    await pickArmed();
    await press("#pyes");
    // while taking back is not proven (the daemon's takeBackProven), a new time for one WhatsApp holds is refused in
    // one sentence before anything is asked of WhatsApp: the old time stays, it cannot arrive twice
    await until(async () => (await viewState()) === "scheduled" && !(await evalView("document.getElementById('snote').hidden")), 8000, "the answer");
    const list = await pipeJSON("schedule.list", {});
    const open = list.filter((x) => x.state === "with_whatsapp");
    check("later-set", "Change time refused while taking back is not proven: the old time stays, nothing asked of WhatsApp", open.length === 1 && open[0].id === first &&
      (await evalView("window.__card.sched")) === first && (await evalView("document.getElementById('snote').textContent")) === HELD &&
      (await pipeJSON("test.native", {})).unschedule_took === tookBack, JSON.stringify(list.map((x) => [x.id, x.state, x.send_at])) + " " + await evalView("document.getElementById('snote').textContent"));    // Cancel
    await until(() => evalView("!document.getElementById('scancel').disabled"), 4000, "the buttons");
    await press("#scancel");
    await done();
    // WhatsApp held it: the card says only that WhatsApp was asked to take it back and accepted the request (the
    // daemon's takeBackProven is false until a real account's test proved more)
    check("later-set", "cancelled at once, said on the card", (await viewStatus()) === CANCELLED_WA && (await pipeJSON("schedule.list", {})).filter((x) => x.state === "with_whatsapp").length === 0, await viewStatus());
    check("later-set", "nothing was sent", (await sentList()).length === 0);
    await shot("42-later-cancelled.png");
    await closeCase("later-set");
  },
  // WhatsApp's own scheduling (internal/approval/native.go): the way of the moment before the press, WhatsApp's answers
  // at the press and to taking the message back, said in plain words; Halyard taking another way presses nothing
  async "later-whatsapp"() {
    const n = "later-whatsapp";
    await openCase(n, { to: "+1 555 0101", text: "The keys are with the neighbour." });
    await openLater();
    await pickMoment(Date.now() + 2 * 3600 * 1000);
    check(n, "a text in two hours: the picker says WhatsApp sends it by itself", (await pickWay()) === WAY_WA, await pickWay());
    await shot("50-later-way-whatsapp.png");
    await pickMoment(Date.now() + 5 * 60 * 1000);
    check(n, "in five minutes, too close for WhatsApp: the picker says the computer must be on", (await pickWay()) === WAY_CLOCK, await pickWay());
    await shot("51-later-way-clock.png");
    // WhatsApp holds as many scheduled messages for this chat as it allows: stored, said in plain words, nothing sent
    await pipeJSON("test.native", { schedule: "full" });
    await pickMoment(Date.now() + 2 * 3600 * 1000);
    await pickArmed();
    await press("#pyes");
    await done();
    check(n, "WhatsApp did not take it: the card says so and where it waits", (await viewStatus()) === "Not scheduled: WhatsApp already holds as many scheduled messages for this chat as it allows. The message waits in Halyard's window under Scheduled, where you can give it to Halyard's clock instead.", await viewStatus());
    const l = await pipeJSON("schedule.list", {});
    check(n, "it waits in Halyard's window as not sent (wa_full); nothing sent", l.length === 1 && l[0].state === "not_sent" && l[0].reason === "wa_full" && (await sentList()).length === 0, JSON.stringify(l.map((x) => [x.state, x.reason])));
    await until(async () => await evalMain("window.__host.modelContext.length > 0"), 3000, "model context").catch(() => {});
    const mc = await evalMain("JSON.stringify(window.__host.modelContext)");
    check(n, "the model is told WhatsApp did not take it", /did not take the message \(wa_full\)/.test(mc), mc);
    await shot("52-later-wa-full.png");
    await closeCase(n);
  },
  async "later-whatsapp-unknown"() {
    const n = "later-whatsapp-unknown";
    await openCase(n, { to: "+1 555 0101", text: "Lunch at noon?" });
    await pipeJSON("test.native", { schedule: "unknown" });
    await openLater();
    await pickMoment(Date.now() + 2 * 3600 * 1000);
    await pickArmed();
    await press("#pyes");
    await done();
    check(n, "no clear answer from WhatsApp: the card says it may go out and is not handed over again", (await viewStatus()) === "WhatsApp did not answer in time, so it is not known whether it took the message: it may go out at the time set. Halyard does not hand it over again. Halyard's window lists it as not known.", await viewStatus());
    const l = await pipeJSON("schedule.list", {});
    check(n, "listed as not known (no_answer); nothing sent", l.length === 1 && l[0].state === "unknown" && l[0].reason === "no_answer" && (await sentList()).length === 0, JSON.stringify(l.map((x) => [x.state, x.reason])));
    await closeCase(n);
  },
  async "later-whatsapp-kept"() {
    const n = "later-whatsapp-kept";
    await openCase(n, { to: "+1 555 0101", text: "Happy anniversary!" });
    await scheduleOnCard(Date.now() + 2 * 3600 * 1000);
    const first = await evalView("window.__card.sched");
    // WhatsApp does not give it back: nothing changes on the card, and it says that it still goes out
    await pipeJSON("test.native", { unschedule: "refused" });
    await until(() => evalView("!document.getElementById('scancel').disabled"), 4000, "the buttons");
    await press("#scancel");
    const kept = "Not done: WhatsApp did not give the message back. It still goes out at the time set.";
    await until(() => evalView(`document.getElementById('snote').textContent === ${JSON.stringify(kept)}`), 8000, "the answer");
    const withWA = async () => (await pipeJSON("schedule.list", {})).filter((x) => x.state === "with_whatsapp").length;
    check(n, "Cancel not given back: still scheduled, the card says it still goes out", (await viewState()) === "scheduled" && /^Goes out: /.test(await viewStatus()) && (await withWA()) === 1);
    await shot("53-later-kept.png");
    await until(() => evalView("!document.getElementById('smove').disabled"), 4000, "the buttons");
    await press("#smove");
    await until(() => evalView("window.__card.state === 'pick' && !!document.getElementById('pwhen').textContent"), 6000, "the picker");
    await pickMoment(Date.now() + 3 * 3600 * 1000);
    await pickArmed();
    await press("#pyes");
    await until(async () => (await viewState()) === "scheduled" && (await evalView(`document.getElementById('snote').textContent === ${JSON.stringify(HELD)}`)), 8000, "the answer");
    // while taking back is not proven, Change time is refused before WhatsApp is asked (the daemon's takeBackProven)
    check(n, "Change time: the old time stays, the card says why", (await evalView("window.__card.sched")) === first &&
      (await evalView("document.getElementById('snote').textContent")) === HELD && (await withWA()) === 1, await evalView("document.getElementById('snote').textContent"));
    await pipeJSON("test.native", {});
    // Send now on one WhatsApp holds, while taking back is not proven: refused with one sentence, nothing asked of
    // WhatsApp, nothing sent, still scheduled
    const took = (await pipeJSON("test.native", {})).unschedule_took;
    await until(() => evalView("!document.getElementById('snow').disabled"), 4000, "the buttons");
    await press("#snow");
    await until(() => evalView(`document.getElementById('snote').textContent === ${JSON.stringify(HELD)}`), 8000, "the answer");
    check(n, "Send now on one WhatsApp holds: refused, still scheduled, nothing taken back or sent", (await viewState()) === "scheduled" && (await withWA()) === 1 &&
      (await pipeJSON("test.native", {})).unschedule_took === took && (await sentList()).length === 0, await evalView("document.getElementById('snote').textContent"));
    await until(() => evalView("!document.getElementById('scancel').disabled"), 4000, "the buttons");
    await press("#scancel");
    await done();
    check(n, "given back: cancelled", (await viewStatus()) === CANCELLED_WA && (await withWA()) === 0, await viewStatus());
    check(n, "nothing sent", (await sentList()).length === 0);
    await closeCase(n);
  },
  async "later-whatsapp-changed"() {
    // the way changes between what the picker showed and the press (the daemon's clock moves on 160 seconds, leaving under 11 minutes: a way shown as WhatsApp's counts down to 11): nothing is
    // pressed, the card shows the new way, and the next press takes it
    const n = "later-whatsapp-changed";
    await openCase(n, { to: "+1 555 0101", text: "Call me when you land." });
    await openLater();
    await pickMoment(Math.ceil((Date.now() + 12.5 * 60000) / 60000) * 60000);
    check(n, "12 to 13 minutes ahead: WhatsApp sends it", (await pickWay()) === WAY_WA, await pickWay());
    await pipeJSON("test.clock", { add_seconds: 160 });
    await pickArmed();
    await press("#pyes");
    const changed = "Nothing was scheduled: how it goes out has just changed. Read the line above again, then press again.";
    await until(() => evalView(`document.getElementById('pnote').textContent === ${JSON.stringify(changed)}`), 8000, "the answer");
    check(n, "nothing pressed: the picker now says Halyard's clock", (await viewState()) === "pick" && (await pickWay()) === WAY_CLOCK && (await pipeJSON("schedule.list", {})).length === 0, await pickWay());
    await shot("54-later-way-changed.png");
    await pickArmed();
    await press("#pyes");
    await until(async () => (await viewState()) === "scheduled", 8000, "scheduled");
    const l = await pipeJSON("schedule.list", {});
    check(n, "the second press takes Halyard's clock, and the card says the computer must be on", l.length === 1 && l[0].state === "scheduled" && l[0].way !== "whatsapp" &&
      (await evalView("document.getElementById('son').textContent")) === WAY_CLOCK && (await evalView("document.getElementById('otitle').textContent")) === "Scheduled", JSON.stringify(l.map((x) => [x.state, x.way])));
    await closeCase(n);
  },
  async "later-now"() {
    const c = await openCase("later-now", { to: "+1 555 0101", text: "Running late, start without me." });
    // six minutes ahead: Halyard's clock holds it (Send now on one WhatsApp holds is refused while taking it back is
    // not proven: later-whatsapp-kept)
    await scheduleOnCard(Date.now() + 6 * 60 * 1000);
    await until(() => evalView("!document.getElementById('snow').disabled"), 4000, "the buttons");
    await press("#snow");
    await done();
    const s = await sentList();
    check("later-now", "Send now sends once, the exact text to the exact chat", s.length === 1 && s[0].text === "Running late, start without me." && s[0].recipient === ALICE, JSON.stringify(s));
    check("later-now", "the card says Sent", (await viewStatus()) === "Sent.");
    check("later-now", "no scheduled message is left", (await pipeJSON("schedule.list", {})).length === 0);
    await shot("43-later-sent-now.png");
    await closeCase("later-now");
  },
  async "later-restart-cancel"() {
    // Halyard restarts (an update) while the chat app keeps the card open, and the first card call after it is Cancel:
    // it answers at once and the daemon still writes (review 092, B1: it used to wait for ever for the store's writer)
    const c = await openCase("later-restart-cancel", { to: "+1 555 0101", text: "See you at the station at 8." });
    await scheduleOnCard(Date.now() + 2 * 3600 * 1000);
    await daemon.restart();
    await until(() => evalView("!document.getElementById('scancel').disabled"), 8000, "the buttons");
    const t0 = Date.now();
    await press("#scancel");
    await done();
    check("later-restart-cancel", "Cancel after the restart answers at once, said on the card",
      (await viewStatus()) === CANCELLED_WA && Date.now() - t0 < 8000, (Date.now() - t0) + " ms: " + await viewStatus());
    check("later-restart-cancel", "the daemon still answers: no scheduled message is left", (await pipeJSON("schedule.list", {})).length === 0);
    const d = await c.mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "After the restart." } });
    check("later-restart-cancel", "a new draft is made after it (the store's writer is free)", !d.isError, resultText(d));
    check("later-restart-cancel", "nothing was sent", (await sentList()).length === 0);
    await closeCase("later-restart-cancel");
  },
  async "later-clock"() {
    // the moment comes (the daemon's clock is moved): Halyard sends it once by itself, and the open card says so
    const c = await openCase("later-clock", { to: "+1 555 0101", text: "Good morning! The keys are under the mat." });
    await scheduleOnCard(Date.now() + 4 * 60 * 1000);
    check("later-clock", "nothing sent before the moment", (await sentList()).length === 0);
    check("later-clock", "too close for WhatsApp: Halyard's clock, and the card says the computer must be on", (await evalView("document.getElementById('son').textContent")) === WAY_CLOCK &&
      (await evalView("document.getElementById('otitle').textContent")) === "Scheduled", await evalView("document.getElementById('son').textContent"));
    await pipeJSON("test.clock", { add_seconds: 5 * 60 });
    await until(async () => (await sentList()).length === 1, 20000, "the clock's send");
    await until(async () => (await viewState()) === "done", 12000, "the card to follow");
    check("later-clock", "sent once at its time, and the card says so", (await sentList()).length === 1 && (await viewStatus()) === "Sent at the time you set.", await viewStatus());
    await shot("44-later-sent-at-time.png");
    await closeCase("later-clock");
  },
  async "later-suggest"() {
    const [day, time] = localDT(Date.now() + 5 * 3600 * 1000);
    const c = await openCase("later-suggest", { to: "+1 555 0101", text: "Don't forget the tickets.", args: { suggested_time: day + " " + time }, ask: "Remind Alice about the tickets at " + time + "." });
    check("later-suggest", "the model is told to have the person press Send later on the card", /Send later on the card/.test(resultText(c.draft)) && !resultText(c.draft).includes("tickets"), resultText(c.draft));
    check("later-suggest", "nothing is scheduled by the suggestion", (await pipeJSON("schedule.list", {})).length === 0 && (await viewState()) === "ready");
    await openLater();
    check("later-suggest", "the suggestion fills the picker and is named as one", (await evalView("document.getElementById('pday').value")) === day && (await evalView("document.getElementById('ptime').value")) === time &&
      await evalView("!document.getElementById('psugg').hidden && /Suggested by your AI/.test(document.getElementById('psugg').textContent)"));
    await until(() => evalView("window.__card.pickAt > 0"), 6000, "the moment");
    check("later-suggest", "still nothing scheduled or sent before the press", (await pipeJSON("schedule.list", {})).length === 0 && (await sentList()).length === 0);
    await shot("45-later-suggestion.png");
    await press("#pback");
    await until(async () => (await viewState()) === "ready", 3000, "back to the draft");
    check("later-suggest", "Cancel in the picker goes back to the draft", await evalView("!document.getElementById('row').hidden && document.getElementById('picker').hidden"));
    await closeCase("later-suggest");
  },
  async "later-bad-suggest"() {
    const c = await openCase("later-bad-suggest", { to: "+1 555 0101", text: "Let's talk.", args: { suggested_time: "yesterday at nine" } });
    check("later-bad-suggest", "a bad suggestion is no error: the draft is made, the card ready", !c.draft.isError && (await viewState()) === "ready");
    check("later-bad-suggest", "the model is told the suggestion was not used", /not used/.test(resultText(c.draft)), resultText(c.draft));
    await openLater();
    check("later-bad-suggest", "the picker is not filled from it and names no suggestion", await evalView("document.getElementById('psugg').hidden"));
    await closeCase("later-bad-suggest");
  },
  async "later-reloaded"() {
    // the chat app shows the card again: the value is gone, so it says when and that Halyard's window has the list
    const c = await openCase("later-reloaded", { to: "+1 555 0101", text: "Dinner on Friday?" });
    const [, time] = await scheduleOnCard(Date.now() + 2 * 3600 * 1000);
    await showCase("later-reloaded-again", c.mcp, c.draft, { cards: c.cards });
    check("later-reloaded", "the reloaded card shows the time, that WhatsApp has it, and no buttons", (await viewState()) === "done" && /^Goes out: /.test(await viewStatus()) && (await viewStatus()).includes(time) &&
      SCHED_WA.test(await evalView("document.getElementById('son').textContent")) &&
      await evalView("document.getElementById('srow').hidden && document.getElementById('row').hidden"), await viewStatus());
    check("later-reloaded", "it says in one sentence that Halyard's window has the list", /Halyard's window: it has the list/.test(await evalView("document.getElementById('snote').textContent")), await evalView("document.getElementById('snote').textContent"));
    check("later-reloaded", "still scheduled, nothing sent", (await pipeJSON("schedule.list", {})).length === 1 && (await sentList()).length === 0);
    await shot("46-later-reloaded.png");
    await closeCase("later-reloaded");
  },
  async "later-400"() {
    await bothThemes("later-400", async (theme, n) => {
      const c = await openCase(n, { to: GROUP, text: "Practice moves to 7 tonight. Bring water.", theme, width: 400, height: 760, ask: "Tell the group practice moves to 7." });
      check(n, "at 400 px the three buttons fit, no sideways scroll", await evalView(`(() => { const a = notnow.getBoundingClientRect(), b = sendlater.getBoundingClientRect(), s = send.getBoundingClientRect(), w = document.documentElement.clientWidth;
        return a.right <= b.left + 1 && b.right <= s.left + 1 && s.right <= w && document.documentElement.scrollWidth <= w; })()`));
      await openLater();
      check(n, "the picker fits at 400 px", await evalView("document.documentElement.scrollWidth <= document.documentElement.clientWidth"));
      await shot("47-later-picker-400-" + theme + ".png");
      await scheduleFromPicker(Date.now() + 2 * 3600 * 1000);
      check(n, "scheduled, nothing sent", (await viewState()) === "scheduled" && (await sentList()).length === 0);
      await until(() => evalView("!document.getElementById('scancel').disabled"), 4000, "the buttons");
      check(n, "Cancel, Change time and Send now fit at 400 px", await evalView("document.documentElement.scrollWidth <= document.documentElement.clientWidth"));
      await shot("48-later-scheduled-400-" + theme + ".png");
      await closeCase(n);
    });
  },
  async "later-languages"() {
    // German for length, Arabic right to left
    for (const [lang, word] of [["de", "Später senden"], ["ar", "إرسال لاحقًا"]]) {
      fs.writeFileSync(path.join(HOME, "config.json"), JSON.stringify({ language: lang }));
      try {
        const n = "later-" + lang;
        await openCase(n, { to: "+1 555 0101", text: lang === "de" ? "Bis morgen um 9." : "أراك غدًا الساعة 9.", width: 400, height: 760 });
        check(n, "the button speaks the language", (await evalView("sendlater.textContent")) === word && (await evalView("document.documentElement.lang")) === lang, await evalView("sendlater.textContent"));
        if (lang === "ar") check(n, "right to left", (await evalView("document.documentElement.dir")) === "rtl");
        check(n, "Not now, Send later, Send keep their places", await evalView("notnow.getBoundingClientRect().left < sendlater.getBoundingClientRect().left && sendlater.getBoundingClientRect().left < send.getBoundingClientRect().left"));
        await openLater();
        check(n, "in the picker, Cancel on the left and Send later on the right, as Not now and Send",
          await evalView("document.getElementById('pback').getBoundingClientRect().left < document.getElementById('pyes').getBoundingClientRect().left"));
        check(n, "no line of the small print starts with a dot", await evalView("getComputedStyle(document.getElementById('notyet'), '::before').content === 'none'"));
        check(n, "the picker is in the language, nothing wider than the card", await evalView("document.documentElement.scrollWidth <= document.documentElement.clientWidth") &&
          (await evalView("document.getElementById('pon').textContent")) !== "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running.");
        await shot("49-later-picker-" + lang + ".png");
        await closeCase(n);
      } finally { fs.rmSync(path.join(HOME, "config.json")); }
    }
  },
  async languages() {
    // the card's texts follow the language set for Halyard (config.json)
    for (const [lang, word, file] of [["tr", "Gönder", "24-turkish.png"], ["ar", "إرسال", "25-arabic.png"]]) {
      fs.writeFileSync(path.join(HOME, "config.json"), JSON.stringify({ language: lang }));
      const c = await openCase("lang-" + lang, { to: "+1 555 0101", text: lang === "tr" ? "Yarın 6'da oradayım." : "سأكون هناك غدا الساعة 6." });
      check("languages", lang + ": the card speaks the language", (await evalView("send.textContent")) === word && (await evalView("document.documentElement.lang")) === lang, await evalView("send.textContent"));
      check("languages", lang + ": Not now stays left, Send right", await evalView("notnow.getBoundingClientRect().left < send.getBoundingClientRect().left"));
      modelSees["lang-" + lang] = resultText(c.draft);
      await shot(file);
      await closeCase("lang-" + lang);
    }
    fs.rmSync(path.join(HOME, "config.json"));
  },
};
// WhatsApp's own scheduling is one constant in the source (internal/tools/tools.go). Switched off, every message sent
// later takes Halyard's clock: the cases about WhatsApp's way do not apply, and these take the place of their namesakes.
const NATIVE = /^const NativeScheduling = true/m.test(fs.readFileSync(path.join(import.meta.dirname, "../../internal/tools/tools.go"), "utf8"));
if (!NATIVE) {
  for (const n of Object.keys(all)) if (n.startsWith("later-whatsapp")) delete all[n];
  Object.assign(all, {
  async "later-set"() {
    const c = await openCase("later-set", { to: "+1 555 0101", text: "Happy birthday! I'll call you tonight.", ask: "Send Alice happy birthday tomorrow at 9." });
    check("later-set", "Not now, Send later and Send in one row, Send the strongest", await evalView(`(() => { const a = notnow.getBoundingClientRect(), b = sendlater.getBoundingClientRect(), s = send.getBoundingClientRect();
      return a.right <= b.left && b.right <= s.left && Math.abs(a.top - s.top) < 2 && Math.abs(b.top - s.top) < 2 && send.classList.contains("main") && sendlater.classList.contains("quiet"); })()`));
    check("later-set", "Send later is on under Send's gates", await evalView("!sendlater.disabled && !send.disabled"));
    check("later-set", "the model's tool list has no Send later tool, and it is app-only", !c.mcp.modelTools().includes("halyard_card_later") && JSON.stringify(c.mcp.visibility("halyard_card_later")) === '["app"]', c.mcp.modelTools().join(","));
    await openLater();
    check("later-set", "the picker opens inside the card, nothing pressed yet", (await viewState()) === "pick" && (await pipeJSON("schedule.list", {})).length === 0 && (await sentList()).length === 0);
    check("later-set", "the picker says the fixed sentence", (await evalView("document.getElementById('pon').textContent")) === "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running.");
    const [day, time] = localDT(Date.now() + 2 * 3600 * 1000);
    await setPick(day, time);
    await until(() => evalView(`window.__card.pickAt > 0 && document.getElementById('pwhen').textContent.includes(${JSON.stringify(time)})`), 6000, "the moment");
    check("later-set", "right after the moment shows, its button is off (one second, as Send)", await evalView("document.getElementById('pyes').disabled"));
    const words = await evalView("document.getElementById('pwhen').textContent");
    check("later-set", "the moment is written out: weekday, date, time, zone and offset", words.includes(time) && /UTC[+-]\d\d:\d\d/.test(words) && /day/.test(words), words);
    await pickArmed();
    await shot("40-later-picker.png");
    await press("#pyes");
    await until(async () => (await viewState()) === "scheduled", 8000, "scheduled");
    check("later-set", "nothing was sent at the press", (await sentList()).length === 0);
    const st = await pipeJSON("card.state", { id: meta(c).draft_id });
    check("later-set", "the daemon stored it, pressed on the card", st.state === "scheduled" && st.place === "card" && st.schedule, JSON.stringify(st));
    check("later-set", "the card says when, with the fixed sentence", /^Goes out: /.test(await viewStatus()) && (await viewStatus()).includes(time) &&
      (await evalView("document.getElementById('son').textContent")) === "At that time your computer must be on and awake (not asleep), signed in and online, with Halyard running.", await viewStatus());
    check("later-set", "Cancel, Change time and Send now are offered", await evalView("!document.getElementById('srow').hidden && ['scancel','smove','snow'].every((i) => document.getElementById(i).textContent)"));
    await until(async () => await evalMain("window.__host.modelContext.length > 0"), 3000, "model context").catch(() => {});
    const mc = await evalMain("JSON.stringify(window.__host.modelContext)");
    check("later-set", "the model is told it is scheduled, with no value and no text", /pressed Send later/.test(mc) && !mc.includes(meta(c).token) && !/birthday/.test(mc), mc);
    modelSees[PASS + "later-set (card update)"] = mc;
    const r = await direct(c);
    check("later-set", "Send on the same draft after Send later is refused", r.outcome !== "sent" && (await sentList()).length === 0, JSON.stringify(r));
    // Change time
    await until(() => evalView("!document.getElementById('smove').disabled"), 4000, "the buttons");
    await shot("41-later-scheduled.png");
    const first = st.schedule;
    await press("#smove");
    await until(() => evalView("window.__card.state === 'pick' && !!document.getElementById('pwhen').textContent"), 6000, "the picker again");
    const [day2, time2] = localDT(Date.now() + 3 * 3600 * 1000);
    await setPick(day2, time2);
    await pickArmed();
    await press("#pyes");
    await until(async () => (await viewState()) === "scheduled" && (await evalView("window.__card.sched")) !== first, 8000, "a new time");
    const list = await pipeJSON("schedule.list", {});
    const open = list.filter((x) => x.state === "scheduled");
    check("later-set", "changed: one scheduled message, at the new time", open.length === 1 && open[0].id !== first && (await viewStatus()).includes(time2), JSON.stringify(open.map((x) => [x.id, x.send_at])));
    // Cancel
    await until(() => evalView("!document.getElementById('scancel').disabled"), 4000, "the buttons");
    await press("#scancel");
    await done();
    check("later-set", "cancelled at once, said on the card", (await viewStatus()) === "Cancelled. It will not be sent." && (await pipeJSON("schedule.list", {})).filter((x) => x.state === "scheduled").length === 0, await viewStatus());
    check("later-set", "nothing was sent", (await sentList()).length === 0);
    await shot("42-later-cancelled.png");
    await closeCase("later-set");
  },
  async "later-restart-cancel"() {
    // Halyard restarts (an update) while the chat app keeps the card open, and the first card call after it is Cancel:
    // it answers at once and the daemon still writes (review 092, B1: it used to wait for ever for the store's writer)
    const c = await openCase("later-restart-cancel", { to: "+1 555 0101", text: "See you at the station at 8." });
    await scheduleOnCard(Date.now() + 2 * 3600 * 1000);
    await daemon.restart();
    await until(() => evalView("!document.getElementById('scancel').disabled"), 8000, "the buttons");
    const t0 = Date.now();
    await press("#scancel");
    await done();
    check("later-restart-cancel", "Cancel after the restart answers at once, said on the card",
      (await viewStatus()) === "Cancelled. It will not be sent." && Date.now() - t0 < 8000, (Date.now() - t0) + " ms: " + await viewStatus());
    check("later-restart-cancel", "the daemon still answers: no scheduled message is left", (await pipeJSON("schedule.list", {})).length === 0);
    const d = await c.mcp.req("tools/call", { name: "wa_draft_message", arguments: { to: "+1 555 0101", text: "After the restart." } });
    check("later-restart-cancel", "a new draft is made after it (the store's writer is free)", !d.isError, resultText(d));
    check("later-restart-cancel", "nothing was sent", (await sentList()).length === 0);
    await closeCase("later-restart-cancel");
  },
  async "later-reloaded"() {
    // the chat app shows the card again: the value is gone, so it says when and that Halyard's window has the list
    const c = await openCase("later-reloaded", { to: "+1 555 0101", text: "Dinner on Friday?" });
    const [, time] = await scheduleOnCard(Date.now() + 2 * 3600 * 1000);
    await showCase("later-reloaded-again", c.mcp, c.draft, { cards: c.cards });
    check("later-reloaded", "the reloaded card shows the time and no buttons", (await viewState()) === "done" && /^Goes out: /.test(await viewStatus()) && (await viewStatus()).includes(time) &&
      await evalView("document.getElementById('srow').hidden && document.getElementById('row').hidden"), await viewStatus());
    check("later-reloaded", "it says in one sentence that Halyard's window has the list", /Halyard's window: it has the list/.test(await evalView("document.getElementById('snote').textContent")), await evalView("document.getElementById('snote').textContent"));
    check("later-reloaded", "still scheduled, nothing sent", (await pipeJSON("schedule.list", {})).length === 1 && (await sentList()).length === 0);
    await shot("46-later-reloaded.png");
    await closeCase("later-reloaded");
  },
  });
}

fs.mkdirSync(SHOTS, { recursive: true });
fs.mkdirSync(SETUP_SHOTS, { recursive: true });
let exitCode = 0;
try {
  for (const [name, fn] of Object.entries(all)) {
    if (want.length && !want.includes(name)) continue;
    try { await fn(); } catch (e) { check(name, "case ran", false, e.message); await closeCase(name); }
    for (const f of cleanups.splice(0)) await f().catch(() => {}); // undo what a failed case left switched
  }
  if (!SINGLE_ALL) {
    // the short pass: a few cases again with one halyard-mcp, as an AI app that starts the server once
    single = true; PASS = "single:";
    for (const name of SHORT_SINGLE) {
      if (want.length && !want.includes(name)) continue;
      try { await all[name](); } catch (e) { check(name, "case ran", false, e.message); await closeCase(name); }
      for (const f of cleanups.splice(0)) await f().catch(() => {});
    }
  }
} finally {
  ws.close(); chrome.kill(); server.close();
  for (const c of cases.values()) c.kill();
  await daemon.stop();
  await sleep(500);
  try { fs.rmSync(TMP, { recursive: true, force: true }); } catch {}
}
const failed = results.filter((r) => !r.pass).length;
fs.writeFileSync(path.join(SHOTS, "results.json"), JSON.stringify({ when: new Date().toISOString(), passed: results.length - failed, failed, results }, null, 2));
fs.writeFileSync(path.join(SHOTS, "model-sees.json"), JSON.stringify(modelSees, null, 2));
console.log(`${results.length - failed} passed, ${failed} failed`);
process.exit(failed ? 1 : exitCode);
