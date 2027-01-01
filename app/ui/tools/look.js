#!/usr/bin/env node
/* Pictures of the window page with the made-up data, for looking at a change (docs/APP_UI.md, "What only a rendered
 * look can confirm"). Needs a Chromium-family browser (tools/browser.js finds one); no package, no network.
 *   node app/ui/tools/look.js --out <folder> [--only home,chats] [--theme light|dark|both] [--lang en]
 *                             [--size 1120x780] [--zoom 1.5] [--hash "#screen=..." --name shot]
 * A --hash with its own lang=<code> is shown in that language (--lang is then not added).
 * Writes <folder>/<name>-<theme>.png for each named screen below (or one picture of --hash). */
'use strict';
const path = require('path'), B = require('./browser.js');

const SHOTS = [
  ['setup-welcome', '#screen=setup&step=welcome&fresh'],
  ['setup-link', '#screen=setup&step=link&fresh'],
  ['setup-client', '#screen=setup&step=client&fresh'],
  ['setup-chats', '#screen=setup&step=chats&fresh'],
  ['setup-start', '#screen=setup&step=start&fresh'],
  ['setup-done', '#screen=setup&step=done'],
  ['home', '#screen=home'],
  ['chats', '#screen=chats'],
  ['approvals', '#screen=approvals'],
  ['approval', '#screen=approval&id=d1'],
  ['reads', '#screen=reads'],
  ['settings', '#screen=settings'],
];

(async () => {
  const arg = (k, d) => { const i = process.argv.indexOf('--' + k); return i > 0 ? process.argv[i + 1] : d; };
  const out = arg('out'), only = arg('only', ''), theme = arg('theme', 'both'), lang = arg('lang', 'en'), hash = arg('hash', '');
  const [w, h] = arg('size', '1120x780').split('x').map(Number), zoom = Number(arg('zoom', '1'));
  if (!out) { console.log('usage: node app/ui/tools/look.js --out <folder> [--only a,b] [--theme light|dark|both] [--lang en] [--size WxH] [--zoom 1.5] [--hash "#..."]'); process.exit(2); }
  const exe = B.find();
  if (!exe) { console.log('no Chromium, Chrome or Edge found; set HALYARD_BROWSER'); process.exit(2); }
  const page = await B.open(exe);
  const list = hash ? [[arg('name', 'shot'), hash]] : SHOTS.filter(([n]) => !only || only.split(',').includes(n));
  let n = 0;
  try {
    for (const [name, at] of list) for (const th of theme === 'both' ? ['light', 'dark'] : [theme]) {
      // a --hash that names its own language keeps it (appended, --lang's default would win: the last one counts)
      const own = /[#&]lang=/.test(at) ? '' : '&lang=' + lang;
      await page.show(at + own + '&theme=' + th, { width: w, height: h, zoom, settle: 600 });
      await page.shot(path.join(out, name + '-' + th + '.png'));
      n++;
    }
  } finally { await page.close(); }
  if (page.errors.length) { console.log('page errors: ' + page.errors.join(' | ')); process.exit(1); }
  console.log('wrote ' + n + ' pictures to ' + out);
  process.exit(0);
})().catch((e) => { console.log(String(e && e.stack || e)); process.exit(1); });
