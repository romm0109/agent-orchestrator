# ao plugin

A plugin is a small TypeScript program that Orchestrator runs. It adds to the
app itself: it reacts to what happens there, and shows its own pages, panels and
buttons. Write one when the user asks for something like "run the tests when a
worker finishes, and send it back if they fail" or "put a button on every
worker".

Use something else when it fits better: `ao automation` or a routine for work
on a schedule, and a normal change to the repository for the user's own code.

## What a plugin can do in this version

| Kind | Name in `uses` | What it does |
|---|---|---|
| Event | `worker.started` | A worker was created |
| Event | `worker.finished` | A worker did some work and was then idle for 1 minute. Once each time it stops |
| Event | `worker.needsInput` | A worker waits for the user |
| Event | `pr.opened`, `pr.updated`, `pr.merged` | A worker's pull request was opened, got new commits, or was merged |
| Event | `ci.failed`, `ci.passed` | How the CI checks of its newest commit ended |
| Event | `review.finished` | A review round ended: every reviewer of the pull request is done. `review` has the outcome, and `review.reviews` what each one said |
| Action | `run` | Runs a shell command in the worker's folder. 30 minutes at most, unless you set `timeoutMinutes` |
| Action | `review` | Has a custom reviewer of the project look at the worker's open pull request, and waits for its verdict. See [Review rounds](#review-rounds) |
| Action | `ask` | Shows the user a question with up to 6 buttons, on the worker and in their notifications, and waits for the answer |
| Action | `sendBack` | Sends the worker back to work with a message and ends the workflow |
| Action | `message` | Sends a message to a worker |
| Action | `startWorker` | Starts a worker with a prompt |
| Action | `notify` | Shows the user a notification that opens the worker |
| Always there | - | `ao.projects()`, `ao.workers()` and `ao.worker(id)` read the projects the plugin is on for, their workers, pull requests and reviews |
| Screen | `page`, `panel`, `settings` or a named place | `ao.ui` adds to the desktop app. See [What it shows](#what-it-shows) |
| Always there | - | `ao.storage` saves up to 5 MB of JSON, `ao.log` writes to the plugin's log |

Every event is about one worker and has `workerId`, `workerName` and
`projectId`; the pull request, CI and review events also have `pr`. A plugin
can't merge a pull request or approve one.

That is the whole list. [plugin/ao-plugin.d.ts](../plugin/ao-plugin.d.ts) has
the exact types. If the user wants something that is not on it, say so before
you write anything. Never invent an event, action or place, and don't call `ao`, the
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
   For checks before the user looks at a worker's work, start from the finished
   example: `ao plugin new <author>.finish-checks --example finish-checks`. It
   runs the tests, asks a reviewer named Security, then asks the user. Put the
   project's own test command and a reviewer from `ao reviewer ls` in it.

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

   It prints each step with its result. Commands and messages are not carried out:
   `run` answers that the command passed, and `ask` picks the first answer. Try the
   other ways through your code by naming a step and its result:

   ```bash
   ao plugin test <folder> --event worker.finished \
     --result 'Run the tests={"ok":false,"exitCode":1,"output":"1 failed"}' \
     --result 'Ask the user="Leave it"'
   ```

   Repeat `--data` to send the event several times in a row to the same running
   plugin. Files your code writes and requests it makes are real, so clean up after.

5. Hand it over. This copies it into Orchestrator, turned off, and tells the user:

   ```bash
   ao plugin add <folder>
   ```

6. Tell the user what it does, what it uses, and that they turn it on in
   **Settings > Plugins**. Without the desktop app they run
   `ao plugin on <id> --project <id>` (or `--all-projects`) in their own terminal. Then stop. **Turning a plugin on,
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

- `uses` lists every event, action and place (`"ui": ["page", "board.card"]`) the code uses. Anything else is refused
  while it runs, and `check` reports it. List nothing you don't use.
- `api` is 1. `minAppVersion` is optional.

## index.ts

```ts
import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.started", async (event) => {
    if (!event.workerName.toLowerCase().includes("release")) return
    await event.notify("Tell the user", { title: `${event.workerName} started` })
  })
}
```

## Workflows

Each call of an event function is a workflow. Orchestrator saves it, shows its
steps on the worker, and continues it after the app was closed, even while it
waited for an answer. This one needs `worker.finished`, `run`, `ask` and `sendBack`:

```ts
import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.finished", async (event) => {
    const tests = await event.run("Run the tests", "npm test")
    if (tests.ok) return
    const answer = await event.ask("Ask the user", "The tests fail. Send the worker back?", ["Send back", "Leave it"])
    if (answer === "Send back") await event.sendBack("Send the worker back", `The tests fail. Fix them:\n${tests.output}`)
  })
}
```

- To continue, Orchestrator calls your function again from the top. A step that
  finished returns its saved result at once. **Code outside a step runs again**,
  so put requests, file changes, `ao.storage` changes, `Date.now()` and random
  values that matter in `event.step("Name", async () => …)`. It saves what the
  function returns, which must be JSON.
- Give each step its own name, in words the user understands. In a loop, add
  what makes it different: `Check ${file}`. Names must be the same when the
  function runs again.
- Inside an event function use `event.message`, `event.startWorker` and
  `event.notify`. The same methods on `ao` are not saved and would happen again.
- If the app closes during a step, a command or `event.step` runs again. A message is never
  sent twice.
- A command that fails is a normal result: look at `ok`. A step throws when it
  can't be done or takes too long, for example because the worker's folder is
  gone. Catch that only if the workflow can go on without the step.
- When your function throws, the workflow fails and the user gets one
  notification with the reason and Retry. Retry keeps the finished steps. The
  worker hears nothing.
- A `worker.finished` workflow is cancelled when its worker starts again,
  because it gets a new one when it stops. So use `sendBack`, not `message`, as
  the last step that puts that same worker back to work. Any workflow is
  cancelled when the worker is closed or its pull request is merged, except
  one for `pr.merged`, and when the plugin is turned off or its code changes.
- After 5 `sendBack`s in a row to one worker the workflow fails and tells the
  user. The count starts again when the user writes to the worker.
- Don't wait in your own code with a timer. 10 minutes with no step running
  counts as a crash.

## Review rounds

A worker's reviewers run together in a round, and the worker gets everything
they found in one message when the round ends ([review.md](review.md)). A
workflow whose plugin uses `run`, `review` or `sendBack` joins that round, for
every event except `worker.started`, `worker.needsInput` and `pr.merged`, when
the worker has an open pull request:

- The round waits for the workflow, and the automatic reviewers start at the
  same time as it. Limits on how many reviews run at once count here too.
- `sendBack` puts your message into the round's one message, next to the
  findings, CI failures and comments. The pull request shows changes requested.
- `ask` lets go of the round, because the user may take days. The rest goes to
  the worker, and a `sendBack` after the answer is a message of its own.
- A workflow that fails makes the review incomplete, never approved. One that
  passes doesn't approve either: only reviewers do.

`event.review("Check security", "Security")` starts the custom reviewer with
that name from `ao reviewer ls`, also one that only runs when asked. If it
already reviewed the newest commit, you get that verdict and no new review
starts. Its findings reach the worker with the round, so don't send them back
yourself: when the verdict is `changes_requested`, just return. The step throws
when the worker has no open pull request, so look first:

```ts
import type { Ao } from "./ao-plugin.d.ts"

export default (ao: Ao) => {
  ao.on("worker.finished", async (event) => {
    const worker = await ao.worker(event.workerId)
    if (!worker.prs.some((pr) => pr.state === "open" || pr.state === "draft")) return
    const review = await event.review("Check security", "Security")
    if (review.verdict === "approved") await event.ask("Ask the user", "Security approved. Happy with this?", ["Yes", "Not yet"])
  })
}
```

## Saved data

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
      if (days[today] === 10) await event.notify("Tell the user", { title: "10 workers started today" })
    })
    return queue
  })
}
```

## What it shows

`ao.ui` adds to the desktop app. It never changes, hides or reads what is
already there. The app draws every part itself, so it follows the user's theme:
describe what to show, never colors or sizes. It shows on the computer that runs
Orchestrator, not on the phone, and not for Cloud workers or other computers.

| In `uses.ui` | Made with | Where it is |
|---|---|---|
| `page` | `ui.page({ id, title, icon, render })` | A page with its own entry in the sidebar |
| `panel` | `ui.panel({ id, title, icon, render })` | A tab the user opens with + beside a worker |
| `settings` | `ui.settings({ render })` | This plugin's own section in Settings > Plugins |
| `sidebar.nav`, `sidebar.footer` | `ui.add({ id, near, render })` | Under the sidebar's pages, and above its bottom row |
| `sidebar.project`, `sidebar.worker` | `ui.add` | Under each project or worker in the sidebar |
| `page.header` | `ui.add` | The top bar of pages; `page` says which |
| `board.column`, `board.card` | `ui.add` | The top or end of each column (`building`, `validating`, `needs_review`, `ready`), and the end of each card |
| `worker.header`, `worker.panel`, `worker.pr` | `ui.add` | A worker's top bar, its Summary tab (its details card when the sidebar lists orchestrators), and each of its pull requests |
| `chat.message` | `ui.add` | Under each message of the user, and under each finished answer |
| `chat.composer` | `ui.add` | Above the message box, or in its bottom row with `position: "inside-end"` |
| `settings.page` | `ui.add` | The end of each settings page; `page` says which |
| `anywhere` | `ui.add({ id, nearElement, position, render })` | Next to anything else. See [Anywhere else](#anywhere-else) |
| `floating` | `ui.floating({ id, title, icon, render })` | A small box over every page that the user can drag and collapse |

`render` gets where this copy is (`workerId`, `projectId`, `page` and so on) and
returns what to show, or `null` for nothing there:

```ts
import type { Ao } from "./ao-plugin.d.ts"

