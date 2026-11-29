// SPDX-License-Identifier: Apache-2.0

import express from "express";
import axios from "axios";

const app = express();
const router = express.Router();

/**
 * Parses an invoice from JSON. Throws on bad input.
 * @param raw the JSON text
 */
export function parseInvoice(raw: string): Invoice {
  return JSON.parse(raw);
}

// Sends an invoice by email.
// Retries twice.
export async function sendInvoice(id: string): Promise<void> {}

export const totalOf = (inv: Invoice): number => inv.lines.length;

export const formatMoney = function (cents: number) {
  return `${cents / 100}`;
};

export const TAX_RATE = 0.2;

export function overloaded(a: string): string;
export function overloaded(a: number): number;
export function overloaded(a: unknown) {
  return a;
}

/** An invoice. */
export interface Invoice {
  id: string;
  lines: Line[];
}

export type Line = { amount: number };

export enum Status {
  Draft,
  Sent,
}

export class InvoiceService {
  send(): void {}
}

export abstract class Repo<T> {
  abstract get(id: string): T;
}

export declare function external(x: number): void;

function voidInvoice(id: string) {}
function internalHelper() {}

export { voidInvoice as cancelInvoice };
export { helper } from "./helper";
export * from "./other";

app.get("/invoices/:id", (req, res) => res.json({}));
router.post('/invoices', auth, createInvoice);
app.all(`/health`, health);
axios.get("/remote", { timeout: 1 });
app.get("/no-handler");
app.get(`/users/${id}`, h);

export default voidInvoice;
