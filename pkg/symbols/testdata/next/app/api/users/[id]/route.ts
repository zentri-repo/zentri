// SPDX-License-Identifier: Apache-2.0

import { NextResponse } from "next/server";

/** Returns one user. */
export async function GET(req: Request, { params }: { params: { id: string } }) {
  return NextResponse.json({ id: params.id });
}

export const PATCH = async (req: Request) => NextResponse.json({});

async function remove(req: Request) {
  return new Response(null, { status: 204 });
}

export { remove as DELETE };

export function toUser(row: unknown): User {
  return row as User;
}

export interface User {
  id: string;
}
