// The page's one idea: a zip closes and the folder gets smaller. The rest plays real recordings of the app.
import { scene, nearest, band } from '/zip.js';
const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
const $ = (s, el = document) => el.querySelector(s), $$ = (s, el = document) => [...el.querySelectorAll(s)];
const clamp = (v, a, b) => Math.min(b, Math.max(a, v));

/* hero: close the zip. 3.8 GB to 960 MB is the recorded run. */
const zip = $('#zip'), slider = $('#squeeze'), size = $('#size');
let busy = 0;
function close(p) { // 0..1
  const mb = 3800 - 2840 * p;
  zip.innerHTML = scene(p);
  size.textContent = mb >= 1000 ? (mb / 1000).toFixed(1) + ' GB' : Math.round(mb / 10) * 10 + ' MB';
  slider.setAttribute('aria-valuetext', size.textContent);
}
slider.addEventListener('input', () => { busy++; close(slider.value / 100); });
let grab = null;
const drag = (e) => { const b = zip.getBoundingClientRect(), p = nearest((e.clientX - b.left) / b.width * 122, (e.clientY - b.top) / b.height * 122), old = slider.value / 100; const v = clamp(p, old - 0.3, old + 0.3); slider.value = v * 100; close(v); };
zip.addEventListener('pointerdown', (e) => { if (!e.target.closest('.pull')) return; e.preventDefault(); busy++; grab = e.pointerId; zip.setPointerCapture(grab); });
zip.addEventListener('pointermove', (e) => { if (e.pointerId === grab) drag(e); });
for (const n of ['pointerup', 'pointercancel']) zip.addEventListener(n, () => { grab = null; });
if (still) { slider.value = 100; close(1); }
else {
  close(0); const id = busy;
  setTimeout(() => { const t0 = performance.now(); requestAnimationFrame(function step(now) { if (busy !== id) return; const u = clamp((now - t0) / 2600, 0, 1), p = u * u * (3 - 2 * u); slider.value = p * 100; close(p); if (u < 1) requestAnimationFrame(step); }); }, 900);
}

/* the zips between sections close as you scroll past them */
const bandsEls = $$('.band');
function drawBands() {
  for (const el of bandsEls) {
    const b = el.getBoundingClientRect(); if (b.bottom < -50 || b.top > innerHeight + 50) { if (el.firstElementChild.childElementCount) continue; }
    const w = b.width / b.height * 80; el.firstElementChild.setAttribute('viewBox', `0 0 ${w} 80`);
    el.firstElementChild.innerHTML = band(still ? 0.62 : clamp((innerHeight - b.top) / (innerHeight * 0.85), 0, 1), w);
  }
}
let due = false; const later = () => { if (!due) { due = true; requestAnimationFrame(() => { due = false; drawBands(); }); } };
addEventListener('scroll', later, { passive: true }); addEventListener('resize', later); drawBands();
see($('#bands'), () => $('#bands').classList.add('in'), 0.35);
function see(el, run, part = 0.2) {
  const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) { io.disconnect(); run(); } }, { threshold: part });
  io.observe(el);
}

/* entrances, part by part */
for (const s of $$('main section:not(.hero)')) {
  const parts = $$('h2, .lead, .cmd, .term, video, dl > div, .safety li, .keys, .agents p, .get p, .light li, .open p', s);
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
