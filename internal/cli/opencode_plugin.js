// Created by "pocketalert hooks install --agent opencode". Installing again
// overwrites this file; "pocketalert hooks uninstall --agent opencode" removes it.
// Works in OpenCode 1 (server) and OpenCode 2 (setup).
import { spawn } from "node:child_process"
import { existsSync } from "node:fs"
import { win32 } from "node:path"

const commands = __COMMANDS__

const waiting = new Map()
process.once("exit", () => {
  for (const entry of waiting.values()) entry.child?.kill()
})

// Windows looks for a bare name in the current folder first, and that is the
// project: a pocketalert.exe in somebody's repository must not run.
const executable = (name) => {
  if (process.platform !== "win32" || win32.isAbsolute(name)) return name
  return (process.env.PATH ?? "")
    .split(";")
    .map((dir) => dir.replaceAll('"', ""))
    .filter((dir) => win32.isAbsolute(dir))
    .map((dir) => `${dir}\\${name}.exe`)
    .find((file) => existsSync(file))
}

// Runs a Pocket Alert hook. Any failure means "no decision", so the prompt in
// OpenCode stays the way to answer.
const run = (command, input, onStart) =>
  new Promise((resolve) => {
    const file = executable(command[0])
    if (!file) return resolve({})
    const child = spawn(file, command.slice(1), { stdio: ["pipe", "pipe", "ignore"], windowsHide: true })
    onStart?.(child)
    let out = ""
    child.stdout.on("data", (chunk) => (out += chunk))
    child.stdin.on("error", () => {})
    child.on("error", () => resolve({}))
    child.on("close", () => {
      try {
        resolve(JSON.parse(out))
      } catch {
        resolve({})
      }
    })
    child.stdin.end(JSON.stringify(input))
  })

const quietly = async (work) => {
  try {
    return await work()
  } catch {
    return undefined
  }
}

// request: { id, cwd, permission, patterns, metadata, fromTool, tool() }
const asked = async (request, reply) => {
  const command = commands.approve ?? commands.notice
  if (!command || waiting.has(request.id)) return
  const entry = {}
  waiting.set(request.id, entry)
  try {
    const tool = request.fromTool ? await quietly(request.tool) : undefined
    if (!waiting.has(request.id)) return
    const input = {
      cwd: request.cwd,
      permission: request.permission,
      patterns: request.patterns,
      tool_name: tool?.name ?? request.permission,
      tool_input: tool?.input ?? request.metadata ?? {},
    }
    // The patterns are not the whole command, so without the tool call there is
    // nothing safe to approve from the phone. Until the tool runs, its input is
    // still being written.
    if (request.fromTool && !(tool?.status === "running" && tool.input)) {
      if (commands.notice) await run(commands.notice, input)
      return
    }
    const answer = await run(command, input, (child) => (entry.child = child))
    if (!waiting.delete(request.id)) return
    if (answer.decision === "approve") await quietly(() => reply("once"))
    if (answer.decision === "block") await quietly(() => reply("reject", answer.reason))
  } finally {
    waiting.delete(request.id)
  }
}

// Answered in OpenCode: stopping the hook takes the question off the phone.
const replied = (id) => {
  const entry = waiting.get(id)
  waiting.delete(id)
  entry?.child?.kill()
}

const notify = (cwd, message) => commands.notify && message && run(commands.notify, { cwd, message })
const stop = (cwd, message, status) => commands.stop && run(commands.stop, { cwd, last_assistant_message: message, status })

const textOf = (parts) =>
  (parts ?? [])
    .filter((part) => part.type === "text" && !part.synthetic)
    .map((part) => part.text)
    .join("\n")
    .trim()

