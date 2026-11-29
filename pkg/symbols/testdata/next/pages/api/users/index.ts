// SPDX-License-Identifier: Apache-2.0

import type { NextApiRequest, NextApiResponse } from "next";

/** Lists users. */
export default async function handler(req: NextApiRequest, res: NextApiResponse) {
  res.json([]);
}

export type UserList = string[];
