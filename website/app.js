// The page's one idea: a word's width is its size. Everything here squeezes words or plays real recordings.
const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
const $ = (s, el = document) => el.querySelector(s), $$ = (s, el = document) => [...el.querySelectorAll(s)];
const clamp = (v, a, b) => Math.min(b, Math.max(a, v));

/* Fit a word to its band with the typeface's width axis first, and only then by scaling. */
const natural = new WeakMap();
function measure(word) {
  const size = parseFloat(getComputedStyle(word).fontSize);
  word.style.transform = '';
  const at = (wd) => { word.style.fontStretch = wd + '%'; return word.getBoundingClientRect().width / size; };
  natural.set(word, { lo: at(50), hi: at(150) });
}
function fit(press) {
  const word = $('.word', press);
  if (!natural.has(word)) measure(word);
  const cs = getComputedStyle(press), size = parseFloat(getComputedStyle(word).fontSize);
  const room = Math.max(1, press.clientWidth - parseFloat(cs.paddingLeft) - Math.min(16, press.clientWidth * 0.02));
  const { lo, hi } = natural.get(word), wd = clamp(50 + 100 * (room / size - lo) / (hi - lo), 50, 150);
  word.style.fontStretch = wd + '%';
  word.style.transform = `scaleX(${clamp(room / size / (lo + (hi - lo) * (wd - 50) / 100), 0.05, 1.35)})`;
}
/* a press that lands, with a little give */
const land = (u) => 1 - Math.exp(-6.2 * u) * (Math.cos(9 * u) + 0.69 * Math.sin(9 * u));
function squeeze(press, from, to, each) {
  if (still) { press.style.setProperty('--w', to); fit(press); each?.(1); return; }
  const t0 = performance.now(), id = (press._id = (press._id || 0) + 1);
  requestAnimationFrame(function step(now) {
    if (press._id !== id) return;
    const u = Math.max(0, now - t0) / 1000, p = u > 1.3 ? 1 : land(u);
    press.style.setProperty('--w', from + (to - from) * p); fit(press); each?.(p);
    if (p !== 1 || u <= 1.3) requestAnimationFrame(step);
  });
}

/* hero: drag the caches smaller. 3.8 GB to 960 MB is the recorded run. */
const press = $('#press'), slider = $('#squeeze'), size = $('#size');
const SMALL = 0.2526;
function setHero(v) { // 0..100
  const w = 1 - (1 - SMALL) * v / 100, mb = 3800 * w;
  press.style.setProperty('--w', w); fit(press);
  size.textContent = mb >= 1000 ? (mb / 1000).toFixed(1) + ' GB' : Math.round(mb / 10) * 10 + ' MB';
  slider.setAttribute('aria-valuetext', size.textContent);
}
slider.addEventListener('input', () => { press._id = (press._id || 0) + 1; setHero(+slider.value); });
let grab = null;
press.addEventListener('pointerdown', (e) => { grab = e.pointerId; press.setPointerCapture(grab); press._id = (press._id || 0) + 1; drag(e); });
press.addEventListener('pointermove', (e) => { if (e.pointerId === grab) drag(e); });
for (const n of ['pointerup', 'pointercancel']) press.addEventListener(n, () => { grab = null; });
function drag(e) { slider.value = clamp(100 * (1 - e.clientX / innerWidth) / (1 - SMALL), 0, 100); setHero(+slider.value); }

function bands() {
  for (const li of $$('#bands li')) { const p = $('.press', li); if (!li.classList.contains('done')) p.style.setProperty('--w', bandWidth(li, 'a')); fit(p); }
}
const bandWidth = (li, k) => li.dataset[k] / 1500;
const giant = $('.giant .press');
function layout() {
  $$('.press .word').forEach((w) => natural.delete(w));
  setHero(+slider.value); bands(); fit(giant);
}
const fonts = document.fonts.load('700 40px Anybody').catch(() => {});
fonts.then(() => {
  layout();
  if (still) { slider.value = 100; setHero(100); }
  else setTimeout(() => squeeze(press, 1, SMALL, (p) => { const v = clamp(p, 0, 1.05) * 100; slider.value = v; const mb = 3800 * (1 - (1 - SMALL) * v / 100); size.textContent = mb >= 1000 ? (mb / 1000).toFixed(1) + ' GB' : (Math.round(mb / 10) * 10) + ' MB'; if (p === 1) setHero(100); }), 1100);
  let w = innerWidth; addEventListener('resize', () => { if (innerWidth !== w) { w = innerWidth; layout(); } });
  see($('#bands'), () => $$('#bands li').forEach((li, i) => setTimeout(() => { li.classList.add('done'); squeeze($('.press', li), bandWidth(li, 'a'), bandWidth(li, 'b')); }, still ? 0 : 300 + i * 110)), 0.45);
  see(giant, () => squeeze(giant, 0.3, 1), 0.4);
});
function see(el, run, part = 0.2) {
  const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) { io.disconnect(); run(); } }, { threshold: part });
  io.observe(el);
}

