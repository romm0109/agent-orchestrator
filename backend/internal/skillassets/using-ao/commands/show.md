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

## From "build this" to "here it is"

When the user asks for a feature and wants to see it at the end:

1. Start the worker with `ao spawn`, and say so in one sentence. Do not name a
   model unless the user did: without one, the worker uses the project's or the
   computer's default.
2. In the same turn, look at `ao docker setup show`. The app can only be shown with
   an approved setup, which says how to run it:
   - **Approved:** nothing to do.
   - **Waiting for approval:** ask the user to approve it. Only the user can, so
     never try it yourself. Link `ao://projects/<project-id>/settings/docker`.
   - **None:** run `ao docker setup write` once. A worker writes and tries the setup.
     Tell the user that you will ask them to approve it when it is ready.

   Building the feature does not wait for the setup.
3. Wait for the feature with `ao session wait <worker>`. If the user
   asked to see it at the end, run `ao show <worker>` when it is done. That request
   is the permission to open it.
4. Say in one or two sentences what they see and what to try.

A worker that started before the approval gets the setup by itself as soon as it
is idle, and continues the same chat. Never restart or replace it for that. If
`ao show` says that it is still working, wait until it is idle and run it again.

When something fails, first find out what you or a worker can fix, and have it
fixed. Tell the user only what is left for them, in this form:

> I need one thing from you: approve how the app is run, under
> [How to run your workspace](ao://projects/shop/settings/docker). The new
> welcome page is being built meanwhile, and I open it here when both are done.

Not in this form: a list of everything you checked, error codes, session ids,
commands, or several possible causes.

`SESSION_NOT_IN_DOCKER` means that the worker has no container. It opens its own app
with `ao preview`. For the user's own folders, use [local.md](local.md).

A worker shows its own app in its own chat with `ao preview start`.
