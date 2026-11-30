// SPDX-License-Identifier: Apache-2.0

export type LogValue = string | number | boolean | undefined;
export type LogFields = Readonly<Record<string, LogValue>>;

export interface Logger {
  info(event: string, fields?: LogFields): void;
  warn(event: string, fields?: LogFields): void;
  error(event: string, fields?: LogFields): void;
}

type Level = keyof Logger;

export function jsonLogger({
  write,
  now = () => new Date(),
}: {
  write: (line: string) => void;
  now?: () => Date;
}): Logger {
  const emit =
    (level: Level) =>
    (event: string, fields: LogFields = {}): void => {
      write(`${JSON.stringify({ ...fields, time: now().toISOString(), level, event })}\n`);
    };
  return { info: emit('info'), warn: emit('warn'), error: emit('error') };
}

export const silentLogger: Logger = {
  info: () => undefined,
  warn: () => undefined,
  error: () => undefined,
};