/* entrances, part by part */
for (const s of $$('main section:not(.hero)')) {
  const parts = $$('h2, .lead, .cmd, .term, video, dl > div, .safety li, .keys, .agents p, .get p', s);
  parts.forEach((p, i) => {
    p.classList.add('rise'); p.style.setProperty('--d', Math.min(i, 3) * 70 + 'ms');
    see(p, () => p.classList.add('in'), 0.05);
  });
}

/* install tabs and copy buttons */
const CMD = { unix: 'curl -fsSL https://cachezip.vexlor.dev/install.sh | sh', win: 'irm https://cachezip.vexlor.dev/install.ps1 | iex' };
function system(os) {
  for (const b of $$('.tabs button')) b.setAttribute('aria-pressed', b.dataset.os === os);
  $('#cmd').textContent = $('#cmd2').textContent = CMD[os];
}
$$('.tabs button').forEach((b) => b.addEventListener('click', () => system(b.dataset.os)));
if (/Windows/.test(navigator.userAgent)) system('win');
$$('[data-copy]').forEach((b) => b.addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('#' + b.dataset.copy).textContent); b.textContent = 'Copied'; }
  catch { getSelection().selectAllChildren($('#' + b.dataset.copy)); b.textContent = 'Selected'; }
  setTimeout(() => { b.textContent = 'Copy'; }, 1600);
}));

/* real recordings of the app, drawn as text */
const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;');
class Player {
  constructor(el, rec) {
    this.el = el; this.rec = rec; this.now = -1; this.shown = [];
    this.scr = document.createElement('pre'); this.scr.className = 'scr'; this.scr.setAttribute('aria-hidden', 'true');
    this.scr.style.setProperty('--cols', rec.w);
    this.rows = Array.from({ length: rec.h }, () => this.scr.appendChild(document.createElement('div')));
    el.replaceChildren(this.scr); this.at(0);
  }
  at(t) {
    let i = 0; const f = this.rec.frames; while (i + 1 < f.length && f[i + 1][0] <= t) i++;
    if (i === this.now) return; this.now = i;
    f[i][1].forEach((r, y) => { if (this.shown[y] !== r) { this.shown[y] = r; this.rows[y].innerHTML = r < 0 ? '' : this.html(this.rec.rows[r]); } });
  }
  html(row) {
    let x = 0, out = '';
    for (const [k, s, fg, bg, b] of row) {
      if (k > x) out += ' '.repeat(k - x);
      out += `<span style="color:#${fg}${bg ? `;background:#${bg}` : ''}${b ? ';font-weight:700' : ''}">${esc(s)}</span>`; x = k + [...s].length;
    }
    return out;
  }
  play(from, to, secs, done) {
    const id = (this.id = (this.id || 0) + 1), t0 = performance.now();
    if (still) { this.at(to); done?.(); return; }
    const step = (now) => { if (this.id !== id) return; const p = Math.min(1, (now - t0) / 1000 / secs); this.at(from + (to - from) * p); if (p < 1) requestAnimationFrame(step); else done?.(); };
    requestAnimationFrame(step);
  }
}
const load = (name) => fetch(`/assets/${name}.json`).then((r) => r.json());
const small = innerWidth < 700;
see($('#term'), async () => {
  const rec = await load(small ? 'run-phone' : 'run'), p = new Player($('#term'), rec), m = rec.marks;
  const next = $('#next'), told = $('#told'), [had, got] = small ? ['3.6', '2.8'] : ['3.8', '2.9'];
  told.textContent = `It found ${had} GB in five caches.`;
  let state = 0;
  const go = () => {
    if (state === 0) { state = 1; p.play(m.f, m.y - 0.05, 0.5); next.textContent = 'Press y: do it'; told.textContent = 'The plan says what happens to each folder. Nothing has changed yet.'; }
    else if (state === 1) {
      state = 2; next.disabled = true; next.textContent = 'Working'; told.textContent = 'Each folder is packed, checked, and only then removed.';
      p.play(m.y, m.end, 9, () => { state = 3; next.disabled = false; next.textContent = 'Start again'; told.textContent = 'Done: ' + got + ' GB back, and every file is still there.'; });
    } else if (state === 3) { state = 0; p.at(0); next.textContent = 'Press f: plan it'; told.textContent = `It found ${had} GB in five caches.`; }
  };
  next.addEventListener('click', go);
  $('#try').addEventListener('keydown', (e) => { if ((e.key === 'f' && state === 0) || (e.key === 'y' && state === 1)) { e.preventDefault(); go(); } });
  $('#term').addEventListener('click', () => $('#term').focus());
}, 0.01);
for (const [id, name, secs] of [['#term-build', 'build', 1], ['#term-packed', 'packed', 1], ['#term-agents', 'agents', 1]]) {
  let ready; see($(id), async () => { const p = new Player($(id), await load(name)); const f = p.rec.frames, end = f[f.length - 1][0]; see($(id), () => p.play(0, end, end / secs), 0.6); }, 0.01);
}
