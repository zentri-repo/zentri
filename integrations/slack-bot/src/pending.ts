// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import type { Project, SlackUser } from './coordinator.js';

export interface PendingRequest {
  readonly user: SlackUser;
  readonly projectId: string;
  readonly projectName: string;
  readonly prompt: string;
}

/** ContextDraft is a Slack message held between the shortcut and the modal's submit. */
export interface ContextDraft {
  readonly user: SlackUser;
  readonly text: string;
  readonly responseUrl: string;
  readonly projects: readonly Project[];
}

export type Taken<T> =
  | { readonly ok: true; readonly value: T; readonly restore: () => void }
  | { readonly ok: false; readonly reason: 'expired' | 'wrong_user' };

interface Entry<T> {
  readonly value: T;
  readonly expiresAt: number;
}

/**
 * Pending holds values in memory for one Slack user, under a random key, for
 * a short time. A value is taken once, and only by the user who put it.
 */
export class Pending<T extends { readonly user: SlackUser }> {
  readonly #entries = new Map<string, Entry<T>>();
  readonly #ttlMs: number;
  readonly #now: () => number;
  readonly #maxEntries: number;

  constructor({
    ttlMs = 15 * 60_000,
    now = Date.now,
    maxEntries = 10_000,
  }: { ttlMs?: number; now?: () => number; maxEntries?: number } = {}) {
    this.#ttlMs = ttlMs;
    this.#now = now;
    this.#maxEntries = maxEntries;
  }

  put(value: T): string {
    const key = randomBytes(18).toString('base64url');
    this.#store(key, { value, expiresAt: this.#now() + this.#ttlMs });
    return key;
  }

  take({ key, user }: { key: string; user: SlackUser }): Taken<T> {
    this.#prune();
    const entry = this.#entries.get(key);
    if (entry === undefined || entry.expiresAt <= this.#now()) {
      return { ok: false, reason: 'expired' };
    }
    if (entry.value.user.teamId !== user.teamId || entry.value.user.userId !== user.userId) {
      return { ok: false, reason: 'wrong_user' };
    }
    this.#entries.delete(key);
    return {
      ok: true,
      value: entry.value,
      restore: () => {
        this.#store(key, entry);
      },
    };
  }

  #store(key: string, entry: Entry<T>): void {
    this.#prune();
    if (this.#entries.size >= this.#maxEntries) {
      const oldest = this.#entries.keys().next();
      if (oldest.done !== true) {
        this.#entries.delete(oldest.value);
      }
    }
    this.#entries.set(key, entry);
  }

  #prune(): void {
    const now = this.#now();
    for (const [key, entry] of this.#entries) {
      if (entry.expiresAt > now) {
        return;
      }
      this.#entries.delete(key);
    }
  }
}
