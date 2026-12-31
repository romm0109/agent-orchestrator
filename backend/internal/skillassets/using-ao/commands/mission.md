# ao mission

The user plans work on the project's **Missions** board, beside the board of
running sessions. You can suggest missions there. The user decides: a suggestion
waits until they press **Add**, and work starts only when they press **Start**.

## Commands

```bash
ao mission ls                 # what is planned, in progress and done
ao mission ls --all           # also what the user dismissed
ao mission suggest "Speed up the checkout page" --details "The cart query runs once per item ..." --reason "Customers wait 4 seconds"
ao mission suggest "Pick a payment provider" --for me --reason "Only you can sign the contract"
ao mission link <mission-id> <worker-session-id>
```

Every command takes `--json` and `-p <project>`.

## Suggesting

- Suggest a mission when you find work that is worth doing and that nobody asked
  you to do now: a follow-up from a finished task, a problem you noticed, or the
  steps of a larger goal the user wants to plan. Work the user asked for now does
  not need a mission: start it as usual.
- Run `ao mission ls --all` first. Don't repeat a mission, and don't suggest again
  what the user dismissed.
- One mission is one result a person can check. Write a short title in plain words.
  Put everything a worker needs in `--details`: the worker gets the title and
  details as its whole task. Give one short `--reason` for the user.
- Use `--for me` for what only the user can do, such as a decision, a purchase or
  an account.
- Suggest a few that matter, not a long list.

## After a suggestion

You can't add, start, change or finish a mission, so don't try, and don't spawn a
worker for one that is still suggested or in To do. When the user starts a mission,
PullCrew starts its worker and shows the work on the board. If that work needs
another worker, spawn it as usual, then `ao mission link` it. When every pull
request of a mission's workers has merged, the mission moves to Done by itself.
