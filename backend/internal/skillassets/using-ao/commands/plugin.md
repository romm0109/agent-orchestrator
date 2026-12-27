# ao plugin

A plugin is a small TypeScript program that Orchestrator runs. It adds to the
app itself: it reacts to what happens there. Write one when the user asks for
something like "tell me whenever a worker starts".

Use something else when it fits better: `ao automation` or a routine for work
on a schedule, and a normal change to the repository for the user's own code.

## What a plugin can do in this version

| Kind | Name in `uses` | What it does |
|---|---|---|
| Event | `worker.started` | A worker was created. Your function gets `workerId`, `workerName` and `projectId` |
| Action | `notify` | `ao.notify({ workerId, title, body? })` shows the user a notification that opens the worker |
| Always there | - | `ao.storage` saves up to 5 MB of JSON, `ao.log` writes to the plugin's log |

That is the whole list. [plugin/ao-plugin.d.ts](../plugin/ao-plugin.d.ts) has
the exact types. If the user wants something that is not on it, say so before
you write anything. Never invent an event or action, and don't call `ao`, the
daemon's API or its database from a plugin to get around the list.

A plugin is a normal Node program, so it can also read files and use the
internet. Do that only when the task needs it, and tell the user.

## Steps

1. Create a starter that already works. It goes into this session's own files,
   outside the repository, and the command prints the folder:

   ```bash
   ao plugin new <author>.<name>
   ```

   Use small letters, digits and hyphens. For the author, use the user's short
   name or their GitHub name if you know it, otherwise `my`: `my.worker-news`.

2. Edit `plugin.json` and `index.ts` in that folder. Write a `description` that
   tells the user in plain words what it does: they read it before they turn it on.

3. Find mistakes. This does not run the plugin. Fix everything it prints:

   ```bash
   ao plugin check <folder>
   ```

4. Try it. This runs your code with made-up events and a stand-in for the app,
   then prints the actions it asked for, what it saved and its log:

   ```bash
   ao plugin test <folder>
   ao plugin test <folder> --event worker.started --data '{"workerId":"w-1","workerName":"Fix login","projectId":"shop"}'
   ```

   Repeat `--data` to send the event several times in a row to the same running
   plugin. Files your code writes and requests it makes are real, so clean up after.

5. Hand it over. This copies it into Orchestrator, turned off, and tells the user:

   ```bash
   ao plugin add <folder>
   ```

6. Tell the user what it does, what it uses, and that they turn it on by running
   `ao plugin on <id> --project <id>` (or `--all-projects`) in their own terminal.
   Naming that command to them is right even where you normally don't mention `ao`. Then stop. **Turning a plugin on,
   turning it off and removing it are the user's steps.** If you run
   `ao plugin on`, it only asks them and exits with 3. Never look for a way around that.

To change a plugin later, edit your folder (or a copy of the one `ao plugin
list --json` shows as `path`), raise `version`, and repeat steps 3 to 6. New
code of a plugin that is on waits until the user approves it.

## plugin.json

```json
{
  "id": "my.worker-news",
  "name": "Worker news",
  "description": "Tells you when a worker starts.",
  "version": "1.0.0",
  "api": 1,
  "main": "index.ts",
  "uses": { "events": ["worker.started"], "actions": ["notify"] }
}
```

- `uses` lists every event and action the code uses. Anything else is refused
  while it runs, and `check` reports it. List nothing you don't use.
- `api` is 1. `minAppVersion` is optional.

## index.ts

```ts
import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.started", async (event) => {
    if (!event.workerName.toLowerCase().includes("release")) return
    await ao.notify({ workerId: event.workerId, title: `${event.workerName} started` })
  })
}
```

Remember something between events and restarts. Two events can arrive at the
same time, so change saved data one event at a time, as `queue` does here:

```ts
import type { Ao } from "./ao-plugin.d.ts"

const day = new Intl.DateTimeFormat("en-CA", { timeZone: "Europe/Berlin" })

export default (ao: Ao) => {
  let queue = Promise.resolve()
  ao.on("worker.started", (event) => {
    queue = queue.catch(() => {}).then(async () => {
      const days = (await ao.storage.get<Record<string, number>>("days")) ?? {}
      const today = day.format(new Date())
      days[today] = (days[today] ?? 0) + 1
      await ao.storage.set("days", days)
      ao.log(`${today}: ${days[today]} workers started`)
      if (days[today] === 10) await ao.notify({ workerId: event.workerId, title: "10 workers started today" })
    })
    return queue
  })
}
```

## Rules of the code

- The default export is a function, and may be `async`. Orchestrator calls it once, when the plugin starts.
- `await` every `ao.storage` and `ao.notify` call. An error you don't catch in
  an event function goes to the log. One anywhere else stops the plugin.
- Import your own files with their full name: `import { x } from "./helper.ts"`.
- Types are removed, not compiled: no `enum`, `namespace`, parameter properties
  or `.tsx`. Import types with `import type`.
- npm packages are not installed. Use Node's own modules (`node:fs/promises`,
  `fetch`), or bundle a package into a `.js` file in the folder.
- Never write a password or token into the code.
- The clock is the one of the computer Orchestrator runs on. When the user's
  request depends on the time or the day, name their time zone as above. Your
  standing instructions may state it; otherwise ask.
- The user can't look into `ao.storage`. Print what they want to read later with
  `ao.log` (the log keeps the newest lines) or write it to a file they choose.
- Events that happen while the plugin
  is off are not sent later.
- After 3 crashes in 10 minutes Orchestrator pauses the plugin.

## When a plugin misbehaves

```bash
ao plugin list          # its state, and why
ao plugin logs <id>     # what it printed, with errors
ao plugin reload <id>   # restart it, also after a pause; never approves new code
```

States: `off`, `starting`, `on`, `changed` (new code waits for the user),
`paused` (it crashed too often), `needs_update` (needs a newer Orchestrator)
and `broken` (its folder holds no usable plugin).

## For the user

```text
ao plugin on <id> [--all-projects | --project <id>] [--reload-on-save] [--yes]
ao plugin off <id> | --all
ao plugin remove <id>
```

`on` shows what the plugin does and asks before it runs anything.
`--reload-on-save` runs changed code without asking again; it is for someone
writing their own plugin. `off` keeps the plugin's data, `remove` deletes it.
