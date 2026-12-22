import { defineConfig, devices } from '@playwright/test';

const address = '127.0.0.1:4173';
const use = { baseURL: `http://${address}`, viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'en-US', timezoneId: 'Asia/Jakarta' };

export default defineConfig({
  testDir: '.',
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  reporter: [['list']],
  outputDir: '../test-results',
  snapshotPathTemplate: '../test-results-baseline/{projectName}/{arg}{ext}',
  expect: { toHaveScreenshot: { maxDiffPixels: 0, threshold: 0, animations: 'disabled', caret: 'hide' } },
  webServer: {
    command: `go run ../../../cmd/hw hub --listen ${address} --data-dir ../test-results-hub/data --config-dir ../test-results-hub/config --log-level warn`,
    url: use.baseURL,
    timeout: 240_000,
  },
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'], ...use } },
    { name: 'firefox', use: { ...devices['Desktop Firefox'], ...use } },
    { name: 'webkit', use: { ...devices['Desktop Safari'], ...use } },
  ],
});
