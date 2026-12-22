/* Colorways: one palette per scheme and mode. Every other color in the app is derived from these 16 values.
   Order: bg, side, panel, text, body, muted, faint, accent, on-accent, warn, warn-ink, crit, crit-ink, ok, seg-ok, info */
window.SCHEMES = {
  hostwatch: {name:'Hostwatch', l:'Light', d:'Dark',
    light:['#f6f6f7','#ffffff','#ffffff','#111113','#3c3f45','#60646c','#8b8d98','#0d9488','#ffffff','#e8760f','#b9530a','#e5484d','#c4262c','#0d9488','#d4d5da','#2563eb'],
    dark: ['#0b0d10','#0e1014','#111419','#edeef0','#c4c8cc','#9ba1a6','#646a73','#2dd4bf','#032420','#ffb224','#ffca16','#ff6369','#ff9592','#2dd4bf','#3a4049','#70b8ff']},
  github: {name:'GitHub', l:'Light', d:'Dark',
    light:['#f6f8fa','#ffffff','#ffffff','#1f2328','#424a53','#656d76','#8c959f','#0969da','#ffffff','#bf8700','#9a6700','#cf222e','#a40e26','#1a7f37','#d0d7de','#0969da'],
    dark: ['#0d1117','#010409','#161b22','#e6edf3','#c9d1d9','#8d96a0','#6e7681','#2f81f7','#ffffff','#d29922','#e3b341','#f85149','#ff7b72','#3fb950','#30363d','#58a6ff']},
  catppuccin: {name:'Catppuccin', l:'Latte', d:'Mocha',
    light:['#eff1f5','#e6e9ef','#fbfbfd','#4c4f69','#5c5f77','#6c6f85','#8c8fa1','#8839ef','#ffffff','#fe640b','#c94f08','#d20f39','#d20f39','#40a02b','#ccd0da','#1e66f5'],
    dark: ['#1e1e2e','#181825','#24243a','#cdd6f4','#bac2de','#a6adc8','#7f849c','#cba6f7','#1e1e2e','#fab387','#f9e2af','#f38ba8','#f38ba8','#a6e3a1','#45475a','#89b4fa']},
  rosepine: {name:'Rosé Pine', l:'Dawn', d:'Main',
    light:['#faf4ed','#fffaf3','#fffaf3','#575279','#625d80','#797593','#9893a5','#d7827e','#ffffff','#ea9d34','#b87a1f','#b4637a','#b4637a','#286983','#dfdad9','#907aa9'],
    dark: ['#191724','#1f1d2e','#1f1d2e','#e0def4','#cfcbe6','#908caa','#6e6a86','#ebbcba','#191724','#f6c177','#f6c177','#eb6f92','#eb6f92','#9ccfd8','#403d52','#c4a7e7']},
  tokyonight: {name:'Tokyo Night', l:'Day', d:'Night',
    light:['#e1e2e7','#d8d9df','#f0f0f4','#343b58','#4c5375','#6172b0','#848cb5','#2e7de9','#ffffff','#b15c00','#965027','#f52a65','#d1194c','#587539','#c4c8da','#007197'],
    dark: ['#1a1b26','#16161e','#1f2335','#c0caf5','#a9b1d6','#737aa2','#565f89','#7aa2f7','#16161e','#e0af68','#e0af68','#f7768e','#f7768e','#9ece6a','#3b4261','#7dcfff']},
  gruvbox: {name:'Gruvbox', l:'Light', d:'Dark',
    light:['#fbf1c7','#f2e5bc','#f9f5d7','#3c3836','#504945','#665c54','#928374','#427b58','#fbf1c7','#b57614','#af3a03','#9d0006','#9d0006','#79740e','#d5c4a1','#076678'],
    dark: ['#282828','#1d2021','#32302f','#ebdbb2','#d5c4a1','#a89984','#7c6f64','#8ec07c','#1d2021','#fe8019','#fabd2f','#fb4934','#fb4934','#b8bb26','#504945','#83a598']},
  solarized: {name:'Solarized', l:'Light', d:'Dark',
    light:['#fdf6e3','#eee8d5','#fffbef','#073642','#586e75','#657b83','#93a1a1','#1f8a82','#fdf6e3','#b58900','#9a7400','#dc322f','#c0281f','#859900','#e3dcc6','#268bd2'],
    dark: ['#002b36','#00252e','#073642','#eee8d5','#93a1a1','#839496','#586e75','#2aa198','#002b36','#b58900','#d3a62c','#dc322f','#f0675f','#859900','#0e4351','#268bd2']},
};
window.TOKEN_KEYS = ['bg','side','panel','text','body','muted','faint','accent','on-accent','warn','warn-ink','crit','crit-ink','ok','seg-ok','info'];
(function(){
  /* Mode and colorway are decided before first paint, so there is never a flash of the wrong theme. */
  var q = new URLSearchParams(location.search), get = function(k){ try { return localStorage.getItem(k); } catch (e) { return null; } };
  var rawMode = q.get('theme') || get('hw-mode') || 'system';
  var mode = ['system','light','dark'].indexOf(rawMode) >= 0 ? rawMode : 'system';
  var d = document.documentElement;
  d.dataset.mode = mode;
  d.dataset.theme = mode === 'system' ? (matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark') : mode;
  var sc = q.get('scheme') || get('hw-scheme'); d.dataset.scheme = SCHEMES[sc] ? sc : 'hostwatch';
  if (get('hw-side') === 'collapsed' || matchMedia('(min-width: 641px) and (max-width: 900px), (min-width: 641px) and (max-height: 500px) and (pointer: coarse)').matches) d.dataset.side = 'collapsed';   /* tablet and phone landscape start on the rail */
  /* Logo colour: ?logo-colour= (a link, nothing is saved) wins over the saved choice. Teal is gone and Colorway carries its
     idea on; anything else that is not one of the two is the Accent tile. */
  var lc = [q.get('logo-colour'), get('hw-logo-colour')].filter(function(v){ return /^(accent|colorway|teal)$/.test(v); })[0];
  d.dataset.logoColour = lc && lc !== 'accent' ? 'colorway' : 'accent';
  try { localStorage.removeItem('hw-qblur'); } catch (e) {}   /* the blur comparison is decided (no blur); drop its key */
  try { localStorage.removeItem('hw-logo'); } catch (e) {}   /* the mark is decided (Overshoot; no picker); drop its key */
  try { localStorage.removeItem('hw-neu'); } catch (e) {}   /* Card depth is decided (Soft only; Flat is gone); drop its key */
  var stillQ = q.get('still');
  if (stillQ !== null && stillQ !== '0' && stillQ !== 'false') d.classList.add('still');   /* ?still and ?still= are on, like a boolean attribute (c14) */
  var tc = document.getElementById('meta-tc');
  if (tc) tc.content = SCHEMES[d.dataset.scheme][d.dataset.theme][matchMedia('(max-width: 640px)').matches ? 0 : 1];   /* phone: the page colour its top bar sits on; desktop: the sidebar (c15) */
})();
