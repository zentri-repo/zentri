// SPDX-License-Identifier: Apache-2.0
//
// Drives the rendered OpenCode plugin the way OpenCode does: setup with a
// context, then the hooks it registered. The stand-in zentri answers with
// what ZENTRI_FAKE_MODE says and logs each call to ZENTRI_FAKE_LOG.
//
// Usage: node opencode_driver.mjs <plugin dir> <work dir> <log> <zentri>

import assert from "node:assert/strict"
import { chmodSync, existsSync, readFileSync } from "node:fs"
import path from "node:path"
import { pathToFileURL } from "node:url"

const [pluginDir, workDir, log, zentri] = process.argv.slice(2)
const { default: plugin } = await import(pathToFileURL(path.join(pluginDir, "index.ts")).href)
assert.equal(plugin.id, "zentri")

const hooks = new Map()
const register = (domain) => async (name, callback) => {
  hooks.set(`${domain}.${name}`, callback)
  return { dispose() {} }
}
await plugin.setup({
  location: { directory: workDir },
  tool: { hook: register("tool") },
  session: { hook: register("session") },
})
assert.deepEqual([...hooks.keys()].sort(), ["session.context", "tool.execute.after", "tool.execute.before"])
const before = hooks.get("tool.execute.before")
const after = hooks.get("tool.execute.after")
const context = hooks.get("session.context")

// Each call logs "<cwd>|<args>|<stdin>".
const calls = () =>
  existsSync(log)
    ? readFileSync(log, "utf8")
        .split("\n")
        .filter(Boolean)
        .map((line) => {
          const [cwd, args, ...stdin] = line.split("|")
          return { cwd, args, stdin: stdin.join("|") }
        })
    : []
const last = () => calls().at(-1)
const mode = (m) => {
  process.env.ZENTRI_FAKE_MODE = m
}
const call = (tool, input) => ({ tool, input, sessionID: "ses", agent: "build", messageID: "msg", id: "call", codemode: false })

// An allowed edit claims the file from the session's directory.
mode("allow")
await before(call("edit", { path: "a.txt", oldString: "a", newString: "b" }))
assert.equal(last().cwd, workDir)
assert.equal(last().args, "hook opencode pre-edit")
assert.deepEqual(JSON.parse(last().stdin), {
  tool: "edit",
  cwd: workDir,
  input: { path: "a.txt", oldString: "a", newString: "b" },
})
await before(call("write", { path: "b.txt", content: "x" }))
await before(call("patch", { patchText: "*** Begin Patch\n*** End Patch" }))
assert.equal(calls().length, 3)

// Tools that write no file are not checked.
await before(call("read", { path: "a.txt" }))
await before(call("shell", { command: "ls" }))
assert.equal(calls().length, 3)

// A denial rejects the call with zentri's reason.
mode("deny")
await assert.rejects(before(call("edit", { path: "a.txt" })), { message: "bob holds a.txt. Do not write it another way." })

// A failure, junk, or a zentri that cannot start rejects the call too.
mode("fail")
await assert.rejects(before(call("edit", { path: "a.txt" })), (err) => {
  assert.match(err.message, /could not check this edit .*exited with 3: boom/)
  assert.match(err.message, /Do not write the file another way\.$/)
  return true
})
mode("junk")
await assert.rejects(before(call("write", { path: "a.txt" })), /not JSON/)
mode("allow")
chmodSync(zentri, 0o600)
await assert.rejects(before(call("edit", { path: "a.txt" })), /could not check this edit/)
chmodSync(zentri, 0o700)

// zentri prints nothing outside a session, and the edit goes ahead.
mode("silent")
await before(call("edit", { path: "a.txt" }))

// post-shell runs after shell only and never throws.
const n = calls().length
await after({ ...call("edit", { path: "a.txt" }), status: "completed", result: {} })
assert.equal(calls().length, n)
mode("fail")
await after({ ...call("shell", { command: "make fmt" }), status: "completed", result: {} })
assert.equal(last().args, "hook opencode post-shell")
mode("allow")
await after({ ...call("shell", { command: "make fmt" }), status: "error", error: {} })

// The first request starts the session and passes on everything pending.
const request = () => ({ system: [{ type: "text", text: "base" }], messages: [], options: {} })
let req = request()
await context(req)
assert.equal(last().args, "hook opencode session-start")
assert.deepEqual(req.system, [
  { type: "text", text: "base" },
  {
    type: "text",
    text: [
      "from pre-edit",
      "from pre-edit",
      "from pre-edit",
      "from post-shell",
      "from session-start",
    ].join("\n\n"),
  },
])

// The next requests fetch notices at most every 15 s.
req = request()
const m = calls().length
await context(req)
assert.equal(calls().length, m)
assert.deepEqual(req.system, [{ type: "text", text: "base" }])

const now = Date.now()
Date.now = () => now + 16_000
mode("fail")
req = request()
await context(req)
assert.equal(last().args, "hook opencode prompt")
assert.deepEqual(req.system, [{ type: "text", text: "base" }])

Date.now = () => now + 32_000
mode("allow")
req = request()
await context(req)
assert.deepEqual(req.system.at(-1), { type: "text", text: "from prompt" })

console.log("ok")
