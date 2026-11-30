// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from '@playwright/test';

// The smoke and accessibility tests serve the built site (`pnpm build`
// first). They use the installed Google Chrome, so no browser download is
// needed locally or on GitHub's ubuntu runners.
export default defineConfig({
  testDir: 'test/e2e',
  forbidOnly: !!process.env['CI'],
  reporter: process.env['CI'] ? 'github' : 'list',
  use: {
    baseURL: 'http://127.0.0.1:4402',
    channel: 'chrome',
  },
  webServer: {
    command: 'node test/e2e/serve.mjs 4402',
    url: 'http://127.0.0.1:4402',
    reuseExistingServer: false,
  },
});
