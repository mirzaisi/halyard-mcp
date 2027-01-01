/* Halyard app window: start. Reads options from the URL hash so every screen and state opens directly.
 * Hash keys (docs/APP_UI.md lists every screen and state):
 *   screen=home|approvals|approval|chats|reads|settings|setup   step=welcome|link|history|chats|client|done   id=<draft id>
 *   view=chat|client (screen=reads: the read log by chat or by AI client; none: newest first)
 *   state=<scenario>   data=normal|long|rtl|emoji|hostile|empty|tags   refuse=declined|replaced|chat_removed|used   lang=<code in locales/app>   theme=light|dark   fresh (first run)
 * The real window passes a bridge as window.HYBridge; without it the made-up source is used. */
(function () {
  'use strict';
  const root = document.getElementById('app');
  const KNOBS = ['data', 'state', 'refuse', 'outcome', 'fresh'];
  const STICKY = ['lang', 'theme', 'data', 'state', 'refuse', 'outcome', 'fresh'];
  let source = null, made = '';

  const parse = () => {
    const o = {};
    for (const part of location.hash.replace(/^#/, '').split('&')) {
      if (!part) continue;
      const i = part.indexOf('='), k = decodeURIComponent(i < 0 ? part : part.slice(0, i)), v = i < 0 ? '1' : decodeURIComponent(part.slice(i + 1));
      if (/^[a-z]{1,12}$/.test(k) && v.length <= 64) o[k] = v;
    }
    return o;
  };
  const write = (o) => Object.entries(o).filter(([, v]) => v !== '' && v !== undefined && v !== null)
    .map(([k, v]) => encodeURIComponent(k) + (v === '1' && k === 'fresh' ? '' : '=' + encodeURIComponent(v))).join('&');

  function nav(params) {
    const cur = parse(), next = {};
    for (const k of STICKY) if (cur[k]) next[k] = cur[k];
    if (!('screen' in params)) { for (const k of ['screen', 'step', 'id']) if (cur[k]) next[k] = cur[k]; }
    Object.assign(next, params);
    if (next.screen === 'home' && next.fresh) delete next.fresh;
    location.hash = write(next);
  }

  function show() {
    const o = parse();
    // lang=<code> from locales/app picks a language; none (or an unknown one) follows the system's languages
    const lang = window.HY.useLang(o.lang, window.HY.systemLangs());
    document.documentElement.lang = lang;
    document.documentElement.setAttribute('dir', window.HY.info(lang).dir);
    const dark = o.theme ? o.theme === 'dark' : !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
    root.setAttribute('data-theme', dark ? 'dark' : 'light');
    const layer = document.getElementById('layer');
    if (layer) layer.setAttribute('data-theme', dark ? 'dark' : 'light');
    const key = KNOBS.map((k) => o[k] || '').join('|');
    if (!source || key !== made) {
      made = key;
      source = window.HYBridge ? window.HYBridge() : window.HYDemo({ data: o.data, state: o.state, refuse: o.refuse, outcome: o.outcome, setupDone: !o.fresh });
    }
    window.HYApp.show(source, { screen: o.screen || '', step: o.step || '', id: o.id || '', view: o.view || '', state: o.state || '', theme: o.theme || '', lang: o.lang && window.HY.info(o.lang).code === o.lang ? o.lang : '' }, nav);
  }
  window.addEventListener('hashchange', show);
  window.addEventListener('languagechange', () => { if (!parse().lang) show(); });
  if (window.matchMedia) {
    const m = window.matchMedia('(prefers-color-scheme: dark)');
    if (m.addEventListener) m.addEventListener('change', () => { if (!parse().theme) show(); });
  }
  show();
})();
