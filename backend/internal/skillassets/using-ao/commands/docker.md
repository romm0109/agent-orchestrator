# ao docker

Docker mode runs each worker in its own container, with its own app, services
and sample data. It is off by default. Use it only when the user asks for it.

A project needs one **setup**: a JSON file that says what to install and how to
run its app. An agent writes and tries it, and the user approves it once. Only
the approved version runs. A project with several repositories has one setup for
all of them.

## Turn it on

1. `ao project set-config <project> --docker on`: its new workers start in
   containers. `ao spawn --docker` or `--worktree` chooses for one worker.
2. `ao docker setup write`: starts a worker that writes the setup.
3. The user reads and approves what it proposes.

In the desktop app the user does all of this in the project's settings, under
How to run your workspace. Agents, their sign-in and clean-up are under Settings > Docker.

## Commands

| Command | What it does |
|---|---|
| `ao docker setup show [--json]` | The approved setup, the one that waits for approval, and the last try-out |
| `ao docker setup write ["<change>"] [--agent <agent>]` | Start a worker that writes the setup, or changes the approved one |
| `ao docker setup try <file>` | Build and run a setup in a throwaway container: packages, services, sample data, apps, then tests. Waits, and exits with an error when a step fails |
| `ao docker setup propose <file>` | Save a setup for the user to approve |
| `ao docker setup approve <version>`, `decline <version>` | Only the user can. From an agent it exits 3 or fails with `DOCKER_SETUP_USER_ONLY` |
| `ao docker services [--reset]` | In a worker, a live tester or a reviewer that may run commands: start its services and load the sample data. `--reset` deletes this worker's data first |
| `ao docker status` | Whether Docker runs, the workers' containers, the free disk space and what can be removed |
| `ao docker clean [--all] [--logins]` | Remove what closed workers left, unused images and old copies. Never a clone, or the data of a worker that still exists |
| `ao docker worktree <session>` | Only the user can. Start a worker that waits for its first container in a worktree instead |

`setup` commands default to the calling session's project; `--project <id>`
picks another.

In a Docker worker, `ao preview start [app]` starts the services, the sample data
and the apps, all of them or the one you name. See [preview.md](preview.md).

## Waiting and stopped workers

`ao session ls` shows `waiting (docker)`, `waiting (setup)` or `waiting (disk)` when
a worker's container cannot start. It starts by itself once Docker runs, a
working setup is approved or there is space, so do not spawn it again or close it.
Messages sent meanwhile are kept. `ao session get <id>` says why it waits.

A worker without work for 15 minutes stops its container, and the next message
starts it again with the same conversation. `stopped (memory)` means the
container ran out of memory: its files are kept, and a message continues it.

`ao docker setup write` works while the approved setup is broken, because its own
worker starts without that setup.

## Memory and CPU limits

`ao project set-config <project> --docker-memory 4 --docker-cpus 2` limits each
container of the project's workers, reviewers and try-outs. Each service runs in a
container of its own, so it may use as much again. `unlimited` turns a limit off.
Both are off by default. Change them only when the user asks.

At the CPU limit a container only gets slower. At the memory limit a program in it
is stopped: a command ends with `Killed` and exit code 137, and a try-out names the
limit. Run the command again with fewer parallel jobs, because tools see all the
cores and memory of the computer. If it still does not fit, tell the user.

Running containers get a higher limit at once. Less memory waits until a container
next starts, because it would stop what runs. With a memory limit, the suggested
worker limit counts that limit plus what the services used in the last try-out.

## The setup

```json
{
  "version": 1,
  "packages": ["postgresql-client"],
  "env": { "DATABASE_URL": "postgres://postgres:dev@localhost:5432/app" },
  "folders": ["node_modules"],
  "prepare": ["npm ci"],
  "services": [
    {
      "name": "db",
      "image": "postgres:16-alpine",
      "env": { "POSTGRES_PASSWORD": "dev", "POSTGRES_DB": "app" },
      "port": 5432,
      "ready": "pg_isready -h 127.0.0.1 -U postgres"
    }
  ],
  "data": ["npm run migrate", "npm run seed"],
  "apps": [{ "name": "web", "run": "npm run dev", "port": 3000 }],
  "test": ["npm test"],
  "about": {
    "db": "Database (Postgres 16)",
    "web": "The website",
    "prepare": "Installs the website's packages",
    "data": "12 products and 3 test customers",
    "test": "The website's tests"
  }
}
```

| Field | Meaning |
|---|---|
| `packages` | Debian packages |
| `install` | Commands that install tools, as root, while the image is built. The project's files are not there yet. Node 22, Git, GitHub CLI and Python 3 are already installed; the agent needs that Node, so put another version in its own folder and add it to the project's commands only |
| `env` | Variables for everything in the container. A value can use another one, such as `$PATH`. Never put real secrets here: the project's own `env` setting and linked files such as `.env` are given to the worker anyway |
| `folders` | Folders kept inside the container, such as `node_modules`, which is much faster on a Mac. They must not hold files of the project. Name each repository's own: `web/node_modules` |
| `prepare` | Commands that install the project's packages. They run once in each new container |
| `services` | Databases and the like. Each runs in its own container and answers at `localhost:<port>`. `ready` is a command in the service's container that succeeds once it can be used; give `port`, `ready` or both. `command` and `data` (folders to keep) are optional |
| `data` | Commands that load the sample data. They run once per worker, after the services are ready |
| `apps` | Each app with its `run` command and the `port` it listens on. `path` is what to open, `kind` is `app` or `api` (an `api` does not open in the browser), and `readySeconds` is how long the first start may take (default 120) |
| `test` | Commands that run the tests, used by the try-out and by workers. Use the project's own tests. To check that the app works, check that a page answers, never its words or looks: workers change those |
| `about` | What `prepare`, `data`, `test` and each service and app are, one short line each. The user reads these before the commands, so always write them: plain words, true, no command names |

Commands run with `bash` in the project's main folder. In a project with several
repositories each one is a folder there, so write `cd api && npm ci`.

**Apps with several addresses.** On the user's computer each worker's app gets a
free port, so two workers never collide. An app's code must not assume the port
in its own address when it tells the browser where another app is: use
`AO_APP_URL_<NAME>`, such as `AO_APP_URL_API`, which holds the address of the app
named `api` and works in the browser and in the container. For example:
`"run": "VITE_API_URL=$AO_APP_URL_API npm run dev"`. A server that refuses other
origins has to accept `$AO_APP_URL_WEB`.

**What a setup cannot do.** It has only these fields, so it cannot share folders
of the computer, control Docker or get more rights. Ports 43100 to 43299 and
variables that start with `AO_` are reserved. Projects whose tests start their own
containers cannot use Docker mode.

## Change the setup

Write the changed setup to a file outside the repository, `try` it, then
`propose` it. Running workers keep the setup they started with. One that started
before there was any setup gets it as soon as it is idle, or when its app is shown. A stopped one
takes the new version at its next start: its clone stays, and its packages are
installed again. When the services changed, its data is loaded again too.
