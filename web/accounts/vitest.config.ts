// SPDX-License-Identifier: Apache-2.0
// Tests run inside workerd against a local D1. Every secret here is made fresh for the run.
import { cloudflareTest, readD1Migrations } from '@cloudflare/vitest-plugin';
import { generateKeyPairSync, randomBytes } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [
    cloudflareTest(async () => {
      const { privateKey, publicKey } = generateKeyPairSync('ed25519');
      const signingKey = privateKey.export({ format: 'jwk' });
      return {
        wrangler: { configPath: './wrangler.jsonc' },
        miniflare: {
          bindings: {
            TEST_MIGRATIONS: await readD1Migrations(
              fileURLToPath(new URL('./migrations', import.meta.url)),
            ),
            TEST_LICENSE_PUBLIC_KEY: publicKey.export({ format: 'jwk' }).x ?? '',
            PUBLIC_URL: 'https://accounts.example.com',
            ENVIRONMENT: 'production',
            ADMIN_EMAIL: 'admin@example.com',
            LICENSE_SIGNING_KEY: JSON.stringify(signingKey),
            RATE_LIMIT_SECRET: randomBytes(32).toString('hex'),
            TURNSTILE_SITE_KEY: '1x00000000000000000000AA',
            TURNSTILE_SECRET_KEY: '1x0000000000000000000000000000000AA',
            RESEND_API_KEY: '',
          },
        },
      };
    }),
  ],
  test: {
    include: ['test/**/*.test.ts'],
    setupFiles: ['./test/setup.ts'],
  },
});
