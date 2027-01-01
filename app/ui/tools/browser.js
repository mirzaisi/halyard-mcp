/* A headless browser for the window page, with no package: a Chromium-family browser driven over the Chrome DevTools
 * Protocol with Node's own WebSocket and fetch (Node 22 or later). Used by tools/check.js (layout and keyboard checks
 * that only a real layout engine can answer) and tools/look.js (pictures of every state).
 *
 * The browser: HALYARD_BROWSER if set, else Playwright's own Chromium (its download cache), else an installed Chrome or
 * Edge. None found: find() returns '' and the callers say they skipped.
 * The page is served from app/ui on 127.0.0.1 with a random port, only while a run lasts, only files inside app/ui
 * (the window itself never opens a port; this server only stands in for the window's embedded assets). The browser
 * gets a new empty profile in the temp folder, removed at the end. Nothing goes to the network. */
'use strict';
const fs = require('fs'), path = require('path'), os = require('os'), http = require('http'), { spawn } = require('child_process');
const UI = path.resolve(__dirname, '..');

function newest(dir, prefix, rel) {
  try {
    const hits = fs.readdirSync(dir).filter((d) => d.startsWith(prefix)).sort((a, b) => Number(b.split('-').pop()) - Number(a.split('-').pop()));
    for (const d of hits) { const p = path.join(dir, d, ...rel); if (fs.existsSync(p)) return p; }
  } catch (_) { /* no cache */ }
  return '';
}
/** The browser to use, or '' when there is none. */
function find() {
  if (process.env.HALYARD_BROWSER) return fs.existsSync(process.env.HALYARD_BROWSER) ? process.env.HALYARD_BROWSER : '';
  const home = os.homedir(), caches = [
    process.env.PLAYWRIGHT_BROWSERS_PATH, path.join(process.env.LOCALAPPDATA || path.join(home, 'AppData', 'Local'), 'ms-playwright'),
    path.join(home, 'Library', 'Caches', 'ms-playwright'), path.join(home, '.cache', 'ms-playwright')].filter(Boolean);
  for (const c of caches) {
    const p = newest(c, 'chromium-', ['chrome-win64', 'chrome.exe']) || newest(c, 'chromium-', ['chrome-win', 'chrome.exe']) ||
      newest(c, 'chromium-', ['chrome-linux', 'chrome']) || newest(c, 'chromium-', ['chrome-linux64', 'chrome']) ||
      newest(c, 'chromium-', ['chrome-mac', 'Chromium.app', 'Contents', 'MacOS', 'Chromium']);
    if (p) return p;
  }
  const pf = [process.env['ProgramFiles(x86)'], process.env.ProgramFiles, process.env.LOCALAPPDATA].filter(Boolean);
  const known = pf.flatMap((d) => [path.join(d, 'Google', 'Chrome', 'Application', 'chrome.exe'), path.join(d, 'Microsoft', 'Edge', 'Application', 'msedge.exe')])
    .concat(['/usr/bin/chromium', '/usr/bin/chromium-browser', '/usr/bin/google-chrome', '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome']);
  return known.find((p) => fs.existsSync(p)) || '';
}

const TYPES = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };
function serve() {
  return new Promise((resolve, reject) => {
    const server = http.createServer((req, res) => {
      const rel = decodeURIComponent(new URL(req.url, 'http://x').pathname).replace(/^\/+/, '') || 'index.html';
      const file = path.resolve(UI, rel);
      if (!file.startsWith(UI + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) { res.writeHead(404); res.end(); return; }
      res.writeHead(200, { 'content-type': TYPES[path.extname(file)] || 'application/octet-stream', 'cache-control': 'no-store' });
      res.end(fs.readFileSync(file));
    });
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => resolve(server));
  });
}

const wait = (ms) => new Promise((r) => setTimeout(r, ms));

