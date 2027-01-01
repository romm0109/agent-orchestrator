# PullCrew on your own Linux server, with no internet

PullCrew runs on a Linux server. Each worker there has its own container with the
whole workspace, its services and its sample data. The desktop app on your
computer only shows it, so work continues while your computer is off.

The files are in [`deploy/vm/`](../deploy/vm/).

## What the server needs

- Linux on x86_64 with systemd, and a user who can use `sudo`. Docker needs the
  `iptables` program. The installer adds it with `apt` or `dnf` when it is missing.
- 25 GB of free disk, and more for your projects. Each running worker needs memory
  for its agent and its own copy of the services.
- A way to reach your GitLab and your LiteLLM. It needs nothing from the internet.
- Port 3011 open from your computer, or SSH (see [Connect through SSH](#connect-through-ssh)).

The package brings Docker. A server that has Docker 24 or newer keeps its own.

## Get the package

The package is one folder, `PullCrew-<version>-vm-x64`, of about 3 GB. Take the
`vm-package` file from a run of the **Linux server package** workflow on GitHub, or
build the folder where there is internet, with Node 24, Go, zstd and Docker:

```bash
(cd frontend && node scripts/prepare-package.mjs --host && npm run build:host)
docker build -f deploy/openshift/image/Dockerfile --build-arg AGENTS="@opencode/cli@2.7.0" -t pullcrew .
bash deploy/vm/build.sh VERSION out
```

It holds PostgreSQL and Redis for projects' services. For others, set
`VM_SERVICES="postgres:17-alpine mysql:8"` when you build, or put files from
`docker save` in the package's `images` folder.

## Install it

Copy the folder to the server, for example with MobaXterm or `scp`. Then run:

```bash
cd PullCrew-VERSION-vm-x64
sudo bash install.sh
```

It asks for the address and token of your GitLab, the address and key of your
LiteLLM, the model to start with, and your name and email for commits. It ends with an address and a code.
In the app on your computer, open **Settings → Remote hosts → Add host** and enter both.

From then on the app runs new work on the server. **Everything on Cloud**, in the
same settings, turns that off.

### Connect through SSH

A virtual machine on OpenShift often has no address that your computer can reach,
except for SSH. Keep this running on your computer, and use `http://localhost:3011`
as the address in the app. Chats, terminals and the pages of features all go through it:

```bash
ssh -N -L 3011:localhost:3011 USER@SERVER
```

With OpenShift's own tool, `virtctl port-forward vm/NAME 3011:3011` does the same. If
port 3011 is taken on your computer, use `3012:localhost:3011` and `http://localhost:3012`.

## Try it at home

Any service with OpenAI's API can stand in for LiteLLM when its address ends in `/v1`. For
OpenRouter, the address is `https://openrouter.ai/api/v1`, the key is your OpenRouter key,
and the model is one of its names, such as `z-ai/glm-5.3-flash`.

### On Red Hat's free OpenShift

The [Developer Sandbox](https://developers.redhat.com/developer-sandbox) runs virtual machines
and stops them after an hour. Start the machine again in the web page, and PullCrew is back with
its projects and chats. Keep company code and keys out of it, because Red Hat adds its own SSH
key to every machine there.

1. Create a machine named `pullcrew` from the template `centos-stream9-server-small`, with 4 CPUs,
   16 GiB of memory, a 60 GiB disk and your public SSH key. Red Hat's own images need a
   subscription to install the packages below.
2. On your computer, install `oc` and `virtctl` (`brew install openshift-cli virtctl` on a Mac),
   and run the `oc login` command from **Copy login command** in the page's top right menu.
3. Open the machine with `virtctl ssh -i KEY cloud-user@vm/pullcrew`, run
   `sudo dnf install -y unzip iptables-nft`, get the package there, and install it.
4. On your computer, keep `virtctl port-forward vm/pullcrew 3011:3011` running, and use
   `http://localhost:3011` in the app.

### On Windows

A Windows computer can be the server too, with Ubuntu in WSL 2 and 30 GB of free disk:

1. In PowerShell, run `wsl --install -d Ubuntu`, restart if it asks, and open Ubuntu. If
   you have Docker Desktop, turn off its WSL integration for Ubuntu.
2. Go to the unpacked package, for example `cd /mnt/c/Users/NAME/Downloads/PullCrew-VERSION-vm-x64`,
   and run `sudo bash install.sh`.
3. In the app, use the address `http://localhost:3011`. Keep the Ubuntu window open,
   because Windows stops Ubuntu soon after the last window closes.

## Add your workspace

In the app, choose **New project → Import a repo** and paste the HTTPS addresses of
your repositories, such as `https://gitlab.company.com/shop/web.git`. You can paste
several at once. The server clones them side by side into one workspace with its
GitLab token.

Then open **How to run your workspace** in the project's settings: PullCrew proposes
how each service starts, tries it in a container, and waits for your approval.

## Use it

Ask the orchestrator for features. When you want to see one, write "show me the
checkout page" or "show me both" in the chat, and the pages open beside it. Workers
push and open merge requests only when you say so.

You need no terminal for this. The server has a few commands for its own upkeep:

| Command | What it does |
| --- | --- |
| `sudo pullcrew pair` | Shows a new code for another computer |
| `sudo pullcrew start` | Starts again after a change in `/etc/pullcrew/settings.env` |
| `sudo pullcrew status`, `sudo pullcrew logs` | Shows whether it runs, and its log |
| `sudo pullcrew stop` | Stops it until the next start |

To update, copy the new package and run its `install.sh`. Settings, projects and
chats stay. After a restart of the server, PullCrew starts by itself. A worker
continues its conversation when you open it or the orchestrator writes to it.

## Where things are

- `/var/lib/pullcrew` holds projects, chats and the database. Keep it on a local disk.
- `/etc/pullcrew/settings.env` holds the settings, with the token and the key. Only root can read it.
- Workers get the server's certificates, and the names with a dot in its `/etc/hosts`.

## Limits

- PullCrew can use the server's Docker, which is as strong as root there. Use a
  server for PullCrew alone, and pair only your own computers.
- Workers hold the GitLab token and the LiteLLM key. Use a token with limited rights.
- If the server does not trust your GitLab's or LiteLLM's certificate, the installer
  turns certificate checks off and says so. Add the company's certificate to the
  server to keep them on.
- Packages that a project installs come from `NPM_CONFIG_REGISTRY` and
  `PIP_INDEX_URL` in the settings. Without a company package server, the
  dependencies must be in the repository or in an image that you load.
