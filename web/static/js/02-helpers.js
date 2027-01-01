/* ───────── Helpers ───────── */
function rng(seed){ let a = 0; for (const c of String(seed)) a = (a * 31 + c.charCodeAt(0)) >>> 0; return () => { a |= 0; a = a + 0x6D2B79F5 | 0; let t = Math.imul(a ^ a >>> 15, 1 | a); t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t; return ((t ^ t >>> 14) >>> 0) / 4294967296; }; }
function series(seed, n, end, spread, opts = {}){
  const r = rng(seed); const out = []; let v = end - (opts.rise || 0);
  for (let i = 0; i < n; i++){ const p = i / (n - 1); const target = end - (opts.rise || 0) * (1 - p) + Math.sin(p * Math.PI * (opts.waves || 2) + r()) * spread * 0.5; v = v + (target - v) * 0.35 + (r() - 0.5) * spread; out.push(Math.max(1, Math.min(99, v))); }
  out[n - 1] = end; return out;
}
/* A missing sample is a gap in the line, never NaN in a path (A21): each run of real numbers is its own segment, and an
   area closes each segment down to the baseline on its own. */
function segs(vals, w, h, max){
  const out = []; let cur = null;
  vals.forEach((v, i) => { if (!Number.isFinite(v)){ cur = null; return; } if (!cur) out.push(cur = []); cur.push([(vals.length > 1 ? i * w / (vals.length - 1) : 0).toFixed(0), (h - v / max * h).toFixed(0)]); });
  return out;
}
const segD = sg => sg.map((p, i) => (i ? 'L' : 'M') + p.join(',')).join('') + (sg.length === 1 ? 'h0' : '');
const linePath = (vals, w, h, max = 100) => segs(vals, w, h, max).map(segD).join('');
const areaPath = (vals, w, h, max = 100) => segs(vals, w, h, max).map(sg => segD(sg) + `L${sg.at(-1)[0]},${h}L${sg[0][0]},${h}Z`).join('');
function spark(vals, color, {w = 200, h = 36, fill = true, width = 1.75, cls = '', key = ''} = {}){
  const m = k => key ? html` data-m="${key}-${k}"` : '';
  const d = linePath(vals, w, h);
  return html`<svg class="${cls}" viewBox="0 0 ${w} ${h}" width="${cls ? w : '100%'}" height="${h}" preserveAspectRatio="none" aria-hidden="true">${fill ? html`<path${m('area')} d="${areaPath(vals, w, h)}" style="fill:${color};opacity:.1"/>` : ''}<path${m('line')} d="${d}" fill="none" style="stroke:${color}" stroke-width="${width}" vector-effect="non-scaling-stroke" stroke-linejoin="round" stroke-linecap="round"/></svg>`;
}
const AS_TYPED = html`autocapitalize="none" autocorrect="off" spellcheck="false"`;
const pct = v => v == null ? '—' : Math.round(v) + '%';
const onIosHomeScreen = () => navigator.standalone === true && navigator.maxTouchPoints > 0;
function copyText(text, shown){
  const select = () => {
    const source = shown ?? document.body.appendChild(Object.assign(document.createElement('pre'), {className: 'sr', textContent: text}));
    const range = document.createRange(); range.selectNodeContents(source);
    getSelection().removeAllRanges(); getSelection().addRange(range);
    let copied = false;
    try { copied = document.execCommand('copy'); } catch (e) {}
    if (!shown) source.remove();
    return copied;
  };
  return navigator.clipboard ? navigator.clipboard.writeText(text).then(() => true, select) : Promise.resolve(select());
}
const copyBox = box => html`<div class="cp">${box}<button type="button" class="cp-btn" aria-label="Copy">${I.copy}${I.check}<span role="status"></span></button></div>`;
const unbroken = command => command.split(/(\s+)/).map((word, i) => i % 2 ? word : html`<span class="w">${word}</span>`);
const commandBox = command => copyBox(html`<code class="m-code">${unbroken(command)}</code>`);
const copySaid = copied => copied ? 'Copied' : /Mac|iP/.test(navigator.platform) ? 'Press ⌘C' : 'Press Ctrl+C';
document.addEventListener('click', e => {
  const button = e.target.closest?.('.cp-btn'); if (!button) return;
  const box = button.previousElementSibling, source = box.querySelector('.hw-in') ?? box;
  hold(1600);
  copyText(source.textContent, source).then(copied => {
    if (copied) box.dispatchEvent(new CustomEvent('hwcopied'));
    button.classList.toggle('failed', !copied);
    saidIn(button.lastElementChild, copySaid(copied));
  });
});
const svg = (p, sw = 2, small = false) => html`<svg ${small ? html`width="10" height="10" ` : ''}viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${sw}" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${p}</svg>`;
const I = {
  copy: svg(html`<rect x="8" y="8" width="13" height="13" rx="2"/><path d="M4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2"/>`),
  todo: svg(html`<path d="m3 6 2 2 3-3M3 17l2 2 3-3M12 7h9M12 18h9"/>`),
  grid: svg(html`<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>`),
  siren: svg(html`<path d="M7 18v-6a5 5 0 0 1 10 0v6"/><path d="M5 21h14v-3H5zM12 3v1M4.2 6.2l.8.8M19.8 6.2l-.8.8"/>`),
  logs: svg(html`<path d="M4 6h16M4 12h16M4 18h10"/>`),
  pulse: svg(html`<path d="M3 12h4l3-8 4 16 3-8h4"/>`),
  belloff: svg(html`<path d="M8.7 3.6A6 6 0 0 1 18 8c0 4 1 6.4 1.9 7.7M17 17H3s3-2 3-9c0-.5 0-1 .2-1.5"/><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0"/><path d="m2 2 20 20"/>`),
  bell: svg(html`<path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0"/>`),
  gear: svg(html`<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M4.9 4.9 7 7M17 17l2.1 2.1M2 12h3M19 12h3M4.9 19.1 7 17M17 7l2.1-2.1"/>`),
  archive: svg(html`<path d="M3 4h18v5H3zM5 9v11h14V9M10 13h4"/>`),
  server: svg(html`<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/>`),
  search: svg(html`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`),
  term: svg(html`<path d="m5 8 4 4-4 4M12 16h7"/>`),
  chev: svg(html`<path d="m9 6 6 6-6 6"/>`, 2.25),
  back: svg(html`<path d="m15 18-6-6 6-6"/>`, 2.25),
  downIn: svg(html`<path d="m15 10 5 5-5 5"/><path d="M4 4v7a4 4 0 0 0 4 4h12"/>`),
  sliders: svg(html`<path d="M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1"/><circle cx="15" cy="6" r="2"/><circle cx="9" cy="12" r="2"/><circle cx="17" cy="18" r="2"/>`),
  x: svg(html`<path d="M18 6 6 18M6 6l12 12"/>`),
  grip: svg(html`<circle cx="9" cy="6" r="1"/><circle cx="15" cy="6" r="1"/><circle cx="9" cy="12" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="9" cy="18" r="1"/><circle cx="15" cy="18" r="1"/>`, 2.5),
  panel: svg(html`<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M9.5 4v16"/>`),
  layers: svg(html`<path d="m12 3 9 5-9 5-9-5 9-5z"/><path d="m3 13 9 5 9-5"/>`),
  upLevel: svg(html`<path d="M9 14 4 9l5-5"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/>`),
  arrow: svg(html`<path d="M5 12h14M13 6l6 6-6 6"/>`, 2.25),
  up: svg(html`<path d="M12 19V5M6 11l6-6 6 6"/>`, 2.25),
  play: svg(html`<path d="M8 5.5v13l10-6.5z"/>`, 2),
  pause: html`<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="6" y="5" width="4" height="14" rx="1.2" fill="currentColor"/><rect x="14" y="5" width="4" height="14" rx="1.2" fill="currentColor"/></svg>`,
  plus: svg(html`<path d="M12 5v14M5 12h14"/>`, 2.25),
  sun: svg(html`<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>`),
  moon: svg(html`<path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z"/>`),
  check: svg(html`<path d="m5 12 5 5 9-10"/>`, 3.5),
  caret: svg(html`<path d="m6 9 6 6 6-6"/>`, 2.5),
  caretSm: svg(html`<path d="m6 9 6 6 6-6"/>`, 2.5, true),
  caretUpSm: svg(html`<path d="m6 15 6-6 6 6"/>`, 2.5, true),
  caretUp: svg(html`<path d="m6 15 6-6 6 6"/>`, 2.5),
};
const ICON = {
  warn:html`<svg class="si warn" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" aria-label="Warning"><path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9.5v4M12 17h.01"/></svg>`,
  crit:html`<svg class="si crit" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" aria-label="Down"><circle cx="12" cy="12" r="9"/><path d="m15 9-6 6M9 9l6 6"/></svg>`,
  ok:html`<svg class="si ok" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round" aria-label="Resolved"><circle cx="12" cy="12" r="9"/><path d="m8.5 12 2.5 2.5 5-5"/></svg>`,
};
const sicon = st => st !== 'ok' && ICON[st] ? ICON[st] : html`<span class="si" aria-hidden="true"></span>`;
