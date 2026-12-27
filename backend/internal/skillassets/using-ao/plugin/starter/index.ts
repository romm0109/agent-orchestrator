import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.started", async (event) => {
    const count = ((await ao.storage.get<number>("count")) ?? 0) + 1
    await ao.storage.set("count", count)
    ao.log(`${event.workerName} started in ${event.projectId}`)
    await ao.notify({
      workerId: event.workerId,
      title: `${event.workerName} started`,
      body: `Worker number ${count} since this plugin was turned on.`,
    })
  })
}
