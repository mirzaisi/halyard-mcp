// Runs app/window/bridge.js against a fake web view and page and prints one JSON line: the drawn report and the
// guard on a draft handed to the open window (window.__hyOpen). No window opens.
// usage: node front_check.js <bridge.js>
'use strict';
const fs = require('fs');
const vm = require('vm');
const code = fs.readFileSync(process.argv[2], 'utf8');

const posted = [];
const handlers = {};
let observer = null;
const line = { removed: false, remove() { this.removed = true; } };
const app = { childElementCount: 0 };
const document = {
  activeElement: null,
  getElementById: (id) => (id === 'app' ? app : id === 'hy-opening' && !line.removed ? line : null),
};
class MutationObserver { constructor(f) { this.f = f; observer = this; } observe(t, o) { this.t = t; this.o = o; } disconnect() { this.off = true; } }
const location = { hash: '' };
const window = {
  chrome: { webview: { postMessage: (m) => posted.push(m) } },
  addEventListener: (t, f) => { (handlers[t] = handlers[t] || []).push(f); },
};
let now = 1000000;
const FakeDate = { now: () => now };
vm.runInNewContext(code, { window, document, location, MutationObserver, setTimeout: (f) => f(), JSON, Map, Set, Promise, Date: FakeDate, Object, String, Array });

const reqs = () => posted.filter((m) => m.startsWith('{')).map((m) => JSON.parse(m));
const answer = (data) => { const r = reqs(); window.__hyReply({ id: r[r.length - 1].id, ok: true, data }); };
const ID1 = '0123456789abcdef0123456789abcdef', ID2 = 'fedcba9876543210fedcba9876543210';

(async () => {
  const out = {};
  // nothing reported before the page drew; once #app holds the screen: reported once, the line is gone
  out.before = posted.includes('halyard:drawn');
  app.childElementCount = 1;
  observer.f([]); observer.f([]);
  out.drawn = posted.filter((m) => m === 'halyard:drawn').length;
  out.lineGone = line.removed;
  out.observerOff = !!observer.off;

  // a refused id goes nowhere
  out.bad = await window.__hyOpen('../settings');
  out.badHash = location.hash;
  // nothing open: it goes to the draft
  out.first = await window.__hyOpen(ID1);
  out.firstHash = location.hash;
  // the same draft again: it is there
  out.same = await window.__hyOpen(ID1);
  // another draft while the open one still waits: the open one stays
  let p = window.__hyOpen(ID2);
  answer([{ id: ID1, state: 'pending' }, { id: ID2, state: 'pending' }]);
  out.waiting = await p;
  out.waitingHash = location.hash;
  // the open one ended: it goes to the new one
  p = window.__hyOpen(ID2);
  answer([{ id: ID1, state: 'sent' }, { id: ID2, state: 'pending' }]);
  out.ended = await p;
  out.endedHash = location.hash;
  // the person pressed a key a moment ago: no jump
  location.hash = 'screen=home';
  for (const f of handlers.keydown || []) f({});
  out.typing = await window.__hyOpen(ID1);
  now += 3001;
  // a text field has the focus: no jump
  document.activeElement = { tagName: 'TEXTAREA' };
  out.field = await window.__hyOpen(ID1);
  document.activeElement = { tagName: 'BUTTON' };
  out.idle = await window.__hyOpen(ID1);
  out.idleHash = location.hash;
  process.stdout.write(JSON.stringify(out));
})();
