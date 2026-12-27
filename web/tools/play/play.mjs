import { SAVED, attach, build, createClock, readAddress, wire } from './panel.mjs';

let { pathname, search, hash } = location;
const saved = sessionStorage.getItem(SAVED);
if (pathname !== '/app.html' && saved) {
  const url = new URL(saved, location.origin);
  [search, hash] = [url.search, url.hash];
  history.replaceState(null, '', url);
}

const at = readAddress(search, hash);
const world = build(at, location.origin);
const network = wire(world, at);
const clock = createClock([Date]);
const real = window.fetch.bind(window);
window.fetch = (url, init) => (String(url).startsWith('/api/') ? network.fetch(url, init) : real(url, init));

history.replaceState(null, '', world.path + search + world.hash);
const script = document.createElement('script');
script.src = '/js/app.js';
script.onload = () => {
  attach(window, { world, network, at, clock, go: (url) => { history.replaceState(null, '', url); location.reload(); } });
  if (!localStorage.getItem('hw-tune') && !matchMedia('(max-width: 640px)').matches) document.querySelector('.play-mark').click();
};
document.body.append(script);
