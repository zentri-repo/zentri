// SPDX-License-Identifier: Apache-2.0
declare namespace Cloudflare {
  interface Env {
    TEST_MIGRATIONS: import('cloudflare:test').D1Migration[];
    /** The public half of LICENSE_SIGNING_KEY, base64url. */
    TEST_LICENSE_PUBLIC_KEY: string;
  }
}
