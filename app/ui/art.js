/* Halyard app window: the first run's drawings, made for Halyard (no stock art). White line work on harbour blue, the
 * two sails in the logo's colours (direction C, "Bright harbour", 26 Dec). One large drawing per step and for the end,
 * and a small mark for each of the five steps. Built with HY.svg, never from HTML strings. Decorative: the step's own
 * title and texts say everything, so every drawing is aria-hidden. */
(function () {
  'use strict';
  const HY = window.HY, S = (tag, a, ...k) => HY.svg(tag, a, ...k);
  const RED = '#E5383B', SKY = '#9CC2FF', PINK = '#FF8C8E', PALE = '#C9D9F5', DEEP = '#1747A6', WHITE = '#ffffff';
  const W = { stroke: WHITE, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', fill: 'none' };
  const line = (d, w, more) => S('path', { d, ...W, 'stroke-width': String(w || 4), ...more });
  const shape = (d, fill, more) => S('path', { d, fill, stroke: WHITE, 'stroke-width': '3.5', 'stroke-linejoin': 'round', ...more });
  const rect = (x, y, w, h, r, more) => S('rect', { x: String(x), y: String(y), width: String(w), height: String(h), rx: String(r), ...more });
  const dot = (cx, cy, r, more) => S('circle', { cx: String(cx), cy: String(cy), r: String(r), ...more });
  const g = (transform, ...kids) => S('g', { transform }, ...kids);
  const tick = (x, y, s, color) => S('path', { d: 'M' + x + ' ' + y + ' l' + 0.35 * s + ' ' + 0.35 * s + ' l' + 0.6 * s + ' -' + 0.68 * s, stroke: color || WHITE, 'stroke-width': String(Math.max(2.5, s / 4)), fill: 'none', 'stroke-linecap': 'round', 'stroke-linejoin': 'round' });

  const sun = () => dot(104, 96, 54, { fill: 'rgba(255,255,255,0.07)' });
  const waves = () => [
    line('M20 372 C80 392 140 392 200 374 S320 356 380 374 S480 392 540 376', 4, { opacity: '0.55' }),
    line('M60 410 C110 424 160 424 210 410 S310 396 360 410 S450 424 500 412', 3, { opacity: '0.3' }),
  ];
  // the boat of the logo: hull, mast, pennant, the red and the blue sail (centred at x 223, on the water at y 338)
  const boat = () => [
    shape('M108 338 L338 338 L306 372 L142 372 Z', 'rgba(255,255,255,0.10)', { 'stroke-width': '4' }),
    line('M226 338 L226 116'),
    shape('M226 116 L256 125 L226 134', PINK, { 'stroke-width': '3' }),
    shape('M216 140 L216 326 L118 326 C160 288 198 220 216 140 Z', RED),
    shape('M236 160 C282 200 312 262 324 326 L236 326 Z', SKY),
  ];
  // a chat bubble with a tick and two lines of text
  const bubble = (x, y, w, h, ticked) => g('translate(' + x + ' ' + y + ')',
    rect(0, 0, w, h, 18, { fill: WHITE }), S('path', { d: 'M14 ' + h + ' L6 ' + (h + 14) + ' L30 ' + h, fill: WHITE }),
    ticked ? [dot(28, h / 2, 13, { fill: DEEP }), tick(21.5, h / 2, 13)] : null,
    rect(ticked ? 50 : 20, h / 2 - 12, w - (ticked ? 66 : 40), 8, 4, { fill: PALE }), rect(ticked ? 50 : 20, h / 2 + 2, (w - (ticked ? 66 : 40)) * 0.66, 8, 4, { fill: PALE }));

  const DRAW = {
    // what Halyard is: your boat, carrying your messages; one bubble waits for you
    welcome: () => [sun(), ...waves(), g('translate(40 0)', ...boat()), bubble(372, 96, 140, 60, true),
      g('translate(392 188)', rect(0, 0, 112, 50, 18, { ...W, 'stroke-width': '3', 'stroke-dasharray': '7 7' }),
        dot(34, 25, 4.5, { fill: WHITE }), dot(56, 25, 4.5, { fill: WHITE }), dot(78, 25, 4.5, { fill: WHITE })),
      line('M120 170 q10 -10 20 0 q10 -10 20 0', 3, { opacity: '0.7' }), line('M168 132 q8 -8 16 0 q8 -8 16 0', 3, { opacity: '0.5' })],
    // linking: the phone reads the code on this computer's screen
    link: () => [sun(), ...waves(),
      rect(84, 92, 150, 262, 26, { ...W, 'stroke-width': '4', fill: 'rgba(255,255,255,0.08)' }), line('M144 330 h30', 4),
      rect(104, 140, 110, 110, 12, { fill: WHITE }),
      ...[[112, 148], [178, 148], [112, 214]].map(([x, y]) => [rect(x, y, 28, 28, 5, { fill: DEEP }), rect(x + 8, y + 8, 12, 12, 2, { fill: WHITE })]).flat(),
      ...[[150, 152], [160, 168], [150, 184], [182, 186], [196, 202], [166, 204], [150, 228], [182, 222], [198, 232], [166, 236]].map(([x, y]) => rect(x, y, 9, 9, 2, { fill: DEEP })),
      line('M244 196 C290 128 340 132 372 170', 3, { 'stroke-dasharray': '2 10', opacity: '0.85' }),
      rect(336, 176, 180, 120, 14, { ...W, 'stroke-width': '4', fill: 'rgba(255,255,255,0.08)' }), shape('M316 306 H536 L520 326 H332 Z', 'rgba(255,255,255,0.10)', { 'stroke-width': '4' }),
      g('translate(390 196) scale(0.62)', shape('M58 10 L58 88 L14 88 C36 70 50 44 58 10 Z', RED), shape('M70 24 C92 40 108 62 114 88 L70 88 Z', SKY)),
      tick(470, 230, 24, WHITE)],
    // connect your AI: Halyard plugs into the AI app's chat
    client: () => [sun(), ...waves(),
      rect(112, 84, 340, 246, 22, { ...W, 'stroke-width': '4', fill: 'rgba(255,255,255,0.08)' }), line('M112 126 H452', 4),
      dot(138, 105, 5, { fill: WHITE, opacity: '0.7' }), dot(158, 105, 5, { fill: WHITE, opacity: '0.7' }), dot(178, 105, 5, { fill: WHITE, opacity: '0.7' }),
      rect(262, 146, 164, 42, 16, { fill: SKY }), rect(280, 162, 110, 9, 4.5, { fill: WHITE }),
      rect(138, 204, 214, 62, 16, { fill: WHITE }), rect(158, 220, 150, 9, 4.5, { fill: PALE }), rect(158, 238, 104, 9, 4.5, { fill: PALE }),
      dot(452, 318, 46, { fill: WHITE }),
      g('translate(418 286) scale(0.56)', S('path', { d: 'M58 10 L58 88 L14 88 C36 70 50 44 58 10 Z', fill: RED }), S('path', { d: 'M70 24 C92 40 108 62 114 88 L70 88 Z', fill: '#2F7BE5' }),
        S('path', { d: 'M14 104 C32 118 50 118 64 106 C78 94 98 96 114 108', stroke: '#2F7BE5', 'stroke-width': '8', 'stroke-linecap': 'round', fill: 'none' })),
      line('M400 318 C360 318 340 300 330 272', 3, { 'stroke-dasharray': '2 10', opacity: '0.8' })],
    // choose chats: two go aboard (ticked), one stays on the quay
    chats: () => [sun(), ...waves(), ...boat(),
      g('translate(250 286) rotate(-4)', rect(0, 0, 62, 34, 12, { fill: WHITE }), dot(17, 17, 9, { fill: DEEP }), tick(12.5, 17, 10), rect(31, 13, 22, 7, 3.5, { fill: PALE })),
      line('M396 338 L540 338'), line('M412 338 L412 380 M520 338 L520 380', 4, { opacity: '0.7' }),
      bubble(402, 118, 132, 58, true), bubble(412, 200, 122, 54, true),
      g('translate(402 270)', rect(0, 0, 132, 54, 18, { ...W, 'stroke-width': '3', 'stroke-dasharray': '7 7' }),
        line('M24 26 m-6 0 h12 a3 3 0 0 1 3 3 v8 a3 3 0 0 1 -3 3 h-12 a3 3 0 0 1 -3 -3 v-8 a3 3 0 0 1 3 -3 M19 26 v-4 a5 5 0 0 1 10 0 v4', 3),
        rect(50, 17, 62, 8, 4, { fill: 'rgba(255,255,255,0.35)' }), rect(50, 31, 40, 8, 4, { fill: 'rgba(255,255,255,0.35)' })),
      line('M398 150 C360 162 330 200 322 252', 3, { 'stroke-dasharray': '2 10', opacity: '0.8' })],
    // start at sign-in: the sun comes up with the computer, the boat is already out
    start: () => [...waves(),
      S('path', { d: 'M150 340 A130 130 0 0 1 410 340 Z', fill: PINK, stroke: WHITE, 'stroke-width': '4', 'stroke-linejoin': 'round' }),
      line('M280 168 v-38 M178 210 l-26 -26 M382 210 l26 -26 M130 300 h-38 M430 300 h38', 4, { opacity: '0.8' }),
      line('M280 236 v42', 7), line('M314 254 a48 48 0 1 1 -68 0', 7),
      g('translate(372 252) scale(0.38)', ...boat())],
    // the end: under way
    done: () => [sun(), ...waves(), g('translate(20 0)', ...boat()),
      dot(436, 122, 50, { fill: WHITE }), tick(412, 124, 40, DEEP),
      rect(372, 220, 14, 14, 3, { fill: PINK, transform: 'rotate(20 379 227)' }), rect(480, 212, 12, 12, 3, { fill: SKY, transform: 'rotate(-15 486 218)' }),
      dot(500, 64, 7, { fill: PINK }), dot(360, 70, 6, { fill: SKY }), dot(520, 160, 5, { fill: WHITE }), rect(338, 140, 12, 12, 3, { fill: WHITE, transform: 'rotate(35 344 146)' })],
  };
  /** The large drawing for a step ('welcome', 'link', 'client', 'chats', 'start' or 'done'). */
  HY.art = (name) => S('svg', { class: 's-art', viewBox: '0 0 560 460', 'aria-hidden': 'true', focusable: 'false' }, (DRAW[name] || DRAW.welcome)());

  // the small marks of the five steps, in the text colour (36 x 36)
  const L = { stroke: 'currentColor', 'stroke-width': '2', 'stroke-linecap': 'round', 'stroke-linejoin': 'round', fill: 'none' };
  const MARK = {
    welcome: 'M17 6 L17 24 L7 24 C12 19 15 13 17 6 Z M20 10 C25 14 28 19 29 24 L20 24 Z M5 29 C10 32 14 32 18 29 C22 26 27 27 31 30',
    link: 'M14 4 h8 a4 4 0 0 1 4 4 v20 a4 4 0 0 1 -4 4 h-8 a4 4 0 0 1 -4 -4 v-20 a4 4 0 0 1 4 -4 M14 12 h3 v3 h-3 z M19 12 h3 v3 h-3 z M14 18 h3 v3 h-3 z M20 19 h2 M16 28 h4',
    client: 'M8 7 h20 a4 4 0 0 1 4 4 v14 a4 4 0 0 1 -4 4 h-20 a4 4 0 0 1 -4 -4 v-14 a4 4 0 0 1 4 -4 M4 13 h28 M11 18 h10 a3 3 0 0 1 3 3 v1 a3 3 0 0 1 -3 3 h-6 l-4 3 v-3 a3 3 0 0 1 0 -7',
    chats: 'M5 9 a4 4 0 0 1 4 -4 h12 a4 4 0 0 1 4 4 v5 a4 4 0 0 1 -4 4 h-9 l-5 4 v-4 a4 4 0 0 1 -2 -3.5 z M11 11 l3 3 l5 -6 M27 16 h1 a3 3 0 0 1 3 3 v5 a3 3 0 0 1 -2 3 v4 l-5 -4 h-7 a3 3 0 0 1 -2.5 -1.5',
    start: 'M8 22 a10 10 0 0 1 20 0 M18 6 v3 M8 10 l2 2 M28 10 l-2 2 M3 22 h4 M29 22 h4 M4 28 C9 31 13 31 18 28 C23 25 27 26 32 29',
  };
  HY.stepMark = (name) => S('svg', { class: 's-stepmark', viewBox: '0 0 36 36', 'aria-hidden': 'true', focusable: 'false' }, S('path', { d: MARK[name] || MARK.welcome, ...L }));
})();
