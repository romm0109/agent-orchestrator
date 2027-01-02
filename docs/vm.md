# PullCrew on your own Linux server, with no internet

PullCrew runs on a Linux server. Each worker there has its own container with the
whole workspace, its services and its sample data. The desktop app on your
computer only shows it, so work continues while your computer is off.

The files are in [`deploy/vm/`](../deploy/vm/).

## What the server needs

- Linux on x86_64 with systemd, and a user who can use `sudo`.
- 20 GB of free disk, and more for your projects. Each running worker needs memory
  for its agent and its own copy of the services. To keep one from slowing down the
  others, set **Limits for each worker** in the project's settings, under **Your workspace**.
- A way to reach your GitLab and your AI. It needs nothing from the internet.
- Port 3011 open from your computer, or one of [the other ways to connect](#connect-the-app).

The package brings Docker. A server that has Docker 24 or newer keeps its own.

## Install it

The package is one file, `PullCrew-linux.run`, of about 2 GB. Take it from the
`vm-package` file of a **Linux server package** run on GitHub, or [build it](#build-the-package). Put it on the server, for example with MobaXterm or `scp`, and run:

```bash
sudo bash PullCrew-linux.run
```

It asks nothing, and ends with a code for the app. Run a newer file the same way to update:
connections, projects and chats stay.

## Connect the app

In the app on your computer, open **Settings → Remote hosts → Add host** and enter
`http://SERVER:3011` and the code. The app then asks for:

- your GitLab's address and a token with the scopes `api` and `write_repository`,
- the address and key of your AI: LiteLLM, OpenRouter, or anything with OpenAI's API,
- your company's npm registry, and its token, if you have one.

PullCrew checks each of them from the server, lets you pick the model and your name for commits,
and saves them there. Change them later with **Connections** next to the server in the same settings.

**OpenCode config** next to it edits the server's `opencode.json`. Orchestrators, workers and
reviewers use that file, also in containers. PullCrew writes its first version from your AI
connection, and changes it again only when you change the AI's address or model there. A save is
checked with OpenCode first. What PullCrew sets for each session wins over the file: its own agent and
instructions, the model and the permissions chosen in the app, and no automatic updates.

From then on the app runs new work on the server. You can
still choose this computer for each one. **Everything on Cloud**, in the same settings, decides
which of the two is selected first.

### Encryption

`http://SERVER:3011` is not encrypted: the network in between can read the pairing, the token
and the keys. On a network you do not trust, use an `https` address or SSH.

### On OpenShift

A virtual machine on OpenShift often has no address that your computer can reach. Give it one:
in the OpenShift web page choose **+ → Import YAML**, paste
[`deploy/openshift/vm-address.yaml`](../deploy/openshift/vm-address.yaml) with your machine's name
in place of `VM-NAME`, and press **Create**. The address is under **Networking → Routes**. It starts
with `https` and is encrypted up to the cluster.

### Through SSH

Keep this running on your computer, and use `http://localhost:3011` as the address in the app.
Chats, terminals and the pages of features all go through it:

```bash
ssh -N -L 3011:localhost:3011 USER@SERVER
```

If port 3011 is taken on your computer, use `3012:localhost:3011` and `http://localhost:3012`.

## Try it at home

With OpenRouter, the AI's address is `https://openrouter.ai/api/v1` and the key is your OpenRouter key.

### On Red Hat's free OpenShift

The [Developer Sandbox](https://developers.redhat.com/developer-sandbox) runs virtual machines
and stops them after an hour. Start the machine again in the web page, and PullCrew is back with
its projects and chats. Keep company code and keys out of it, because Red Hat adds its own SSH
key to every machine there.

1. Create a machine from the template `centos-stream9-server-small`, with 4 CPUs, 16 GiB of
   memory and a 60 GiB disk.
2. Open its **Console** tab, log in with the user and password shown there, get the package, and
   install it.
3. Give it an address, as [above](#on-openshift).

### On Windows

A Windows computer can be the server too, with Ubuntu in WSL 2 and 30 GB of free disk:

1. In PowerShell, run `wsl --install -d Ubuntu`, restart if it asks, and open Ubuntu. If
   you have Docker Desktop, turn off its WSL integration for Ubuntu.
2. Run `sudo bash /mnt/c/Users/NAME/Downloads/PullCrew-linux.run`.
3. In the app, use the address `http://localhost:3011`. Keep the Ubuntu window open,
   because Windows stops Ubuntu soon after the last window closes.

## Add your workspace

In the app, choose **New project → Import a repo** and paste the HTTPS addresses of
your repositories, such as `https://gitlab.company.com/shop/web.git`. You can paste
several at once. The server clones them side by side into one workspace with its
GitLab token.

Then open **How to run your workspace** in the project's settings: PullCrew proposes
how each service starts, tries it in a container, and waits for your approval.

Put what your services read from the environment, such as the address of a database, in the
project's settings under **Environment**. You can paste a whole `.env` file. Every
worker's container gets them, and they are never committed.

## Use it

Ask the orchestrator for features. When you want to see one, write "show me the
checkout page" or "show me both" in the chat, and the pages open beside it. Workers
push and open merge requests only when you say so.

You need no terminal for this. The server has a few commands for its own upkeep:

| Command | What it does |
| --- | --- |
| `sudo pullcrew pair` | Shows a new code for another computer |
| `sudo pullcrew start` | Starts PullCrew again |
| `sudo pullcrew status`, `sudo pullcrew logs` | Shows whether it runs, and its log |
| `sudo pullcrew stop` | Stops it until the next start |

After a restart of the server, PullCrew starts by itself. A worker
continues its conversation when you open it or the orchestrator writes to it.

## Where things are

- `/var/lib/pullcrew` holds projects, chats, the database and the connections, with the token and the
  keys. Keep it on a local disk.
- `/etc/pullcrew/settings.env` can hold the same connections and a few more settings, for someone who
  prepares servers for others. What is saved in the app wins. After a change, run `sudo pullcrew start`.
- `/etc/sysctl.d/90-pullcrew.conf` keeps Docker's network messages off the server's own screen. They
  stay in `dmesg`.
- Workers get the server's certificates, and the names with a dot in its `/etc/hosts`.

## Limits

- PullCrew can use the server's Docker, which is as strong as root there. Use a
  server for PullCrew alone, and pair only your own computers.
- Workers hold the GitLab token, the AI key and the npm token. Use a token with limited rights.
- If the server does not trust a company certificate, the app offers to connect without
  certificate checks. Add the certificate to the server to keep them on.
- npm asks the registry you connected also for packages whose lockfile names another one. Yarn 1
  does not use the registry's token. `PIP_INDEX_URL` in `settings.env` is the same for Python. Without a
  company package server, the dependencies must be in the repository or in an image that you load.

## Build the package

Where there is internet, with Node 24, Go, zstd and Docker:

```bash
(cd frontend && node scripts/prepare-package.mjs --host && npm run build:host)
docker build -f deploy/openshift/image/Dockerfile --build-arg AGENTS="@opencode/cli@2.7.0" -t pullcrew .
bash deploy/vm/build.sh out
```

It holds PostgreSQL and Redis for projects' services. For others, set
`VM_SERVICES="postgres:17-alpine mysql:8"` when you build, or load the output of `docker save` on the
server with `sudo docker load -i FILE`.
