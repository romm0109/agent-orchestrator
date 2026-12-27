import type { Ao } from "./ao-plugin.d.ts"

const TEST_COMMAND = "npm test"
const REVIEWER = "Security"

export default (ao: Ao) => {
  ao.on("worker.finished", async (event) => {
    const worker = await ao.worker(event.workerId)
    if (!worker.prs.some((pr) => pr.state === "open" || pr.state === "draft")) return

    const tests = await event.run("Run the tests", TEST_COMMAND)
    if (!tests.ok) {
      await event.sendBack("Send the worker back", `The tests fail (${TEST_COMMAND}). Fix them:\n${tests.output.slice(-4000)}`)
      return
    }

    const review = await event.review(`Ask ${REVIEWER} to review`, REVIEWER)
    if (review.verdict !== "approved") return

    await event.ask("Ask the user", "The checks passed. Happy with this?", ["Yes", "Not yet"])
  })

  ao.ui.add({
    id: "test-again",
    near: "worker.header",
    render: (worker) =>
      ao.ui.button("Test again", () => ao.message(worker.workerId, `Run ${TEST_COMMAND} again and fix any failures.`), { icon: "refresh", kind: "quiet" }),
  })
}
