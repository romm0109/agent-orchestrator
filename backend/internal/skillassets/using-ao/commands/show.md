# ao show

Start the services and apps of workers that run in their own containers, and
open them in a browser beside **your** chat. The user tries the feature there
and tells you what to change. The workers go on with what they do.

```bash
ao show shop-2            # one feature
ao show shop-2 shop-3     # two, side by side; at most 4
ao show --close           # close them; the apps go on running
```

Each call replaces what was open. An app that already runs is not restarted, so
code that needs a restart needs `ao preview start` in the worker: ask the worker
with `ao send`.

- **Only when the user asks** to see, open or try a feature. When a feature is
  finished, say so and offer to show it. Do not open it by yourself.
- The first start can take minutes. The command waits and prints each step.
- When it fails, the user sees the services and the log beside the chat. Tell them
  in one or two plain sentences what is wrong, and have the worker fix it. Then run
  `ao show` again.
- When the user wants a change, send it to the worker of that feature. Name the
  feature, not the session id, when you talk to the user.
- Nothing is pushed by showing it. Workers open pull requests when the user says so.

`SESSION_NOT_IN_DOCKER` means that the worker has no container. It opens its own app
with `ao preview`. For the user's own folders, use [local.md](local.md).

A worker shows its own app in its own chat with `ao preview start`.
