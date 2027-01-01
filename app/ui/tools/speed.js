#!/usr/bin/env node
/* The window page's speed, measured in a real headless browser (tools/browser.js). Node only, no packages, no network.
 *   node app/ui/tools/speed.js [latency.json]        (from the repo root)
 * The page runs on the made-up source (demo.js), wrapped so that every call answers after the time the real daemon
 * takes for it: by default the warm middle values measured by internal/stress TestWindowSpeed on a 340,000-message
 * archive; a JSON file {op: ms} replaces them. While a history load runs, history() answers "loading" with numbers
 * that change only every 30 s, as during a slow load.
 * It prints, for each screen reached from the bar, on the first visit and on the visit again: the time from the press
 * to the first visible change (feedback) and to the new screen drawn and painted, the long tasks (over 50 ms) on the
 * way; then the page's own work while it stands idle on Home for 20 s (main-thread time per second, and the source
 * calls), visible and hidden.
 * The browser: as tools/browser.js finds it; none found: it says so and ends with 0. */
'use strict';
const fs = require('fs');
const { find, open } = require('./browser.js');

// warm p50 of the window's operations in ms (internal/stress TestWindowSpeed, before the window-speed job)
const BEFORE = { state: 25, drafts: 21, stats: 278, history: 273, chats: 322, aiReads: 61, card: 1, clients: 1, snippet: 1 };
const lat = process.argv[2] ? JSON.parse(fs.readFileSync(process.argv[2], 'utf8')) : BEFORE;

const inject = (L) => `(() => {
  const L = ${JSON.stringify(L)};
  window.__hyCalls = {}; window.__hyLong = []; window.__hyHidden = false;
  try { new PerformanceObserver((l) => { for (const e of l.getEntries()) window.__hyLong.push(e.duration); }).observe({ type: 'longtask', buffered: true }); } catch (_) {}
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => window.__hyHidden });
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (window.__hyHidden ? 'hidden' : 'visible') });
  window.__hySetHidden = (v) => { window.__hyHidden = v; document.dispatchEvent(new Event('visibilitychange')); };
  const t0 = Date.now();
  window.HYBridge = () => {
    const d = window.HYDemo({}), out = {};
    for (const k of Object.keys(d)) {
      const v = d[k];
      if (typeof v !== 'function' || k === 'watch') { out[k] = v; continue; }
      out[k] = (...a) => {
        window.__hyCalls[k] = (window.__hyCalls[k] || 0) + 1;
        return new Promise((r) => setTimeout(r, L[k] || 0)).then(() => k === 'history'
          ? { state: 'loading', pct: 40, messages: 340000 + 1000 * Math.floor((Date.now() - t0) / 30000), chats: 366, oldest_at: t0 - 86400000 * 900 }
          : v.apply(d, a));
      };
    }
    return out;
  };
})();`;

// one press on the bar's button i, measured inside the page
const press = (i) => `(async () => {
  const b = document.querySelectorAll('.s-nav button')[${i}], app = document.getElementById('app'), before = app.firstChild;
  const long0 = window.__hyLong.length;
  let fb = 0;
  const mo = new MutationObserver(() => { if (!fb) fb = performance.now(); });
  mo.observe(document.querySelector('.s-nav'), { attributes: true, subtree: true });
  mo.observe(document.getElementById('main') || app, { attributes: true });
  const t0 = performance.now();
  b.click();
  await new Promise((res) => { const check = () => (app.firstChild !== before ? res() : requestAnimationFrame(check)); check(); });
  await new Promise((r) => requestAnimationFrame(() => setTimeout(r, 0)));
  const t2 = performance.now();
  mo.disconnect();
  const longs = window.__hyLong.slice(long0);
  return { label: b.textContent.trim(), paint: t2 - t0, feedback: (fb || t2) - t0, longs: longs.length, longMs: longs.reduce((a, x) => a + x, 0) };
})()`;

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const fmt = (x) => x.toFixed(0).padStart(6);

async function idle(page, secs, hidden) {
  await page.eval(`window.__hySetHidden(${hidden}); window.__hyCalls = {}; true`);
  const m = async () => Object.fromEntries((await page.cmd('Performance.getMetrics')).metrics.map((x) => [x.name, x.value]));
  const a = await m(), t = Date.now();
  await wait(secs * 1000);
  const b = await m(), wall = (Date.now() - t) / 1000;
  const calls = await page.eval('JSON.stringify(window.__hyCalls)');
  await page.eval('window.__hySetHidden(false); true');
  return { cpu: (100 * (b.TaskDuration - a.TaskDuration)) / wall, script: (1000 * (b.ScriptDuration - a.ScriptDuration)) / wall, layouts: b.LayoutCount - a.LayoutCount,
    styles: b.RecalcStyleCount - a.RecalcStyleCount, calls };
}

(async () => {
  const exe = find();
  if (!exe) { console.log('speed: no Chromium-family browser found; skipped'); return; }
  const page = await open(exe);
  try {
    await page.cmd('Performance.enable');
    await page.cmd('Page.addScriptToEvaluateOnNewDocument', { source: inject(lat) });
    await page.show('#screen=home', { motion: true, settle: 1500 });
    console.log('latencies (ms): ' + JSON.stringify(lat));
    console.log('press on the bar        first visit: feedback painted   again: feedback painted   long tasks (ms)');
    const order = [2, 1, 3, 4, 0, 2, 1, 3, 4, 0];   // chats, approvals, reads, settings, home, twice
    const per = {};
    for (const i of order) {
      const r = await page.eval(press(i));
      (per[r.label] = per[r.label] || []).push(r);
      await wait(400);
    }
    for (const [label, rs] of Object.entries(per)) {
      const a = rs[0], z = rs[rs.length - 1], longs = rs.reduce((n, r) => n + r.longs, 0), longMs = rs.reduce((n, r) => n + r.longMs, 0);
      console.log(label.padEnd(22) + '        ' + fmt(a.feedback) + ' ' + fmt(a.paint) + '            ' + fmt(z.feedback) + ' ' + fmt(z.paint) + '    ' + String(longs).padStart(3) + ' (' + longMs.toFixed(0) + ')');
    }
    await page.show('#screen=home', { motion: true, settle: 1000 });
    const v = await idle(page, 20, false), h = await idle(page, 20, true);
    for (const [k, x] of [['idle on Home, visible', v], ['idle on Home, hidden', h]]) {
      console.log(`${k}: main thread ${x.cpu.toFixed(2)} % (script ${x.script.toFixed(1)} ms/s), ${x.layouts} layouts, ${x.styles} style passes, calls ${x.calls}`);
    }
    if (page.errors.length) { console.log('page errors: ' + page.errors.join(' | ')); process.exitCode = 1; }
  } finally {
    await page.close();
  }
})().catch((e) => { console.error(e); process.exitCode = 1; });
