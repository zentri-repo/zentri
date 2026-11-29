// SPDX-License-Identifier: Apache-2.0

import express from "express";

const app = express();

/** Starts the server. */
export function start(port) {
  app.listen(port);
}

export class Server {}

app.get("/status", (req, res) => res.send("ok"));
app.delete("/sessions/:id", function (req, res) {});
fetch.get("/x", () => {});
