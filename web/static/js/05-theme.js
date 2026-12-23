/* ───────── Theme: mode (system / light / dark) and colorway ───────── */
const ROOT = document.documentElement;
const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
/* The crossfade applies its change a frame later, so quick repeated switches read the value still on its way (WANT),
   never the one on screen. Keyboard switches are instant. */
const WANT = {}; let wantSeq = 0;
function withFade(apply, k, v){
  if (!document.startViewTransition || reduced() || ROOT.classList.contains('still') || lastInput === 'key'){ delete WANT[k]; return apply(); }
  const seq = ++wantSeq; if (k) WANT[k] = v;
  const t = fadeT = document.startViewTransition(() => { apply(); if (seq === wantSeq) delete WANT[k]; });
  t.ready.catch(() => {}); t.finished.catch(() => {}).finally(() => { if (fadeT === t) fadeT = null; });  // a quick second switch skips the first fade; that is fine, not an error
}
/* Chrome hit-tests the crossfade's snapshot layer as <html> (pointer-events:none on ::view-transition does not change
   that), so a click during the 200ms fade would be lost. A press ends the fade at once and the click goes to whatever
   is under the pointer: the page never makes anyone wait for a fade (c5). */
let fadeT = null, fadeHit = null;
addEventListener('pointerdown', e => { if (fadeT){ fadeT.skipTransition(); fadeT = null; fadeHit = [e.clientX, e.clientY]; } }, true);
addEventListener('click', e => {
  const at = fadeHit; fadeHit = null;
  if (!at || e.target !== ROOT) return;
  const el = document.elementFromPoint(...at)?.closest('button, a, input, textarea, [data-act], [tabindex]');
  if (el?.matches('input, textarea')) el.focus(); else el?.click();
}, true);
const wanted = k => WANT[k] ?? ROOT.dataset[k];
function dropParam(k){ const url = new URL(location); if (url.searchParams.has(k)){ url.searchParams.delete(k); history.replaceState(null, '', url); } }
const systemTheme = () => matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
function setMode(m){ const th = m === 'system' ? systemTheme() : m; lsSet('hw-mode', m); dropParam('theme'); withFade(() => { ROOT.dataset.mode = m; ROOT.dataset.theme = th; if (S.route === 'settings') render(); syncTune(); }, 'theme', th); }
function toggleTheme(){ setMode(wanted('theme') === 'dark' ? 'light' : 'dark'); }
matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => { if (ROOT.dataset.mode === 'system') withFade(() => { ROOT.dataset.theme = systemTheme(); syncTune(); }); });
function setScheme(k){ if (!SCHEMES[k]) return; lsSet('hw-scheme', k); withFade(() => { ROOT.dataset.scheme = k; const url = new URL(location); url.searchParams.set('scheme', k); history.replaceState(null, '', url); if (S.route === 'settings') render(); syncTune(); }, 'scheme', k); }
function setHint(n){ HINT = n; lsSet('hw-hint', n); render(); }
/* The logo, Overshoot, on a 256 grid (from brand/r4/app/marks.json). d: the mark, placed at scale k in the middle of a tile as
   its app icon does. d16: the 16 px cut, placed inside the tile on the 16 px grid (16 units = 1 px); the favicon and the
   small swatches use it. */