export default async (ao: Ao) => {
  const { ui } = ao
  const starred = new Set((await ao.storage.get<string[]>("starred")) ?? [])

  const toggle = async (id: string) => {
    if (!starred.delete(id)) starred.add(id)
    await ao.storage.set("starred", [...starred])
    ui.refresh()
  }

  ui.add({
    id: "star",
    near: "board.card",
    render: (card) => ui.button(starred.has(card.workerId) ? "Starred" : "Star", () => toggle(card.workerId), { icon: "star", kind: "quiet" }),
  })

  ui.page({
    id: "starred",
    title: "Starred",
    icon: "star",
    render: () => starred.size === 0
      ? ui.text("Star a worker on the board to see it here.", { tone: "muted" })
      : ui.list([...starred].map((id) => ({ title: id, actions: ui.button("Remove", () => toggle(id)) }))),
  })
}
```

- Parts: `text`, `link`, `icon`, `badge`, `button`, `row`, `column`, `card`,
  `list`, `table`, `form`, `menu`, `tabs`, `progress`, `dialog` and `web`.
- To let the user drag something into a chat, give a `list` item `drag`, the text
  to put in the message box: `{ title: "SHOP-12", detail: "Fix login", drag: "SHOP-12: Fix login\nhttps://example.com/SHOP-12" }`.
  Nothing is sent until the user sends it. Use a place beside the chat, such as
  `panel`, `worker.panel` or `floating`. It doesn't work from a dialog or `web`.
- A part is drawn again after one of its own controls is used. When anything
  else changes what it shows, such as an event or another part, call
  `ui.refresh("<id>")`, or `ui.refresh()` for all.
- `render` runs once for each worker, card or message on the screen. Keep it
  quick: load files and web data elsewhere, keep the result in a variable, then refresh.
- A button is busy until its function is done. An error it throws is shown to the user.
- Named places have little room: use one short text, badge or small button. Put
  the rest on a page, a panel or in a dialog.
- `ui.web` shows your own HTML in a locked frame, for charts and drawings. Put
  everything it needs inside `html`, so it also works offline. Use the theme's
  CSS variables. In a card, set `body { background: var(--card) }`.
- `ao plugin test` draws every part once with made-up workers and prints the result.

### Anywhere else

When no named place fits, `nearElement` takes a CSS selector. The part appears
next to everything the selector finds, and follows as lists and pages change:

```ts
ui.add({
  id: "owner",
  nearElement: '[data-testid="board-session-card"]',
  position: "before",
  render: (c) => c.workerId && ui.text("Ask Sam", { size: "small", tone: "muted" }),
})
```

- `position` is `after` (when you leave it out), `before`, `inside-start` or `inside-end`.
- You can't see the user's screen, so don't guess a selector. These are safe:
  `[data-session-row]` (a worker in the sidebar), `[data-testid="board-session-card"]`
  (a card) and `[data-chat-message-id]` (a chat message). For anything else, ask the
  user to open **Settings > Plugins > Pick a place** (it shows once a plugin is
  added), click the thing, and paste the copied line here. It is a
  named place when there is one.
- `render` gets `workerId`, `projectId`, `messageId` and `page` when the app
  knows them, so check before you use one.
- A named place keeps working after updates. A selector can stop finding
  anything; then the part is gone and Settings > Plugins says "Can't find its place".
- Plugins can't add to a browser page, a terminal, an agent's own page, the
  window's buttons, another plugin's part, or a Cloud or remote worker.

## Rules of the code

- The default export is a function, and may be `async`. Orchestrator calls it once, when the plugin starts.
- `await` every step and every `ao` call. An error you don't catch in an event
  function fails that workflow and goes to the log. One anywhere else stops the plugin.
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
- Events that happen while the plugin is off are not sent later. Events that
  happen while Orchestrator is closed are sent when it opens.
- After a crash the plugin starts again and its workflows continue. After 3
  crashes in 10 minutes Orchestrator pauses it, and its open workflows fail.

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

Settings > Plugins does all of this without the command line. Right-clicking
anything a plugin added says which plugin it is from and can turn it off.

```text
ao plugin on <id> [--all-projects | --project <id>] [--reload-on-save] [--yes]
ao plugin off <id> | --all
ao plugin remove <id>
```

`on` shows what the plugin does and asks before it runs anything.
`--reload-on-save` runs changed code without asking again; it is for someone
writing their own plugin. `off` keeps the plugin's data, `remove` deletes it.
