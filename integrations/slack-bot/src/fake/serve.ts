// SPDX-License-Identifier: Apache-2.0
import { parseArgs } from 'node:util';
import { startFakeSlack } from './server.js';

const { values } = parseArgs({
  options: {
    port: { type: 'string', default: '0' },
    host: { type: 'string', default: '127.0.0.1' },
  },
  strict: true,
});

const port = Number.parseInt(values.port, 10);
if (!Number.isSafeInteger(port) || port < 0 || port > 65535) {
  process.stderr.write('--port must be 0..65535\n');
  process.exit(2);
}

const fake = await startFakeSlack({ port, host: values.host });
process.stdout.write(`${JSON.stringify({ url: fake.url })}\n`);

const stop = (): void => {
  void fake.close().then(() => {
    process.exit(0);
  });
};
process.once('SIGTERM', stop);
process.once('SIGINT', stop);