const LOGO = {k:.7027,
  d:'M17.8 208.51C17.8 201.77 17.98 195.02 18.34 188.28C18.71 181.55 19.25 174.82 19.98 168.11C20.7 161.4 21.61 154.72 22.69 148.05C23.78 141.39 25.05 134.75 26.51 128.14C27.97 121.52 29.62 114.93 31.52 108.33C33.42 101.74 35.55 95.14 38.08 88.51C40.6 81.88 43.51 75.19 47.14 68.5C50.77 61.81 55.14 55.08 60.81 48.72C66.49 42.36 73.55 36.35 82.22 32.01C90.89 27.67 101.24 25.18 111.66 25.78C122.08 26.39 132.25 30.22 140.2 35.44C148.15 40.67 153.92 46.85 158.59 52.18C163.26 57.51 167.27 62.47 171.08 66.94C174.9 71.4 177.92 74.45 180.34 76.06C182.75 77.67 184.79 78.42 188.74 78.91C192.68 79.4 198.75 79.36 205.1 79.36L216.4 79.36A21.8 21.8 0 0 1 216.4 122.96L205.1 122.96C198.75 122.96 192.05 123.25 183.38 122.17C174.71 121.1 164.36 117.79 156.2 112.36C148.03 106.93 142.38 100.46 137.94 95.26C133.5 90.06 129.5 85.14 125.8 80.91C122.09 76.68 118.93 73.63 116.25 71.87C113.58 70.12 111.41 69.44 109.14 69.31C106.87 69.18 104.43 69.65 101.73 71C99.03 72.35 96.13 74.61 93.35 77.74C90.56 80.87 87.89 84.82 85.46 89.3C83.03 93.78 80.82 98.77 78.83 104.02C76.83 109.26 75.04 114.77 73.42 120.39C71.8 126.01 70.36 131.75 69.08 137.54C67.8 143.34 66.68 149.19 65.72 155.07C64.76 160.95 63.96 166.87 63.32 172.8C62.68 178.73 62.2 184.67 61.88 190.63C61.56 196.58 61.4 202.55 61.4 208.51A21.8 21.8 0 0 1 17.8 208.51Z',
  d16:'M32 200C32 194.01 32.18 188 32.52 182.02C32.86 176.04 33.39 170.06 34.09 164.1C34.78 158.13 35.65 152.19 36.69 146.27C37.73 140.36 38.94 134.45 40.34 128.57C41.74 122.31 43.32 116.04 45.15 109.75C46.97 103.45 49.02 97.15 51.45 90.8C53.89 84.45 56.69 78.14 60.22 72.09C63.74 66.03 68 59.89 73.57 54.06C79.15 48.22 85.17 42.66 92.45 38.61C99.73 34.57 108.47 32.21 117.29 32.77C126.11 33.31 134.73 36.9 141.41 41.75C148.09 46.6 152.88 52.29 156.66 57.09C160.45 61.87 163.63 66.25 166.63 70.14C169.62 74.04 171.85 76.48 173.39 77.63C174.93 78.76 175.97 79.23 178.78 79.62C181.59 80.01 186.37 80 191.41 80L200 80A24 24 0 0 1 200 128L191.41 128C186.37 128 180.99 128.27 173.78 127.23C166.56 126.17 157.77 122.82 150.91 117.38C144.04 111.95 139.4 105.58 135.84 100.64C132.27 95.69 129.1 91.05 126.22 87.16C123.35 83.28 121.01 80.68 119.25 79.35C117.48 78.06 116.28 77.7 115.01 77.62C113.75 77.54 112.33 77.81 110.57 78.79C108.82 79.76 106.79 81.59 104.76 84.28C102.73 86.96 100.72 90.48 98.86 94.52C97 98.56 95.29 103.13 93.73 107.95C92.18 112.78 90.76 117.88 89.49 123.09C88.22 128.29 87.08 133.27 86.06 138.3C85.06 143.34 84.17 148.42 83.42 153.54C82.66 158.65 82.02 163.79 81.51 168.94C81.01 174.1 80.63 179.27 80.38 184.45C80.13 189.63 80 194.81 80 200A24 24 0 0 1 32 200Z'};
const LOGO_COLOURS = {accent:'Accent tile', colorway:'Colorway'};
/* The mark as a tile. Its colour comes from CSS (data-logo-colour). */
function markHTML(small){
  const path = small ? html`<path d="${LOGO.d16}"/>` : html`<path transform="translate(128 128) scale(${LOGO.k}) translate(-128 -128)" d="${LOGO.d}"/>`;
  return html`<span class="mark${small ? ' sm' : ''}"><svg viewBox="0 0 256 256" aria-hidden="true">${path}</svg></span>`;
}
/* Each option wears its own colour, so the two read apart without picking them. */
const logoPicker = () => html`<div class="logo-prev" role="group" aria-label="Logo colour">${Object.entries(LOGO_COLOURS).map(([k, l]) => html`<button class="lp btn" data-act="setlogocolour" data-arg="${k}" data-lc="${k}" aria-pressed="${ROOT.dataset.logoColour === k}">${markHTML()}${markHTML(true)}<small>${l}</small></button>`)}</div>`;
function setLogoColour(c){ if (!LOGO_COLOURS[c]) return; lsSet('hw-logo-colour', c); dropParam('logo-colour'); ROOT.dataset.logoColour = c; if (S.route === 'settings') render(); syncTune(); }
/* Favicon: the 16 px cut on r3's squircle tile, in the same colours as the sidebar tile (flat accent for Accent tile),
   redrawn whenever the logo colour, the scheme or the mode changes. */
const SQUIRCLE = 'M60 0H196C241 0 256 15 256 60V196C256 241 241 256 196 256H60C15 256 0 241 0 196V60C0 15 15 0 60 0Z';
function syncFavicon(){
  const fav = document.getElementById('favicon'); if (!fav) return;
  const cs = getComputedStyle(ROOT), v = k => cs.getPropertyValue(k).trim();
  const tc = document.getElementById('meta-tc'); if (tc) tc.content = v(isMobile() ? '--bg' : '--side') || '#0e1014';
  fav.href = 'data:image/svg+xml,' + encodeURIComponent(html`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256"><path fill="${v('--logo-tile')}" d="${SQUIRCLE}"/><path fill="${v('--logo-mark')}" d="${LOGO.d16}"/></svg>`);
}
new MutationObserver(syncFavicon).observe(ROOT, {attributes: true, attributeFilter: ['data-theme', 'data-scheme', 'data-logo-colour']});
syncFavicon();
try { localStorage.removeItem('hw-strip'); } catch (e) {}  // a temporary picker that is gone

