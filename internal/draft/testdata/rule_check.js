// Runs the hidden-character rule of app/ui/core.js (the lines between its markers, which the Send card carries
// unchanged) on the strings in a JSON file and prints, for each, [boxes, joiners between letters, joiners in all,
// visible characters, many joiners]. internal/draft's TestRuleMatchesCoreJS compares this with the Go rule.
//   node rule_check.js <core.js> <strings.json>
'use strict';
const fs = require('fs'), vm = require('vm');
const core = fs.readFileSync(process.argv[2], 'utf8').replace(/\r\n/g, '\n');
const b = '// ---- hidden-character rule: begin', e = '// ---- hidden-character rule: end';
const i = core.indexOf(b), j = core.indexOf(e);
if (i < 0 || j < i) throw new Error('core.js has no hidden-character block');
const R = vm.runInNewContext(core.slice(i, j) + '\n({ HIDDEN, benign, joiners, manyJoiners });', {});
const out = JSON.parse(fs.readFileSync(process.argv[3], 'utf8')).map((s) => {
  let boxes = 0;
  for (const m of s.matchAll(R.HIDDEN)) if (!R.benign(s, m.index, m[0])) boxes++;
  const k = R.joiners(s);
  return [boxes, k.letters, k.all, k.visible, R.manyJoiners(s)];
});
process.stdout.write(JSON.stringify(out));
