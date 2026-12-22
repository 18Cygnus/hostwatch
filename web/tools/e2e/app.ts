import { expect, test, type Page } from '@playwright/test';
import path from 'node:path';

export const web = path.join(__dirname, '../..');
export const targets = { prototype: '/prototype/app.html', u1: '/index.html' };
export type Target = keyof typeof targets;
export const routes = ['overview', 'overview/db-primary', 'incidents', 'uptime', 'logs', 'alerts', 'settings'];
export const themes = ['light', 'dark'];

const geist = 'U+0000-02CC,U+02CE-02D7,U+02DA,U+02DC-0301,U+0303-0304,U+0308-0309,U+0323,U+0329,U+0400-052F,U+1C80-1C8A,U+1D00-1DBF,U+1E00-1EFF,U+2000-206F,U+20A0-20C4,U+2113,U+2116,U+2122,U+2191,U+2193,U+2212,U+2215,U+2C60-2C7F,U+2DE0-2DFF,U+A640-A69F,U+A720-A7FF,U+FE2E-FE2F,U+FEFF,U+FFFD';
const mono = 'U+0000-02CC,U+02CE-02D7,U+02DA,U+02DC-0301,U+0303-0304,U+0308-0309,U+0323,U+0329,U+0370-0377,U+037A-037F,U+0384-038A,U+038C,U+038E-03A1,U+03A3-052F,U+1C80-1C8A,U+1D00-1DBF,U+1E00-1EFF,U+2000-206F,U+20A0-20C4,U+2113,U+2116,U+2122,U+2191,U+2193,U+2212,U+2215,U+2C60-2C7F,U+2DE0-2DFF,U+A640-A69F,U+A720-A7FF,U+FE2E-FE2F,U+FEFF,U+FFFD';
const face = (origin: string, family: string, file: string, weight: string, range: string) =>
  `@font-face{font-family:'${family}';src:url(${origin}/fonts/${file}.woff2) format('woff2');font-weight:${weight};font-style:normal;font-display:swap;unicode-range:${range}}`;

export async function prepare(page: Page, storage: Record<string, string> = {}) {
  await page.route('**/prototype/**', (route) => {
    return route.fulfill({ path: path.join(web, 'app.html') });
  });
  const origin = test.info().project.use.baseURL!;
  await page.route('https://fonts.googleapis.com/**', (route) =>
    route.fulfill({ contentType: 'text/css', body: face(origin, 'Geist', 'Geist', '400 600', geist) + face(origin, 'JetBrains Mono', 'JetBrainsMono', '400 700', mono) }),
  );
  await page.route('https://fonts.gstatic.com/**', (route) => route.abort());
  await page.clock.setFixedTime(new Date('2026-12-21T09:00:00+07:00'));
  await page.addInitScript((saved) => {
    let seed = 1;
    Math.random = () => (seed = (seed * 48271) % 2147483647) / 2147483647;
    if (location.protocol.startsWith('http')) for (const [key, value] of Object.entries(saved)) localStorage.setItem(key, value);
  }, storage);
}

export async function visit(page: Page, target: Target, hash = 'overview', query = 'still') {
  await page.goto('about:blank');
  await page.goto(`${targets[target]}?${query}#/${hash}`);
  await page.evaluate(() => document.fonts.ready);
  await expect(page.locator('#view > *').first()).toBeAttached();
}

export function errors(page: Page) {
  const seen: string[] = [];
  page.on('pageerror', (error) => seen.push(`pageerror ${error.message}`));
  page.on('console', (message) => {
    if (message.type() === 'error' && !message.text().includes('interactive-widget')) seen.push(`console ${message.text()}`);
  });
  return seen;
}

export const dom = (page: Page) =>
  page.evaluate(() => {
    const body = document.body.cloneNode(true) as HTMLElement;
    body.querySelectorAll('script').forEach((script) => script.remove());
    body.querySelector('#lpending-t')?.replaceChildren();
    body.querySelectorAll('[data-drt]').forEach((digits) => digits.removeAttribute('data-drt'));
    const root = document.documentElement;
    return {
      hash: location.hash,
      root: `${root.className} ${JSON.stringify({ ...root.dataset })}`,
      favicon: (document.getElementById('favicon') as HTMLLinkElement).href,
      themeColor: document.querySelector<HTMLMetaElement>('#meta-tc')!.content,
      focus: document.activeElement === document.body ? 'body' : document.activeElement?.outerHTML.slice(0, 120),
      body: body.innerHTML,
    };
  });