const server = async ({ client, directory }) => {
  const ended = new Map()
  const reply = (request) => async (response, message) => {
    // The typed call of older versions can't carry a message.
    const sent = await quietly(() =>
      client._client.post({
        url: "/permission/{requestID}/reply",
        path: { requestID: request.id },
        body: { reply: response, message },
        headers: { "Content-Type": "application/json" },
      }),
    )
    if (sent?.response?.ok) return
    await client.postSessionIdPermissionsPermissionId({
      path: { id: request.sessionID, permissionID: request.id },
      body: { response },
    })
  }
  const onEvent = async ({ type, properties }) => {
    switch (type) {
      case "permission.asked":
        return asked(
          {
            id: properties.id,
            cwd: directory,
            permission: properties.permission,
            patterns: properties.patterns,
            metadata: properties.metadata,
            fromTool: Boolean(properties.tool),
            tool: async () => {
              const { data } = await client.session.message({
                path: { id: properties.sessionID, messageID: properties.tool.messageID },
              })
              const part = data?.parts.find((p) => p.type === "tool" && p.callID === properties.tool.callID)
              return part && { name: part.tool, input: part.state?.input, status: part.state?.status }
            },
          },
          reply(properties),
        )
      case "permission.replied":
        return replied(properties.requestID ?? properties.permissionID)
      case "question.asked":
        return notify(directory, properties.questions?.[0]?.question)
      case "session.error":
        if (properties.sessionID) {
          ended.set(properties.sessionID, properties.error?.name === "MessageAbortedError" ? "aborted" : "error")
        }
        return
      case "session.idle": {
        const id = properties.sessionID
        const status = ended.get(id)
        ended.delete(id)
        if (!commands.stop || status === "aborted") return
        const { data: session } = await client.session.get({ path: { id } })
        if (!session || session.parentID) return
        const { data: messages } = await client.session.messages({ path: { id } })
        const last = messages?.findLast((m) => m.info.role === "assistant")
        return stop(directory, textOf(last?.parts), status)
      }
    }
  }
  return {
    // Not awaited: an answer from the phone may take minutes.
    event: async ({ event }) => void quietly(() => onEvent(event)),
  }
}

const setup = (ctx) => {
  // Late 1.x versions call setup too, with less in it.
  if (!ctx.event || !ctx.permission || !ctx.session) return
  const directory = ctx.location.directory
  const aborter = new AbortController()

  // Events come from every open project, and only some name their location.
  const sessionHere = async (sessionID) => {
    const session = await ctx.session.get({ sessionID })
    return session?.location?.directory === directory ? session : undefined
  }
  const finished = async (sessionID, status) => {
    if (!commands.stop) return
    const session = await sessionHere(sessionID)
    if (!session || session.parentID) return
    const messages = await ctx.session.context({ sessionID })
    return stop(directory, textOf(messages.findLast((m) => m.type === "assistant")?.content), status)
  }
  const onEvent = async ({ type, data, location }) => {
    switch (type) {
      case "permission.asked":
        if (location?.directory !== directory) return
        return asked(
          {
            id: data.id,
            cwd: directory,
            permission: data.action,
            patterns: data.resources,
            metadata: data.metadata,
            fromTool: data.source?.type === "tool",
            tool: async () => {
              const messages = await ctx.session.context({ sessionID: data.sessionID })
              const message = messages.find((m) => m.id === data.source.messageID)
              const part = message?.content?.find((p) => p.type === "tool" && p.id === data.source.id)
              return part && { name: part.name, input: part.state?.input, status: part.state?.status }
            },
          },
          (decision, message) =>
            ctx.permission.reply({ sessionID: data.sessionID, requestID: data.id, decision, message }),
        )
      case "permission.replied":
        return replied(data.requestID)
      case "form.created":
        if (!(await sessionHere(data.form.sessionID))) return
        return notify(directory, data.form.fields?.[0]?.title ?? data.form.title)
      case "session.execution.succeeded":
        return finished(data.sessionID)
      case "session.execution.failed":
        return finished(data.sessionID, "error")
    }
  }
  void quietly(async () => {
    for await (const event of ctx.event.subscribe({ signal: aborter.signal })) void quietly(() => onEvent(event))
  })
  return () => aborter.abort()
}

export default { id: "pocketalert", server, setup }
