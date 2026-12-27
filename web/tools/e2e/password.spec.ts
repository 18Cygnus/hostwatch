import { expect, test } from '@playwright/test';
import { mkdtempSync, rmSync } from 'node:fs';
import http from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { buildHub, errors, startHub } from './app';

const hubPort = 4186, frontPort = 4187;
const origin = `http://127.0.0.1:${frontPort}`;
const password = 'correct horse battery';
const next = 'another long passphrase';
const HELD_MS = 5000;

declare const STORE: { state: { me: unknown }; request: (method: string, path: string, body: unknown) => Promise<unknown> };

let dir = '';
let hub: Awaited<ReturnType<typeof startHub>> | undefined;
let front: http.Server | undefined;
let changedAt = 0;

test.use({ baseURL: origin });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  dir = mkdtempSync(path.join(tmpdir(), 'hw-password-'));
  buildHub(dir);
  hub = await startHub(dir, `127.0.0.1:${hubPort}`);
  front = http.createServer((asked, reply) => {
    const upstream = http.request({ port: hubPort, host: '127.0.0.1', path: asked.url, method: asked.method, headers: asked.headers }, (answer) => {
      const deliver = () => {
        reply.writeHead(answer.statusCode!, answer.rawHeaders);
        answer.pipe(reply);
      };
      if (asked.url !== '/api/v1/me/password') return deliver();
      changedAt = Date.now();
      setTimeout(deliver, HELD_MS);
    });
    upstream.on('error', () => reply.destroy());
    reply.on('close', () => upstream.destroy());
    asked.pipe(upstream);
  });
  await new Promise<void>((resolve) => front!.listen(frontPort, '127.0.0.1', resolve));
});

test.afterAll(async () => {
  front?.closeAllConnections();
  front?.close();
  await hub?.stop();
  rmSync(dir, { recursive: true, force: true });
});

const streamOf = (cookie: string) => new Promise<{ ended: Promise<{ at: number; text: string }> }>((resolve, reject) => {
  http.get({ port: hubPort, host: '127.0.0.1', path: '/api/v1/stream', headers: { Cookie: cookie } }, (answer) => {
    let text = '';
    const ended = new Promise<{ at: number; text: string }>((done) => answer.on('close', () => done({ at: Date.now(), text })));
    answer.on('data', (chunk) => {
      text += chunk;
      if (text.includes('event: hello')) resolve({ ended });
    });
  }).on('error', reject);
});

test('FR_AUTH_03_3 S4 P2-1 the tab that changes its password stays signed in when the reply is 5 s late', async ({ page, context }) => {
  const setup = await page.request.post('/api/v1/setup/bootstrap', {
    headers: { Origin: origin },
    data: { setup_code: hub!.code, recovery_key_saved: true, email: 'admin@example.com', display_name: 'Ada Lovelace', password, public_url: origin, timezone: 'Asia/Jakarta' },
  });
  expect(setup.status()).toBeLessThan(300);
  const seen = errors(page);
  const streams: number[] = [];
  page.on('response', (response) => response.url().endsWith('/api/v1/stream') && streams.push(response.status()));
  await page.goto('/#/overview');
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');

  const [held] = await context.cookies();
  const cookie = `${held.name}=${held.value}`;
  const copy = await streamOf(cookie);
  await page.evaluate(() => {
    Object.assign(window, { hwSignedOut: false });
    setInterval(() => STORE.state.me || Object.assign(window, { hwSignedOut: true }), 10);
  });
  const changed = page.evaluate(([current_password, new_password]) =>
    STORE.request('POST', '/me/password', { current_password, new_password }).then(() => 'changed', (error: Error) => error.message), [password, next]);

  const ended = await copy.ended;
  expect(ended.at - changedAt).toBeLessThan(1000);
  expect(ended.text).not.toContain('event: bye');
  expect((await (await fetch(`${origin}/api/v1/me`, { headers: { Cookie: cookie } })).json()).code).toBe('unauthenticated');
  await page.waitForTimeout(2000);
  await page.evaluate(() => (location.hash = '#/incidents'));
  expect(await changed).toBe('changed');
  expect(await page.evaluate(() => (window as any).hwSignedOut)).toBe(false);

  expect(streams).toContain(401);
  await expect.poll(() => streams.at(-1)).toBe(200);
  await expect(page.locator('#sb-live')).toHaveAttribute('data-tip', 'Live');
  await expect(page.locator('#gate')).toBeHidden();
  await expect(page.locator('#view')).toContainText('Fleet health');
  expect(seen.filter((line) => !line.includes('401'))).toEqual([]);
});
