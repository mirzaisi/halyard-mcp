// Runs app/window/bridge.js against a fake web view and prints one JSON line with what it saw.
// usage: node bridge_check.js <bridge.js>
'use strict';
const fs = require('fs');
const vm = require('vm');
const code = fs.readFileSync(process.argv[2], 'utf8');

const posted = [];
const listeners = [];
const window = {
  chrome: { webview: { postMessage: (m) => posted.push(m) } },
  addEventListener: (t) => listeners.push(t),
};
vm.runInNewContext(code, { window, JSON, Map, Set, Promise, Date, Object });

(async () => {
  const out = { ready: posted[0] === 'wails:runtime:ready', listeners, hasBridge: typeof window.HYBridge === 'function' };
  const src = window.HYBridge();
  out.same = src === window.HYBridge();
  const reply = (r) => window.__hyReply(r);
  const lastReq = () => JSON.parse(posted[posted.length - 1]);

  // A failed state call falls back to a whole "stopped" state.
  let p = src.state();
  reply({ id: lastReq().id, ok: false, error: { code: 'internal' } });
  out.stopped = (await p).daemon.state;

  // A data call passes the data through.
  p = src.drafts();
  reply({ id: lastReq().id, ok: true, data: [{ id: 'd1' }] });
  out.drafts = (await p).length;

  // A not-available call gives the page's empty value.
  p = src.chats();
  reply({ id: lastReq().id, ok: false, error: { code: 'not_available' } });
  out.chats = (await p).length;

  // send passes the id and the shown hash, and returns the native answer.
  p = src.send('d1', 'h1');
  const sreq = lastReq();
  out.sendOp = sreq.op + ':' + sreq.params.id + ':' + sreq.params.hash;
  reply({ id: sreq.id, ok: true, data: { ok: false, error: 'not_pending', reason: 'declined' } });
  out.send = (await p).reason;

  // confirm sends the owner action and its params, and returns the native answer.
  p = src.confirm('reading.resume', {});
  const creq = lastReq();
  out.confirmOp = creq.op + ':' + creq.params.action;
  reply({ id: creq.id, ok: true, data: { ok: true } });
  out.confirm = String((await p).ok);

  // An {ok,error} call that fails at the native side keeps the code.
  p = src.pause();
  reply({ id: lastReq().id, ok: false, error: { code: 'stopped' } });
  out.pause = (await p).error;

  // A reply with an unknown id is ignored; the right one still arrives.
  p = src.drafts();
  const id = lastReq().id;
  reply({ id: id + 100, ok: true, data: [1, 2, 3] });
  reply({ id, ok: true, data: [] });
  out.ignored = (await p).length;

  // watch asks the native side once and gets events.
  const seen = [];
  const off = src.watch((e) => seen.push(e.type));
  src.watch(() => {});
  out.watchCalls = posted.filter((m) => m.startsWith('{') && JSON.parse(m).op === 'watch').length;
  window.__hyEvent({ type: 'draft.new', id: 'd2' });
  off();
  window.__hyEvent({ type: 'state' });
  out.events = seen.join(',');

  // Every op the bridge sends.
  out.ops = [...new Set(posted.filter((m) => m.startsWith('{')).map((m) => JSON.parse(m).op))].sort();
  process.stdout.write(JSON.stringify(out) + '\n');
})();
