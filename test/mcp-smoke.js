// Drives halyard-mcp.exe over stdio JSON-RPC and prints tool outputs.
// usage: node mcp-smoke.js <halyard-mcp.exe> <HALYARD_HOME> <calls.json>
const { spawn } = require('child_process');
const fs = require('fs');
const [exe, home, callsFile] = process.argv.slice(2);
const calls = JSON.parse(fs.readFileSync(callsFile, 'utf8'));
const p = spawn(exe, [], { env: { ...process.env, HALYARD_HOME: home } });
let buf = '';
const pending = new Map();
p.stdout.on('data', d => {
  buf += d.toString('utf8');
  let i;
  while ((i = buf.indexOf('\n')) >= 0) {
    const line = buf.slice(0, i); buf = buf.slice(i + 1);
    if (!line.trim()) continue;
    const msg = JSON.parse(line);
    if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
  }
});
p.stderr.on('data', d => process.stderr.write(d));
let id = 0;
const rpc = (method, params) => new Promise(res => { const n = ++id; pending.set(n, res); p.stdin.write(JSON.stringify({ jsonrpc: '2.0', id: n, method, params }) + '\n'); });
(async () => {
  const init = await rpc('initialize', { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'smoke', version: '0' } });
  console.log('server:', JSON.stringify(init.result.serverInfo), 'instructions:', (init.result.instructions || '').length, 'chars');
  p.stdin.write(JSON.stringify({ jsonrpc: '2.0', method: 'notifications/initialized' }) + '\n');
  const tl = await rpc('tools/list', {});
  console.log('tools:', tl.result.tools.map(t => t.name + (t.annotations && t.annotations.readOnlyHint ? '(ro)' : '')).join(', '));
  if (process.env.SHOW_SCHEMA) console.log(JSON.stringify(tl.result.tools.find(t => t.name === 'wa_read').inputSchema));
  for (const [name, args] of calls) {
    const r = await rpc('tools/call', { name, arguments: args });
    const out = r.error ? 'RPC ERROR ' + JSON.stringify(r.error) : (r.result.isError ? '[isError] ' : '') + r.result.content.map(c => c.text).join('\n');
    console.log(`\n### ${name} ${JSON.stringify(args)}\n${out}`);
  }
  p.kill();
})();
