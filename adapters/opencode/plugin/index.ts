// SPDX-License-Identifier: Apache-2.0
//
// Zentri's OpenCode plugin. zentri writes it into a session's worktree at
// .zentri/opencode/plugin/ and loads it through OPENCODE_CONFIG_CONTENT. It
// holds no secret: it runs `zentri hook opencode <event>`, which reads the
// session token itself. Only erasable TypeScript syntax, so Node can strip
// the types as well as Bun.

import { spawn } from "node:child_process"
import { Plugin } from "@opencode/plugin"

// The zentri binary; zentri writes its own absolute path here.
const ZENTRI: string = "@ZENTRI@"

// The tools that write files. Every call to one claims its files first.
const EDIT_TOOLS = new Set(["edit", "write", "patch"])
// zentri decides a pre-edit within 10 s; this only catches a hung process.
const HOOK_TIMEOUT_MS = 15_000
// The context hook runs before every model request. Notices are fetched at
// most this often.
const DIGEST_EVERY_MS = 15_000
const NO_WORKAROUND = "Do not write the file another way."

type HookResult = { decision?: string; reason?: string; context?: string }

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// runHook runs one zentri hook with the payload on stdin and returns its
// JSON answer, or null when zentri printed nothing, which it does only
// outside a session. It rejects when zentri cannot start, exits non-zero,
// hangs, or answers with something that is not JSON.
function runHook(event: string, cwd: string, payload: unknown): Promise<HookResult | null> {
  return new Promise((resolve, reject) => {
    const child = spawn(ZENTRI, ["hook", "opencode", event], { cwd, stdio: ["pipe", "pipe", "pipe"] })
    let stdout = ""
    let stderr = ""
    let settled = false
    const finish = (err: Error | null, result: HookResult | null = null) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (err) reject(err)
      else resolve(result)
    }
    const timer = setTimeout(() => {
      child.kill("SIGKILL")
      finish(new Error(`zentri hook ${event} did not answer within ${HOOK_TIMEOUT_MS / 1000} s`))
    }, HOOK_TIMEOUT_MS)
    child.stdout.setEncoding("utf8")
    child.stdout.on("data", (chunk: string) => {
      stdout += chunk
    })
    child.stderr.setEncoding("utf8")
    child.stderr.on("data", (chunk: string) => {
      stderr += chunk
    })
    child.on("error", (err: Error) => finish(err))
    child.on("close", (code: number | null) => {
      if (code !== 0) {
        finish(new Error(`zentri hook ${event} exited with ${code}: ${stderr.trim().slice(0, 500)}`))
        return
      }
      try {
        finish(null, stdout.trim() === "" ? null : (JSON.parse(stdout) as HookResult))
      } catch (err) {
        finish(new Error(`zentri hook ${event} printed something that is not JSON: ${message(err)}`))
      }
    })
    // zentri may exit before it reads all of stdin.
    child.stdin.on("error", () => {})
    child.stdin.end(JSON.stringify(payload))
  })
}

export default Plugin.define({
  id: "zentri",
  async setup(ctx) {
    const cwd = ctx.location.directory
    // Text for the model, passed on with the next request.
    const pending: string[] = []
    let started = false
    let lastDigest = 0

    // Claim before every edit. A throw rejects the tool call, and the model
    // reads the message.
    await ctx.tool.hook("execute.before", async (call) => {
      if (!EDIT_TOOLS.has(call.tool)) return
      let result: HookResult | null
      try {
        result = await runHook("pre-edit", cwd, { tool: call.tool, cwd, input: call.input })
      } catch (err) {
        throw new Error(`Zentri could not check this edit (${message(err)}), so it refuses it. ${NO_WORKAROUND}`)
      }
      if (result === null) return
      if (result.decision !== "allow") {
        throw new Error(result.reason || `Zentri refused this edit. ${NO_WORKAROUND}`)
      }
      if (result.context) pending.push(result.context)
    })

    // After a shell command, report changed files another session holds. A
    // throw here would be a defect, so failures are dropped.
    await ctx.tool.hook("execute.after", async (call) => {
      if (call.tool !== "shell") return
      try {
        const result = await runHook("post-shell", cwd, { tool: call.tool, cwd, input: call.input })
        if (result?.context) pending.push(result.context)
      } catch {
        // post-shell only informs; the pre-commit hook checks again.
      }
    })

    // Pass on notices and anything the hooks above had to say.
    await ctx.session.hook("context", async (request) => {
      try {
        const now = Date.now()
        if (!started || now - lastDigest >= DIGEST_EVERY_MS) {
          const event = started ? "prompt" : "session-start"
          started = true
          lastDigest = now
          try {
            const result = await runHook(event, cwd, { cwd })
            if (result?.context) pending.push(result.context)
          } catch {
            // Notices wait for the next fetch.
          }
        }
        if (pending.length > 0) {
          request.system.push({ type: "text", text: pending.splice(0).join("\n\n") })
        }
      } catch {
        // A throw here would be a defect.
      }
    })
  },
})
