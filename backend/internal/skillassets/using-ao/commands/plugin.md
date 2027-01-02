# ao plugin

A plugin is a small TypeScript program that PullCrew runs. It adds to the
app itself: it reacts to what happens there, and shows its own pages, panels and
buttons. Write one when the user asks for something like "run the tests when a
worker finishes, and send it back if they fail" or "put a button on every
worker".

Use something else when it fits better: `ao automation` or a routine for work
on a schedule, and a normal change to the repository for the user's own code.

## What a plugin can do in this version

| Kind | Name in `uses` | What it does |
|---|---|---|
| Event | `worker.started` | A new worker's folder is ready |
| Event | `worker.finished` | A worker did some work and was then idle for 1 minute. Once each time it stops |
| Event | `worker.needsInput` | A worker waits for the user |
| Event | `pr.opened`, `pr.updated`, `pr.merged` | A worker's pull request was opened, got new commits, or was merged |
| Event | `ci.failed`, `ci.passed` | How the CI checks of its newest commit ended |
| Event | `review.finished` | A review round ended: every reviewer of the pull request is done. `review` has the outcome, and `review.reviews` what each one said |
| Action | `run` | Runs a shell command in the worker's folder, or in its container if it has one. 30 minutes at most, unless you set `timeoutMinutes` (up to 1440) |
| Action | `review` | Has a custom reviewer of the project look at the worker's open pull request, and waits for its verdict. See [Review rounds](#review-rounds) |
| Action | `ask` | Shows the user a question with up to 6 buttons (60 characters each, no typed answer), on the worker and in their notifications, and waits for the answer |
| Action | `sendBack` | Sends the worker back to work with a message and ends the workflow |
| Action | `message` | Sends a message to a worker or an orchestrator. It is sent at once, not left as a draft |
| Action | `startWorker` | Starts a worker with a prompt, and returns before it is ready. You can choose its agent, model, effort and branches. At most 3 it started can work at once, apart from ones a click started |
| Action | `notify` | Shows the user a notification that opens the worker. It always needs a `workerId`; an orchestrator's works too |
| Always there | - | `ao.projects()`, `ao.workers()` and `ao.worker(id)` read the projects the plugin is on for, their workers, pull requests and reviews |
| Screen | `page`, `panel`, `settings` or a named place | `ao.ui` adds to the desktop app. See [What it shows](#what-it-shows) |
| Screen | `replace.board`, `replace.chat.message`, `look` | A second file, `screen.js`, replaces PullCrew's board or how a chat message looks, or restyles the app. See [Screen code](#screen-code) |
| Always there | - | `ao.storage` saves up to 5 MB of JSON, `ao.log` writes to the plugin's log |

Every event is about one worker and has `workerId`, `workerName` and
`projectId`; the pull request, CI and review events also have `pr`. A plugin
can't merge a pull request or approve one.

- Only workers cause events, never orchestrators or routine runs.
- Turning a plugin on, or changing its projects, is a new starting point: what
  was already true sends nothing. A pull request that was already open sends
  `pr.updated` on its next commit, never `pr.opened`.
- `pr.opened` also comes for a draft. `ao.worker(id)` has the `state`.
- `worker.needsInput` doesn't say what the worker asks, and nothing is sent when
  a pull request is closed without a merge.
- `ao.workers()` leaves out orchestrators, closed workers and routine runs.
  `ao.worker(id)` also takes an orchestrator's id, and doesn't say that it is one.

That is the whole list. [plugin/ao-plugin.d.ts](../plugin/ao-plugin.d.ts) has
the exact types. If the user wants something that is not on it, say so before
you write anything. Never invent an event, action or place, and don't call `ao`, the
daemon's API or its database from a plugin to get around the list.

A plugin can't (screen code can do what its own section says):

- write in the message box from code, or read messages
- take a drop, or let the user drag something out of a `ui.web`
- open a page, worker, tab or dialog from code
- add a keyboard shortcut, slash command or Command Center entry
- add a panel or a top bar button to an orchestrator
- show a password field or an image part, or react to a form before it is sent
- run at a set time through an event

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

2. Edit `plugin.json` and `index.ts` (and `screen.js`, for screen code) in that folder. Write a `description` that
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

   `test` draws each part once and never clicks, storage starts empty, and it
   can't tell whether a place exists on the screen the user means. `check` only
   finds names written out like `ao.ui.panel(`, not `ui.panel(`, so always run
   both. For what happens after a click, see [Test clicks](#test-clicks).

   Repeat `--data` to send the event several times in a row to the same running
   plugin. Files your code writes and requests it makes are real, so clean up after.

5. Hand it over. This copies it into PullCrew, turned off, and tells the user:

   ```bash
   ao plugin add <folder>
   ```

6. Tell the user what it does, what it uses, and that they turn it on in
   **Settings > Plugins**. Without the desktop app they run
   `ao plugin on <id> --project <id>` (or `--all-projects`) in their own terminal. Then stop. **Turning a plugin on,
   turning it off and removing it are the user's steps.** If you run
   `ao plugin on`, it only asks them and exits with 3. Never look for a way around that.

To change a plugin later, edit your folder (or a copy of the one `ao plugin
list --json` shows as `path`), raise `version`, and repeat steps 3 to 6. **If the
plugin is on, adding new code stops it at once** and cancels its open workflows.
It does nothing until the user approves the code under **Settings > Plugins >
Review changes**. Tell them so. If they turned on "Reload when its files change",
new code runs without that, but not when `uses` lists more than before.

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
- `api` is 1. `minAppVersion` and `screen` ([screen code](#screen-code)) are optional. Any other field is an error.
- The folder can have up to 20 MB and 1,000 files, and no links.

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

Each call of an event function is a workflow. PullCrew saves it, shows its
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

- To continue, PullCrew calls your function again from the top. A step that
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
already there; [screen code](#screen-code) can. The app draws every part itself, so it follows the user's theme:
describe what to show, never colors or sizes. A plugin shows in standalone chats
only when it is on for all projects. It shows on the computer that runs
PullCrew and in apps connected to it, not on the phone, and not for Cloud workers.

| In `uses.ui` | Made with | Where it is | Worker or orchestrator |
|---|---|---|---|
| `page` | `ui.page({ id, title, icon, render })` | A page with its own entry in the sidebar | - |
| `panel` | `ui.panel({ id, title, icon, render })` | A tab the user opens with + beside a worker | Workers |
| `settings` | `ui.settings({ render })` | This plugin's own section in Settings > Plugins | - |
| `sidebar.nav`, `sidebar.footer` | `ui.add({ id, near, render })` | Under the sidebar's pages, and above its bottom row | - |
| `sidebar.project` | `ui.add` | Under each project in the sidebar | - |
| `sidebar.worker` | `ui.add` | Under each worker in the sidebar | Workers |
| `page.header` | `ui.add` | The top bar of a page: `board`, `artifacts`, `automations`, `threads`, `archive`, `usage` or `profile`; `page` says which | - |
| `board.column` | `ui.add` | The top or end of each column (`building`, `validating`, `needs_review`, `ready`) | - |
| `board.card` | `ui.add` | The end of each card | Workers |
| `worker.header` | `ui.add` | A worker's top bar | Workers |
| `worker.panel` | `ui.add` | A worker's Summary tab (its details card when the sidebar lists orchestrators) | Workers |
| `worker.pr` | `ui.add` | The tab of each pull request | Both |
| `chat.message` | `ui.add` | Under each message of the user, and under each finished answer. You get its id, not its text | Both, in the chat view |
| `chat.composer` | `ui.add` | Above the message box, or in its bottom row with `position: "inside-end"` | Both, in the chat view |
| `settings.page` | `ui.add` | The end of each settings page; `page` says which | - |
| `anywhere` | `ui.add({ id, nearElement, position, render })` | Next to anything else. See [Anywhere else](#anywhere-else) | Both |
| `floating` | `ui.floating({ id, title, icon, render })` | A small box over every page that the user can drag and collapse. 288 px wide, up to 384 px high | - |

- **For a button on an orchestrator's page**, use `chat.composer` with
  `position: "inside-end"`, and put the rest in a `ui.dialog`. It shows on workers
  too: return `null` when `ao.workers()` has the `workerId`. A session shown as a
  terminal has no chat view.
- **`settings` is hard to find.** It shows only while the plugin is on. Tell the
  user: open **Settings > Plugins** and click the arrow beside the plugin's name.
  Offer a first-time setup where the plugin is used too, such as in its dialog.
- `page`, `floating`, `settings`, `settings.page`, `sidebar.nav`,
  `sidebar.footer` and `page.header` (except a project's board) don't know a
  project or worker. They show whenever the plugin is on, whatever its projects.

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
- All parts are drawn again after the user uses a control in one of them. When
  anything else changes what they show, such as an event, call
  `ui.refresh("<id>")`, or `ui.refresh()` for all.
- `render` runs once for each worker, card or message on the screen. Keep it
  quick: load files and web data elsewhere, keep the result in a variable, then refresh.
  After 10 seconds it fails. One drawn part can have at most 1 MB.
- A button is busy until its function is done, for at most 10 seconds. An error it
  throws in that time is shown to the user; a later one only goes to the log. The
  same goes for forms, menus and `onMessage`: after 10 seconds a form counts as
  sent and its dialog closes. For longer work, return at once, show the progress
  or the error yourself, and call `ui.refresh()`.
- A list of parts becomes a row. Use `ui.column([…])` to put them under each other.
- `text` shows no Markdown and turns line breaks into spaces. Use one `text` for each line.
- `dialog` opens only from its own button. Its content is drawn before that, so to
  load something on opening, put a `ui.web` in it that calls `ao.send` when it starts.
- `form` has no password field: what the user types is visible. It checks only
  `required`. For anything else, throw in `onSubmit`: the user sees the message and
  keeps the input. After success each field goes back to its `value`.
- `tabs` starts on the first tab, `table` rows can't be clicked (put a button in a
  cell), and `list` cuts its texts to one line.
- Code can't write in the message box. When the user wants text there, offer a
  Copy button (see [Your own HTML](#your-own-html)), or send it with `ao.message`.
- Named places have little room: use one short text, badge or small button. Put
  the rest on a page, a panel or in a dialog.

### Your own HTML

`ui.web` shows your own HTML in a locked frame, for charts, pictures, live search
and drawings. Put everything it needs inside `html`, so it also works offline.

- Keep `html` the same and pass what changes in `data`. New HTML reloads the page,
  and the user loses their place. `ao.onData(listener)` gets the data, and
  `ao.send(value)` calls `onMessage`.
- Put data from elsewhere in with `textContent`, never `innerHTML`.
- The frame is as high as its content, from 80 to 2000 px.
- Colors: `--background`, `--foreground`, `--muted`, `--muted-foreground`, `--card`,
  `--card-foreground`, `--popover`, `--primary`, `--primary-foreground`, `--accent`,
  `--accent-foreground`, `--border`, `--border-strong`, `--link`, `--code`,
  `--success`, `--warning`, `--destructive` and `--chart-1` to `--chart-6`. Also
  `--radius`, `--font-sans` and `--font-mono`. In a card, set
  `body { background: var(--card) }`.

| Does not work in the frame | Use instead |
|---|---|
| Dragging something out of it | A Copy button |
| Links | Send the choice with `ao.send`, then show a `ui.link` beside the frame |
| `navigator.clipboard` | `document.execCommand("copy")` in a click, as below |
| `alert`, `confirm`, `prompt`, downloads | Show it in the page |
| `localStorage`, cookies | `ao.storage`, through `ao.send` |
| Web workers | Do the work in the plugin |

```js
button.onclick = () => {
  document.addEventListener("copy", (event) => {
    event.clipboardData.setData("text/plain", text)
    event.preventDefault()
  }, { once: true })
  document.execCommand("copy")
}
```

### Screen code

`ao.ui` can't replace what PullCrew draws. Screen code can: a second file, named in
`"screen"` in plugin.json, that runs as React inside the app's own window. Use it
only when the user wants something of PullCrew's own changed or replaced.

| In `uses.ui` | Made with | What it does |
|---|---|---|
| `replace.board` | `ao.replace("board", Component)` | Your own board. The top bar stays PullCrew's |
| `replace.chat.message` | `ao.replace("chat.message", Component)` | Your own way to draw each message. `original` is PullCrew's message, to put inside yours |
| `look` | `ao.style(css)` | CSS for the whole app. Use the theme's variables from [Your own HTML](#your-own-html) |

Start from an example that works, and read its `screen.js`:

```bash
ao plugin new <author>.board --example board
ao plugin new <author>.chat-look --example chat-look
```

- It is plain JavaScript (`.js`), with no build step. It can import other files of
  the folder by their full name. `ScreenAo` in `ao-plugin.d.ts` lists all it gets:
  React, PullCrew's own controls, live workers, projects, agents and models.
- `main` is still needed. Screen code can't talk to it yet.
- `ao.startWorker` works only after a click or key press in your part, one worker for each. Your
  code may wait for something else first. It resolves once PullCrew has saved the worker, before
  the worker is ready, and rejects with a message for the user when it can't. To follow it, find its `workerId` in `ao.useWorkers()`: `step`, `queuePosition`, `failed` (why it
  could not start), `lastText`, `commits` and `prs` change by themselves.
- A board without a `projectId` is the one of all projects. Your part fills the space under the
  top bar, which scrolls, and has no padding of its own. `ao.style` reaches the whole app, so
  start your own class names with something unique.
- When two plugins replace the same part, only one is shown. Run `ao plugin list`, and tell the
  user which one to turn off.
- Parts of a plugin that throw while they are drawn are taken away, and the user
  sees PullCrew's own. A loop that never ends, or a window that crashes, restarts
  the window without any plugin. The user can hide all plugins with
  Ctrl+Alt+Shift+P (Cmd+Option+Shift+P on a Mac). Tell them about that shortcut.
- It can see and do everything the user can in the app. Never use that for more
  than the user asked for.
- It works only on the computer where the plugin is installed. A plugin that is
  on for all projects also draws boards and chats of other connected computers.
- `check` finds mistakes in how it is written, but `test` doesn't run it: ask the
  user to look at it after they turn it on.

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

- It stops after 200 matches, and a selector can have up to 1000 characters.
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

## Passwords and tokens

Never write one in the code, and never ask for one in the chat. Ask once in a
form, check it with the service, then save it:

```ts
import type { Ao } from "./ao-plugin.d.ts"
import { readToken, saveToken } from "./secret.ts"

export default async (ao: Ao) => {
  const { ui } = ao
  let token = await readToken()

  const setup = () => ui.form({
    fields: [{ name: "token", label: "API token", required: true, help: "Visible while you type." }],
    submit: token ? "Replace" : "Connect",
    onSubmit: async ({ token: typed }) => {
      const answer = await fetch("https://api.example.com/me", {
        headers: { authorization: `Bearer ${typed}` }, signal: AbortSignal.timeout(8000),
      })
      if (!answer.ok) throw new Error("The service refused this token.")
      await saveToken(String(typed))
      token = String(typed)
    },
  })

  ui.settings({ render: setup })
  ui.add({
    id: "tickets",
    near: "chat.composer",
    position: "inside-end",
    render: () => ui.dialog("Tickets", { title: "Tickets", children: token ? ui.text("Connected") : setup() }),
  })
}
```

`ao.storage` is not encrypted. Write `secret.ts` with `node:child_process` and the
computer's own store. Send the token on the command's input, never as an argument,
because other programs can read arguments:

- macOS: run `/usr/bin/security -i` and write `add-generic-password -U -a <account>
  -s <plugin id> -w "<token>"` to its input. Read it with `security
  find-generic-password -a <account> -s <plugin id> -w`.
- Linux: `secret-tool store --label=<name> plugin <plugin id>`, with the token as
  its input and no line break after it. Read it with `secret-tool lookup plugin
  <plugin id>`. It needs libsecret and a desktop keyring, so say so when it is missing.
- Windows: PowerShell's `ConvertTo-SecureString -AsPlainText -Force |
  ConvertFrom-SecureString` gives text that only this Windows user can decrypt.
  That text can go in `ao.storage`.

## Test clicks

`ao plugin test` never runs `onClick`, `onSubmit` or `onMessage`. Call them from a
small script outside the plugin's folder, with a stand-in for `ao`. This one
presses the button of the Starred example above. Run it with Node 22.18 or newer:

```js
import setup from "./my.starred/index.ts"

const parts = {}, saved = new Map()
const put = (part) => (parts[part.id ?? "settings"] = part)
const own = { add: put, page: put, panel: put, floating: put, settings: put, refresh() {}, remove() {} }
const ui = new Proxy(own, { get: (known, type) => known[type] ?? ((...args) => ({ type, args })) })
const storage = {
  get: async (key) => saved.get(key), set: async (key, value) => void saved.set(key, value),
  delete: async (key) => void saved.delete(key), keys: async () => [...saved.keys()],
}
await setup({ ui, storage, on() {}, log: console.log })

const button = await parts.star.render({ workerId: "w-1" })
await button.args[1]()
console.log(saved.get("starred"), (await parts.star.render({ workerId: "w-1" })).args[0])
```

## Rules of the code

- The default export is a function, and may be `async`. PullCrew calls it once, when the plugin starts.
  It must finish in 30 seconds, so don't wait for slow requests in it.
- The plugin runs from a private copy that is replaced at every start. A file it
  writes in its own folder is lost: use `ao.storage`, or a full path elsewhere.
- `await` every step and every `ao` call. An error you don't catch in an event
  function fails that workflow and goes to the log. One anywhere else stops the plugin.
- Import your own files with their full name: `import { x } from "./helper.ts"`.
- Types are removed, not compiled: no `enum`, `namespace`, parameter properties
  or `.tsx`. Import types with `import type`.
- npm packages are not installed. Use Node's own modules (`node:fs/promises`,
  `fetch`), or bundle a package into a `.js` file in the folder.
- `ao.storage` keys can have up to 200 bytes. A missing key gives `undefined`, and
  `set` throws when the 5 MB are full.
- The clock is the one of the computer PullCrew runs on. When the user's
  request depends on the time or the day, name their time zone as above. Your
  standing instructions may state it; otherwise ask.
- The user can't look into `ao.storage`. Print what they want to read later with
  `ao.log` (the log keeps the newest lines) or write it to a file they choose.
- Events that happen while the plugin is off are not sent later. Events that
  happen while PullCrew is closed are sent when it opens.
- After a crash the plugin starts again and its workflows continue. After 3
  crashes in 10 minutes PullCrew pauses it, and its open workflows fail.

## When a plugin misbehaves

```bash
ao plugin list          # its state, and why
ao plugin logs <id>     # what it printed, with errors
ao plugin reload <id>   # restart it, also after a pause; never approves new code
```

States: `off`, `starting`, `on`, `changed` (stopped until the user approves the new code),
`paused` (it crashed too often), `needs_update` (needs a newer PullCrew)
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
