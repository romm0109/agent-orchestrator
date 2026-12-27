import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.started", async (event) => {
    const count = await event.step("Count the worker", async () => {
      const next = ((await ao.storage.get<number>("count")) ?? 0) + 1
      await ao.storage.set("count", next)
      return next
    })
    ao.log(`${event.workerName} started in ${event.projectId}`)
    await event.notify("Tell the user", {
      title: `${event.workerName} started`,
      body: `Worker number ${count} since this plugin was turned on.`,
    })
  })
}