/** Starts the browser and the server. Returns a page object; close() ends both and removes the profile. */
async function open(exe) {
  const server = await serve(), base = 'http://127.0.0.1:' + server.address().port + '/index.html';
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'halyard-look-'));
  const args = ['--remote-debugging-port=0', '--user-data-dir=' + profile, '--no-first-run', '--no-default-browser-check', '--disable-extensions',
    '--disable-background-networking', '--disable-component-update', '--disable-sync', '--force-color-profile=srgb', '--lang=en-US', 'about:blank'];
  if (!/headless-shell/.test(exe)) args.unshift('--headless=new');
  const proc = spawn(exe, args, { stdio: 'ignore', windowsHide: true });
  const gone = new Promise((r) => proc.once('exit', r));
  let port = 0;
  for (let i = 0; i < 150 && !port; i++) {
    await wait(100);
    try { port = Number(fs.readFileSync(path.join(profile, 'DevToolsActivePort'), 'utf8').split(/\r?\n/)[0]); } catch (_) { /* not yet */ }
  }
  const end = async () => {
    try { proc.kill(); } catch (_) { /* gone */ }
    server.closeAllConnections(); server.close();
    await Promise.race([gone, wait(5000)]);           // the profile can be removed only once the browser let go of it
    for (let i = 0; i < 20; i++) { try { fs.rmSync(profile, { recursive: true, force: true }); break; } catch (_) { await wait(250); } }
  };
  if (!port) { await end(); throw new Error('the browser did not start: ' + exe); }
  let ws;
  try {
    const list = await (await fetch('http://127.0.0.1:' + port + '/json/list', { signal: AbortSignal.timeout(5000) })).json();
    const target = list.find((t) => t.type === 'page');
    ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((r, j) => { ws.onopen = r; ws.onerror = () => j(new Error('no DevTools connection')); setTimeout(() => j(new Error('no DevTools connection in 5 s')), 5000); });
  } catch (e) { await end(); throw e; }
  let seq = 0;
  const pending = new Map(), errors = [];
  ws.onmessage = (m) => {
    const x = JSON.parse(m.data);
    if (x.id && pending.has(x.id)) { const p = pending.get(x.id); pending.delete(x.id); if (x.error) p.j(new Error(x.error.message)); else p.r(x.result); }
    if (x.method === 'Runtime.exceptionThrown') errors.push(x.params.exceptionDetails.exception ? x.params.exceptionDetails.exception.description : x.params.exceptionDetails.text);
  };
  // every call has 15 s; a browser that stops answering fails the run instead of holding it
  const cmd = (method, params) => new Promise((r, j) => {
    const id = ++seq, t = setTimeout(() => { pending.delete(id); j(new Error('no answer to ' + method)); }, 15000);
    pending.set(id, { r: (v) => { clearTimeout(t); r(v); }, j: (e) => { clearTimeout(t); j(e); } });
    ws.send(JSON.stringify({ id, method, params: params || {} }));
  });
  await cmd('Page.enable'); await cmd('Runtime.enable');
  const evaluate = async (expr) => {
    const r = await cmd('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error('page: ' + (r.exceptionDetails.exception ? r.exceptionDetails.exception.description : r.exceptionDetails.text));
    return r.result.value;
  };
  const until = async (expr, ms) => { for (let t = 0; t < (ms || 5000); t += 50) { if (await evaluate(expr)) return true; await wait(50); } return false; };
  const page = {
    errors, cmd, eval: evaluate, until,
    /** Opens a hash of the page in a fresh document at a window size; zoom 1.5 is 150 % text size. Reduced motion
     * keeps pictures still unless motion: true. Waits until the screen has its title. */
    async show(hash, o) {
      const z = (o && o.zoom) || 1, w = (o && o.width) || 1120, h = (o && o.height) || 780;
      await cmd('Emulation.setDeviceMetricsOverride', { width: Math.round(w / z), height: Math.round(h / z), deviceScaleFactor: z * ((o && o.scale) || 1), mobile: false });
      await cmd('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: o && o.motion ? 'no-preference' : 'reduce' },
        { name: 'prefers-color-scheme', value: o && o.dark ? 'dark' : 'light' }] });
      await cmd('Page.navigate', { url: 'about:blank' });
      await until('document.readyState === "complete"', 3000);
      await cmd('Page.navigate', { url: base + (hash.startsWith('#') ? hash : '#' + hash) });
      await until('!!(document.querySelector("#app h1") && document.readyState === "complete")', 5000);
      await wait((o && o.settle) || 250);
    },
    async shot(file) {
      const r = await cmd('Page.captureScreenshot', { format: 'png' });
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, Buffer.from(r.data, 'base64'));
    },
    async key(key, shift) {
      const code = { Tab: 9, Enter: 13, ' ': 32, ArrowDown: 40, ArrowUp: 38, Home: 36, End: 35, Escape: 27 }[key] || 0;
      const base = { key, code: key === ' ' ? 'Space' : key, windowsVirtualKeyCode: code, modifiers: shift ? 8 : 0 };
      await cmd('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...base });
      if (key === ' ' || key === 'Enter') await cmd('Input.dispatchKeyEvent', { type: 'char', text: key === ' ' ? ' ' : '\r', ...base });
      await cmd('Input.dispatchKeyEvent', { type: 'keyUp', ...base });
      await wait(30);
    },
    // the browser closes itself and all its processes; killing is only the fallback
    /** One turn of the mouse wheel at a point of the page (CSS px). */
    async wheel(x, y, dy) {
      await cmd('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
      await cmd('Input.dispatchMouseEvent', { type: 'mouseWheel', x, y, deltaX: 0, deltaY: dy });
      await wait(40);
    },
    /** A slow press: the key goes down, stays down for ms, and comes up at the same point. */
    async hold(x, y, ms) {
      await cmd('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
      await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 });
      await wait(ms);
      await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 });
    },
    async click(x, y) {
      for (const type of ['mousePressed', 'mouseReleased']) await cmd('Input.dispatchMouseEvent', { type, x, y, button: 'left', clickCount: 1 });
      await wait(40);
    },
    async close() {
      try { await Promise.race([cmd('Browser.close'), wait(3000)]); } catch (_) { /* closing drops the connection */ }
      try { ws.close(); } catch (_) { /* closed */ }
      await end();
    },
  };
  return page;
}

module.exports = { find, open };
