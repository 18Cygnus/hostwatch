import { SAVED, attach, build, createClock, resume, wire } from './panel.mjs';

const { search } = location;
const at = resume(location, sessionStorage.getItem(SAVED));
const world = build(at, location.origin);
const network = wire(world, at);
const clock = createClock([Date]);
const real = window.fetch.bind(window);
window.fetch = (url, init) => (String(url).startsWith('/api/') ? network.fetch(url, init) : real(url, init));

history.replaceState(null, '', world.path + search + world.hash);
window.SharedWorker = undefined;
const script = document.createElement('script');
script.src = '/js/app.js';
script.onload = () => {
  attach(window, { world, network, at, clock, go: (url) => { history.replaceState(null, '', url); location.reload(); } });
  if (!localStorage.getItem('hw-tune') && !matchMedia('(max-width: 640px)').matches) document.querySelector('.play-mark').click();
};
document.body.append(script);
