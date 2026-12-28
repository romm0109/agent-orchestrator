// agent-orchestrator: managed opencode-v2 reviewer guard (do not edit)
//
// OpenCode 2 checks each program in a shell command against the permission
// rules, but not assignments, so `export NODE_OPTIONS=...; npm test` would pass
// as `npm test`. This checks the whole command.
const SINGLE_COMMAND = /^(?:git|gh api|ao review|printf) [^;&|\r\n]*$/
const SUBMIT_PIPELINE = /^printf '%s' '[^'|;&\r\n]*' \| ao review [^;&|\r\n]*$/
const DENIED =
  "PullCrew runs only one approved command at a time, exactly as written, with no variable assignments or chaining."

export default {
  id: "agent-orchestrator.review-guard",
  async setup(context) {
    const listed = new Set(context.options.commands)
    const commands = new Map()
    const approved = (command) =>
      typeof command === "string" &&
      (listed.has(command.trim()) || SINGLE_COMMAND.test(command.trim()) || SUBMIT_PIPELINE.test(command.trim()))

    await context.tool.hook("execute.before", (call) => {
      if (call.tool === "shell") commands.set(call.id, call.input?.command)
    })
    await context.tool.hook("execute.after", (call) => {
      commands.delete(call.id)
    })
    await context.permission.hook("evaluate", (request) => {
      if (request.action !== "shell" || request.effect === "deny") return
      const allowed = approved(commands.get(request.source?.id))
      request.effect = allowed ? "allow" : "deny"
      if (!allowed) request.message = DENIED
    })
  },
}
