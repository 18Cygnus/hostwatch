import assert from 'node:assert/strict';
import vm from 'node:vm';
import { JSDOM } from 'jsdom';
import { bundle, read } from '../bundle.mjs';


function stub(window) {
  const none = () => {};
  const observer = class { observe = none; unobserve = none; disconnect = none; };
  const intersecting = class extends observer {
    constructor(seen) {
      super();
      this.observe = (target) => seen([{ target, isIntersecting: true }]);
    }
  };
  Object.assign(window, {
    matchMedia: (query) => ({ matches: false, media: query, addEventListener: none, removeEventListener: none }),
    IntersectionObserver: intersecting,
    ResizeObserver: observer,
    CSS: { escape: (v) => String(v).replace(/[^\w-]/g, (c) => `\\${c}`) },
    scrollTo: none,
  });
  window.document.elementsFromPoint = () => [];
  Object.assign(window.Element.prototype, {
    animate: () => ({ finished: new Promise(none), cancel: none }),
    getAnimations: () => [],
    scrollIntoView: none,
    scrollTo: none,
    scrollBy: none,
    setPointerCapture: none,
  });
}

export async function boot(t, { build = 'dev', url = 'http://hub.test/?still', globals = {}, storage = {}, session = {} } = {}) {
  const dom = new JSDOM(read('static/index.html').replace(/<script[^>]*><\/script>/g, ''), { url, pretendToBeVisual: true, runScripts: 'outside-only' });
  const { window } = dom;
  t.after(() => window.close());
  stub(window);
  Object.assign(window, globals);
  for (const [key, value] of Object.entries(storage)) window.localStorage.setItem(key, value);
  for (const [key, value] of Object.entries(session)) window.sessionStorage.setItem(key, value);
  const context = dom.getInternalVMContext();
  const errors = [];
  window.addEventListener('error', (event) => errors.push(event.message));
  t.after(() => assert.deepEqual(errors, [], 'errors thrown by the page'));
  const run = (code) => new vm.Script(code).runInContext(context);
  run(read('static/js/theme-boot.js'));
  run(bundle(build));
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  await settle();
  return {
    window,
    document: window.document,
    run,
    errors,
    settle,
    go: (hash) =>
      new Promise((resolve) => {
        if (window.location.hash === hash) return resolve(run('route()'));
        window.addEventListener('hashchange', () => resolve(), { once: true });
        window.location.hash = hash;
      }),
    click: async (selector) => {
      const element = window.document.querySelector(selector);
      if (!element) throw new Error(`no element ${selector}`);
      element.click();
      await settle();
    },
  };
}

export function fromAfternoon(t) {
  const real = Date.now, started = real(), afternoon = Date.parse(`${new Date(started).toISOString().slice(0, 10)}T07:00:00Z`);
  t.after(() => { Date.now = real; });
  Date.now = () => afternoon + real() - started;
}

export async function until(check, what = 'condition', ms = 8000) {
  const end = Date.now() + ms;
  for (;;) {
    const value = check();
    if (value) return value;
    if (Date.now() > end) throw new Error(`timed out waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
}

export async function release(t, hub, { url = 'http://hub.test/', storage, session, globals = {} } = {}) {
  const app = await boot(t, { build: 'release', url, storage, session, globals: { fetch: hub.fetch, TextDecoder, Response, ...globals } });
  app.view = () => app.document.getElementById('view').textContent;
  t.after(() => {
    app.run('STORE.stream.stop()');
    hub.cut();
  });
  return app;
}

export function onIosHomeScreen(app, share) {
  for (const [name, value] of Object.entries({ standalone: true, maxTouchPoints: 5, share })) Object.defineProperty(app.window.navigator, name, { value, configurable: true });
}
