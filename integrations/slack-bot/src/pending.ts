// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import type { SlackUser } from './coordinator.js';

export interface PendingRequest {
  readonly user: SlackUser;
  readonly projectId: string;
  readonly projectName: string;
  readonly prompt: string;
}

export type Taken =
  | { readonly ok: true; readonly request: PendingRequest; readonly restore: () => void }
  | { readonly ok: false; readonly reason: 'expired' | 'wrong_user' };

interface Entry {
  readonly request: PendingRequest;
  readonly expiresAt: number;
}

export class PendingRequests {
  readonly #entries = new Map<string, Entry>();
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

  put(request: PendingRequest): string {
    const key = randomBytes(18).toString('base64url');
    this.#store(key, { request, expiresAt: this.#now() + this.#ttlMs });
    return key;
  }

  take({ key, user }: { key: string; user: SlackUser }): Taken {
    this.#prune();
    const entry = this.#entries.get(key);
    if (entry === undefined || entry.expiresAt <= this.#now()) {
      return { ok: false, reason: 'expired' };
    }
    if (entry.request.user.teamId !== user.teamId || entry.request.user.userId !== user.userId) {
      return { ok: false, reason: 'wrong_user' };
    }
    this.#entries.delete(key);
    return {
      ok: true,
      request: entry.request,
      restore: () => {
        this.#store(key, entry);
      },
    };
  }

  #store(key: string, entry: Entry): void {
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
