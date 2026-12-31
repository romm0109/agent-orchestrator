# PullCrew on OpenShift, with no internet

PullCrew runs in one pod. Projects, workers, agents and the browser are all in
it, and the desktop app on your computer only shows them. The pod needs your
GitLab and your LiteLLM, and nothing from the internet.

The files are in [`deploy/openshift/`](../deploy/openshift/).

## Bring the image in

The image is a file, `PullCrew-<version>-openshift-x64.tar.gz`, about 2 GB.
Where there is internet, take it from the release, or build it from the
repository root with Node 24, Go and Docker:

```bash
(cd frontend && node scripts/prepare-package.mjs --host && npm run build:host)
docker build -f deploy/openshift/image/Dockerfile -t pullcrew .
docker save pullcrew | gzip > pullcrew.tar.gz
```

Inside the company, copy it into your registry:

```bash
skopeo copy docker-archive:pullcrew.tar.gz docker://REGISTRY/PROJECT/pullcrew:VERSION
```

## Settings

1. In `kustomization.yaml`, set `newName` and `newTag` to the image in your registry.
2. Fill in `settings.env`: GitLab, LiteLLM, your git name and email, and the
   company's npm and pip addresses.
3. Copy `secrets.env.example` to `secrets.env` and fill in the GitLab token and
   the LiteLLM key. Git ignores this file. The token needs the `api` and
   `write_repository` scopes.

## Start it

```bash
oc project YOUR-PROJECT
oc apply -k deploy/openshift
oc logs -f deploy/pullcrew
```

The log says `pullcrew: ready` after about half a minute. To connect a computer,
get a one-time code and the address:

```bash
oc exec deploy/pullcrew -- ao remote pair
oc get route pullcrew
```

In the desktop app, open **Settings → Remote hosts**, turn it on, and add the
route's `https://` address with the code. No account and no internet are needed.
If your computer does not know the company's certificate, turn on **Skip the
certificate check** for this server.

Its projects then work like local ones, with their services, plugins and reviewers.
In **Settings → Plugins** and **Settings → Reviewers**, choose the server in the
menu at the top. Only a paired computer can use plugins and services: both run
code in the pod, so the shared password does not open them.

A changed setting makes a new pod when you apply again. Only one pod may run:
PullCrew keeps track of running work in memory. A restart stops running workers;
their chats and files stay on the disk.

## What the pod does at every start

- Gives OpenShift's random user a name, and git your name, email and token.
- Writes LiteLLM and its list of models into the settings of OpenCode 2, Claude
  Code, Codex, Qwen, Kilo, Crush and Pi. It changes only its own part of a file,
  except in Codex's `config.toml`, which it writes once.
- With `AO_TLS_SKIP_VERIFY=true`, turns certificate checks off for PullCrew, git,
  Node, npm, pip, curl, glab, Python and Chromium. Codex and Python's `requests`
  have no such switch, so the pod asks GitLab, LiteLLM, the package addresses and
  `TRUST_HOSTS` for their certificates and trusts what they send. This needs a
  server that sends its full chain.

With checks off, someone who can intercept traffic on the company network could
read the token and the key. Use a GitLab token with limited rights.

## Limits

- Everyone who connects controls everything in the pod. Pair only your own computers.
- Workers share the pod, so they can read each other's files and the keys.
- The disk must be a block disk. SQLite files do not work on a shared network folder.
- Docker does not run in the pod.
- Agents that need their own online account do not work.

## Add a language or tool

Build a small image on top and point `kustomization.yaml` at it:

```dockerfile
FROM REGISTRY/PROJECT/pullcrew:VERSION
USER 0
RUN apt-get update && apt-get install -y --no-install-recommends openjdk-21-jdk-headless maven
USER 1001:0
```
