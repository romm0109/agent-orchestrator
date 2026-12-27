# ao reviewer

Create and manage custom reviewers: named reviewers with their own
instructions, agent, model and permissions. Use it when the user asks to
create, change, turn on or delete a reviewer. To run one on a worker's PR, use
`ao review trigger <session-id> --reviewer <name>` ([review.md](review.md)).

## Subcommands

| Command | What it does |
|---|---|
| `ao reviewer ls` | List the built-in reviewer, the project's reviewers and the global ones, with when each runs |
| `ao reviewer show <name>` | Show one reviewer's settings and instructions |
| `ao reviewer add <name> --agent <agent> --instructions "<text>"` | Create one. It belongs to this project and runs only when asked, unless you pass `--global` or `--automatic` |
| `ao reviewer set <name> [flags]` | Change only the settings you pass |
| `ao reviewer rm <name>` | Delete one. Its past reviews stay |
| `ao reviewer on <name> [--automatic\|--on-demand]` | Use a global reviewer in this project, or change when a reviewer runs |
| `ao reviewer off <name>` | Stop using a global reviewer in this project |

Each defaults to the calling session's project; `--project <id>` picks another.

## Settings for `add` and `set`

| Flag | Meaning | Default |
|---|---|---|
| `--agent string` | Agent that reviews, such as `claude-code` or `codex` | Required for `add` |
| `--instructions string`, `--instructions-file path` | What it checks. They add to the project's reviewer rules and cannot loosen the reviewer's restrictions | None |
| `--model string`, `--effort string` | Model and reasoning effort | The agent's defaults |
| `--time-limit int` | Longest one review may run, in minutes | 60 |
| `--command string` | Exact command it may run in its own checkout, such as `"npm test"`. Repeat for more | None |
| `--live-testing` | Run the app and test it with any command and a browser | Off |
| `--web` | Search and open web pages | Off |
| `--mcp` | Use connected tools, which can change outside systems | Off |

`set` replaces the whole command list when you pass `--command`; pass
`--command ""` to clear it, and `--web=false` to turn a permission off.

Not every agent can enforce every permission. The command then fails with
`REVIEWER_CAPABILITY_UNAVAILABLE` and the reason. Tell the user; do not switch
the agent or drop the permission on your own.

## Changes that need the user's answer

A reviewer that is global, automatic, or has any of the four permissions above
is never saved, changed, turned on or off, or deleted by you alone. The command
shows the user the change in the app and waits up to 100 seconds:

- Approved: it is saved, and the command says so.
- Declined: the command fails. Do not ask again unless the user wants to.
- No answer yet: nothing is saved, and the request stays open. Tell the user it
  waits for them. Do not run the command again.

Never work around this by calling the API or changing the environment. Ask for
only what the user described: leave out permissions, `--global` and
`--automatic` unless they asked for them.

**Example:** "Create an on-demand security reviewer using Codex"

```bash
ao reviewer add Security --agent codex --instructions "Look for injection, broken access checks, unsafe deserialization and leaked secrets. Report only problems this change introduces."
```
