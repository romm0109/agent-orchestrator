# ao local

Run the project's services, such as a web app and its API, on this computer.
They run from the **user's own clones**, never from a worker's folder. The user
sees the same services in the **Services** tab beside your chat, so say what you
changed instead of repeating the list.

## Commands

```bash
ao local ls                                   # what runs, on which code, and why something failed
ao local add api --folder ~/code/api --command "npm run dev" --port 4000
ao local set api --port 4001 --env LOG_LEVEL=debug
ao local run                                  # start every service
ao local run api --restart
ao local targets                              # the tasks and branches that can run
ao local run --task <worker-session-id>       # run a worker's code, finished or not
ao local run --branch <name>
ao local run --update                         # take the worker's newest code
ao local run --back                           # the user's own branch again
ao local logs api -n 100
ao local stop api
ao local rm api
```

Every command takes `--json` and `-p <project>`.

## Adding services

Find the commands in the project's README or `package.json`, and what the user
told you before. One service is one command that keeps running. Use the user's
own clone (`ao project get <project>` shows the paths), not a worktree. Add
`--ready-path health` when the port opens before the app works. Leave out the first
slash: Git Bash on Windows turns `/health` into a folder.

The user allows what you add or change once, before it runs. Tell them to press
**Start all**, or **Start** on that service, in the Services tab. After that you
can start, stop and switch it yourself. When it runs, check that each one says
`running`.

## Running a task or a branch

- Only folders in which the task changed something, or that have the branch,
  switch. The other services keep what they run.
- Services in the same folder switch and restart together.
- The worker keeps working in its own folder. It does not notice.
- The user's own branch comes back with `--back`.
- Packages are installed only when the package files differ from what is
  installed (`--install changed`). `never` and `always` change that per service.

## When it exits 3

Nothing changed, and only the user can decide. Ask them in one plain sentence,
then run it again with the flag it names:

- `--put-aside`: their folder has unfinished files. They come back when that
  branch does.
- `--stop-other`: something they started themselves uses the port.
- `--even-if-worker`: a worker works directly in that folder.
- No flag: you added or changed the service, and the user has to allow it in the
  Services tab.

Never add these flags before the user agreed.

## When a service fails

`ao local ls` names the reason and `ao local logs <service>` has the output. Fix
settings with `ao local set`. A missing package or a failing command in the
user's own clone is theirs: tell them what you found and what you suggest.
