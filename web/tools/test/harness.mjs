import { readFileSync, readdirSync, existsSync } from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { JSDOM } from 'jsdom';

const web = path.join(import.meta.dirname, '../..');
const read = (file) => readFileSync(path.join(web, file), 'utf8');
const scripts = (dir, pattern) => (existsSync(path.join(web, dir)) ? readdirSync(path.join(web, dir)).filter((n) => pattern.test(n)).sort().map((n) => `${dir}/${n}`) : []);

export function bundle(build) {
  return [
    ...scripts('static/js/api', /\.js$/),
    ...scripts('static/js', /^\d\d-.*\.js$/),
    ...(build === 'dev' ? scripts('dev', /\.js$/) : []),
    ...scripts('static/js', /^boot\.js$/),
  ].map(read).join('');
}

function stub(window) {
  const none = () => {};
  const observer = class { observe = none; unobserve = none; disconnect = none; };
  Object.assign(window, {
    matchMedia: (query) => ({ matches: false, media: query, addEventListener: none, removeEventListener: none }),
    IntersectionObserver: observer,
    ResizeObserver: observer,
    CSS: { escape: (v) => String(v).replace(/[^\w-]/g, (c) => `\\${c}`) },
    scrollTo: none,
  });
  Object.assign(window.Element.prototype, {
    animate: () => ({ finished: new Promise(none), cancel: none }),
    getAnimations: () => [],
    scrollIntoView: none,
    scrollTo: none,
    scrollBy: none,
    setPointerCapture: none,
  });
}

export async function boot(t, { build = 'dev', url = 'http://hub.test/?still', globals = {}, storage = {} } = {}) {
  const dom = new JSDOM(read('static/index.html').replace(/<script[^>]*><\/script>/g, ''), { url, pretendToBeVisual: true, runScripts: 'outside-only' });
  const { window } = dom;
  t.after(() => window.close());
  stub(window);
  Object.assign(window, globals);
  for (const [key, value] of Object.entries(storage)) window.localStorage.setItem(key, value);
  const context = dom.getInternalVMContext();
  const errors = [];
  window.addEventListener('error', (event) => errors.push(event.message));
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
    go: async (hash) => {
      window.location.hash = hash;
      await new Promise((resolve) => setTimeout(resolve, 0));
    },
    click: async (selector) => {
      const element = window.document.querySelector(selector);
      if (!element) throw new Error(`no element ${selector}`);
      element.click();
      await settle();
    },
  };
}
