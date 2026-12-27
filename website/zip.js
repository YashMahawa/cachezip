// The logo's zip, drawn from how far it is closed (0 to 1). Used by the hero and the bands between sections.
const RED = '#FF4B2B', INK = '#141414', PAPER = '#F6F5F1';
const R = 14, TOP = 62, ARC = Math.PI / 2 * R, SIDE = 36, LOW = 46, LEN = TOP + ARC + SIDE + ARC + LOW;
const cl = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v)), mix = (a, b, p) => a + (b - a) * p;
const ease = (v) => { const x = cl(v); return x * x * x * (x * (x * 6 - 15) + 10); };
function pt(s) {
  if (s <= TOP) return [104 - s, 28, Math.PI]; s -= TOP;
  if (s <= ARC) { const a = s / R; return [42 - R * Math.sin(a), 42 - R * Math.cos(a), Math.PI - a]; } s -= ARC;
  if (s <= SIDE) return [28, 42 + s, Math.PI / 2]; s -= SIDE;
  if (s <= ARC) { const a = s / R; return [42 - R * Math.cos(a), 78 + R * Math.sin(a), Math.PI / 2 - a]; }
  return [42 + s - ARC, 92, 0];
}
export const pull = (x, y, a, k = 1) => `<g class="pull" transform="translate(${x.toFixed(2)} ${y.toFixed(2)}) rotate(${(a * 57.2958).toFixed(1)}) scale(${k})"><rect x="-6" y="-20" width="15" height="40" rx="4.5" fill="${INK}"/><rect x="4" y="-7" width="25" height="14" rx="7" fill="${INK}"/><circle cx="21.5" r="3" fill="${PAPER}"/></g>`;
const tooth = (x, y, deg, off) => `<rect x="-2.4" y="-5.25" width="4.8" height="10.5" rx="1.34" fill="${PAPER}" transform="translate(${x.toFixed(2)} ${y.toFixed(2)}) rotate(${deg.toFixed(1)}) translate(0 ${off.toFixed(2)})"/>`;
/** an overstuffed project folder; puff 0..1 */
export function folder(x, y, w, puff, label) {
  const b = 16 * puff, sheets = [[34, -30, -7], [92, -46, 5], [150, -38, -3], [196, -52, 8], [66, -20, 3], [130, -14, -5]];
  return `<g transform="translate(${x.toFixed(2)} ${y.toFixed(2)}) scale(${(w / 300).toFixed(4)}) translate(-150 -108)"><path d="M8 34a18 18 0 0 1 18-18h72c8 0 12 3 17 9l8 10h151a18 18 0 0 1 18 18v138a18 18 0 0 1-18 18H26a18 18 0 0 1-18-18Z" fill="#0B0B0B"/>${sheets.map(([a, up, r], i) => `<g transform="translate(${a + 38} ${70 + up * puff * 1.25 - 26}) rotate(${r * (0.25 + puff * 1.5)})"><rect x="-40" width="80" height="120" rx="5" fill="${i % 2 ? '#fff' : '#E4E1D8'}" stroke="#00000022"/><path d="M-28 16h44M-28 28h56M-28 40h34" stroke="#C9C5BA" stroke-width="4" stroke-linecap="round"/></g>`).join('')}<path d="M6 72a16 16 0 0 1 16-16Q150 ${56 - b * 0.4} 278 56a16 16 0 0 1 16 16Q${294 + b} 130 292 ${190 + b * 0.2}a18 18 0 0 1-18 18Q150 ${208 + b} 26 208a18 18 0 0 1-18-18Q${6 - b} 130 6 72Z" fill="#232323"/><text x="26" y="186" font-family="Rubik" font-weight="500" font-size="29" fill="${PAPER}">${label}</text></g>`;
}
export function zipC(run) {
  const at = run * LEN, gap = (s) => 5.2 * ease((s - at) / 20), a = [], b = [];
  for (let s = at; s <= LEN + 0.01; s += 2) { const [x, y, h] = pt(Math.min(s, LEN)), g = gap(s), nx = -Math.sin(h) * g, ny = Math.cos(h) * g; a.push((x + nx).toFixed(1) + ',' + (y + ny).toFixed(1)); b.unshift((x - nx).toFixed(1) + ',' + (y - ny).toFixed(1)); }
  let t = ''; for (let i = 0; i < 21; i++) { const s = 5.5 + i * (LEN - 22.5) / 20, [x, y, h] = pt(s); t += tooth(x, y, h * 57.2958, (i % 2 ? -1 : 1) * (-3.3 - gap(s))); }
  const [x, y, h] = pt(at);
  return `<path d="M104 28H42A14 14 0 0 0 28 42V78A14 14 0 0 0 42 92H88" fill="none" stroke="${RED}" stroke-width="28"/>${run < 1 ? `<polygon points="${a.concat(b).join(' ')}" fill="#5A160A"/>` : ''}${t}${pull(x, y, h)}`;
}
export const scene = (run, label = 'node_modules') => { const q = ease((run - 0.04) / 0.9); return folder(mix(61, 72, q), mix(63, 58, q), mix(116, 46, q), 1 - q, label) + zipC(run); };
/** how far along the zip is nearest to a point in its own units */
export function nearest(x, y) { let best = 0, d = 1e9; for (let s = 0; s <= LEN; s += 1) { const p = pt(s), e = (p[0] - x) ** 2 + (p[1] - y) ** 2; if (e < d) { d = e; best = s; } } return best / LEN; }
/** a straight zip across the page, w units wide: closed up to the pull */
export function band(run, w) {
  const at = run * (w + 60) - 30, gap = (x) => 17 * ease((x - at) / 70); let up = '', dn = '', t = '';
  for (let x = 0; x <= w + 8; x += 8) { up += ` ${x},${(40 - gap(x)).toFixed(1)}`; dn = ` ${x},${(40 + gap(x)).toFixed(1)}` + dn; }
  for (let i = 0; i * 9.2 < w + 5; i++) { const x = 4 + i * 9.2; t += tooth(x, 40, 0, (i % 2 ? -1 : 1) * (-3.3 - gap(x))); }
  return `<polygon points="${up}${dn}" fill="#5A160A"/>${t}${pull(at, 40, 0)}`;
}
