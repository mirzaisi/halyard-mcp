// What every Halyard card in the chat shares: the MCP Apps messages with the host (ext-apps specification 2026-01-26).
// halyard-mcp puts this file into each page where the page says so (internal/card, Page and SetupPage): one source,
// no build step. A page calls HyCard.start once, after its own functions exist.
const HyCard = (() => {
  "use strict";
  const PROTOCOL = "2026-01-26";
  let nextId = 1;
  const pending = new Map();
  function post(msg) { window.parent.postMessage(Object.assign({ jsonrpc: "2.0" }, msg), "*"); }
  function request(method, params, ms = 20000) {
    const id = nextId++;
    post({ id, method, params });
    return new Promise((resolve, reject) => {
      const t = setTimeout(() => { pending.delete(id); reject(new Error("timeout")); }, ms);
      pending.set(id, { resolve: (v) => { clearTimeout(t); resolve(v); }, reject: (e) => { clearTimeout(t); reject(e); } });
    });
  }
  function notify(method, params) { post({ method, params }); }
  const fill = (s, v) => String(s).replace(/\{(\w+)\}/g, (m, k) => (k in v ? String(v[k]) : m));
  function theme(ctx) {
    const t = ctx && ctx.theme;
    if (t === "dark" || t === "light") document.documentElement.dataset.theme = t;
  }
  if (matchMedia("(prefers-color-scheme: dark)").matches) document.documentElement.dataset.theme = "dark";

  // h: result(params) for the tool's result, cancelled(), resize() on every size change, notStarted() when the host
  // never answered ui/initialize. appName names the card to the host.
  function start(appName, h) {
    window.addEventListener("message", (ev) => {
      if (ev.source !== window.parent) return; // only the host frame
      const m = ev.data;
      if (!m || m.jsonrpc !== "2.0") return;
      if (m.id !== undefined && !m.method) { // a response
        const p = pending.get(m.id); if (!p) return; pending.delete(m.id);
        if (m.error) p.reject(new Error(m.error.message || "error")); else p.resolve(m.result);
        return;
      }
      switch (m.method) {
        case "ui/notifications/tool-input": break; // the model's arguments; a card shows only what Halyard gives it
        case "ui/notifications/tool-result": if (h.result) h.result(m.params || {}); break;
        case "ui/notifications/tool-cancelled": if (h.cancelled) h.cancelled(); break;
        case "ui/notifications/host-context-changed": theme(m.params); break;
        case "ui/resource-teardown": post({ id: m.id, result: {} }); break;
        case "ping": post({ id: m.id, result: {} }); break;
        default: if (m.id !== undefined) post({ id: m.id, error: { code: -32601, message: "method not found" } });
      }
    });
    let lastH = 0;
    new ResizeObserver(() => {
      if (h.resize) h.resize();
      const ht = Math.ceil(document.documentElement.getBoundingClientRect().height);
      if (ht !== lastH) { lastH = ht; notify("ui/notifications/size-changed", { width: Math.ceil(document.documentElement.scrollWidth), height: ht }); }
    }).observe(document.documentElement);
    request("ui/initialize", { protocolVersion: PROTOCOL, appInfo: { name: appName, version: "1.0.0" }, appCapabilities: {} })
      .then((res) => { theme(res && res.hostContext); notify("ui/notifications/initialized", {}); })
      .catch(() => { if (h.notStarted) h.notStarted(); });
  }
  return { request, notify, fill, start };
})();
