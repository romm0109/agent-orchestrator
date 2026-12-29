package review

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// localReviewTask is the review task for changes that are only on this
// computer: there is no pull request, and nothing is posted anywhere.
func localReviewTask(spec LaunchSpec, queueText string) string {
	base, shell := "The queue names each task's base commit. Use", localReviewShellText(spec)
	if spec.Environment != nil && spec.Environment.Container != "" {
		base, shell = "Use", shell+containerTaskText(spec)
	}
	return fmt.Sprintf(`Review the changes worker session %[1]s made. They are only on this computer: there is no pull request. Where your role says "pull request", it means these changes. Each head commit in the queue is a private copy that also holds the worker's uncommitted files.
%[2]s

Complete every review task in the queue autonomously. Do not ask the user whether to continue, and do not stop after the first task unless the checkout is genuinely unusable for every queued task.

For each task, use its queued head commit as the review target. %[3]s `+"`git diff <base-commit>...<head-commit-from-queue>`"+` to see the changes. Read source and tests at the target commit with `+"`git show`"+`. The worker may change the checkout while you review: do not substitute the working tree or local HEAD for the queued commit. Inspect relevant callers, callees, and repository guidance before drawing conclusions.
When a task names a commit you last reviewed, start with `+"`git diff <that-commit> <head-commit-from-queue>`"+`: check that your earlier findings are fixed and review what is new. You already judged the rest, so raise something there only when the new changes break it.
Never push, and never use `+"`gh` or `glab`"+` or post anything to a code host: nobody outside this computer may see these changes.
%[4]s
%[5]s`, spec.WorkerID, queueText, base, shell, localSubmitText(spec, runtime.GOOS))
}

func localReviewShellText(spec LaunchSpec) string {
	if spec.Harness != domain.ReviewerOpenCodeV2 {
		return ""
	}
	listed := ""
	if len(spec.Capabilities.Commands) > 0 {
		listed = " and the commands listed under your extra permissions"
	}
	return `
Your shell runs only ` + "`git diff`, `git log`, `git show`, `git status`, `git rev-parse`, `git merge-base`, and `git ls-tree`" + listed + `; use the read, glob, and grep tools for files. Put the subcommand first and run each one alone, without pipes, redirections, chaining, or environment assignments. The submit command below is the only pipeline allowed.
`
}

const localFindingRules = `   - The worker treats each finding as a required change, and the user reads it under that line. So give every finding that requires a change its own entry, on the most relevant changed line, including design-level findings. Leave optional suggestions out of the findings; mention them in the review text only.
   - A finding's line is a line number in the head commit's version of the file, on a line in that task's diff. Start each finding with [P1] for an urgent defect, [P2] for a defect that should be fixed, or [P0] only for an unconditional critical failure. Explain the trigger, observed code path, and consequence in a short paragraph. Give the smallest useful correction; do not ask for a broad rewrite.
   - In the review text, say whether you ask for changes or approve, describe the areas inspected, and disclose unavailable context or checks. Never claim to have run tests.`

func localSubmitText(spec LaunchSpec, goos string) string {
	command, entries, rules := localSubmitCommand(spec, goos)
	return fmt.Sprintf(`For each task, submit your review to PullCrew with one command. PullCrew keeps it on this computer, shows it to the user and gives it to the worker.

~~~sh
%[1]s
~~~

   - Use that task's exact run ID.
   - %[2]s
%[3]s

%[4]s

If the command reports that the run was superseded, skip it without retrying and continue with the next task.
Do not retry a failing submit command more than twice. If it still fails, stop and report the command's error output in your final message instead of trying again.`, command, entries, localFindingRules, rules)
}

// localSubmitCommand returns a submit command the harness's permission rules
// allow, how it carries findings, and how to write it.
func localSubmitCommand(spec LaunchSpec, goos string) (command, entries, rules string) {
	switch spec.Harness {
	case domain.ReviewerOpenCodeV2, domain.ReviewerKiro, domain.ReviewerAgy:
		_, record, _ := reviewSubmitExamplesFor(spec, goos)
		command = strings.Replace(record, " --review-id <id-from-step-1>", "", 1)
		entries = "Put each finding in the review text itself, after your summary: `[[<file>:<n>]]` followed by the finding, for example `[[src/app.ts:42]] [P1] …`. Write `[[<file>:LEFT:<n>]]` with the base side's line number for a deleted line. PullCrew shows each one under that line. Write none only when nothing needs to change."
		switch {
		case spec.Harness == domain.ReviewerKiro:
			rules = "Encode the UTF-8 review text as one unwrapped base64 string. Use base64 -D if your platform requires it."
		case spec.Harness == domain.ReviewerOpenCodeV2:
			rules = "Write the whole review text as one JSON string in double quotes, on one line inside the single quotes. Write each newline as \\n and each tab as \\t, escape double quotes and backslashes as usual, and wherever these characters appear write their JSON escapes instead: " + shellSafeJSONEscapes(openCodeV2DeniedPrintfChars) + ". Do not use base64."
		case goos == "windows":
			rules = "Write the whole review text as one JSON string in double quotes, on one line inside the single quotes. Write each newline as \\n and each tab as \\t, escape double quotes and backslashes as usual, and wherever these characters appear write their JSON escapes instead: " + shellSafeJSONEscapes(agyWindowsDeniedBodyChars) + "."
		default:
			rules = `Keep the command on one physical line, and in the printf operand replace every single quote with '\''. Run it alone as shown, without extra pipes, redirections, chaining, or heredocs.`
		}
		return command, entries, rules
	case domain.ReviewerClaudeCode:
		const delimiter = ports.ReviewSubmitHeredocDelimiter
		return fmt.Sprintf("ao review submit --session %s --run <run-id> --verdict <approved|changes_requested> --body - --comment-path '<file>' --comment-line <n> --comment-body '<finding>' <<'%s'\n<your full review markdown>\n%s", spec.WorkerID, delimiter, delimiter),
			"Give each finding its own `--comment-path '<file>' --comment-line <n> --comment-body '<finding>'` group. For a deleted line, write --comment-line LEFT:<n> with its line number on the base side. Leave out the --comment-* flags only when nothing needs to change.",
			fmt.Sprintf(`Command rules:
- The quoted heredoc passes the review text through exactly as written. Do not shell-escape anything inside it.
- Write each --comment-path and --comment-body as one single-quoted string, and replace every single quote inside it with '\''. Keep each comment on one line.
- Put the closing %[1]s alone on its own line with no indentation, write nothing after it, and never write a line that is exactly %[1]s inside the review text.
- Run the command exactly as shown: no other commands, redirections, or files around it.

If the heredoc fails because the shell cannot create a temp file for the here document, run the same command once more with the review text piped through printf instead: `+"`printf '%%s' '<the same text>' | <the same command without the heredoc>`"+`. In that form, replace every single quote in the text with '\''.`, delimiter)
	default:
		review := `[{"runId":"<run-id>","verdict":"<approved|changes_requested>","body":"<review Markdown>","comments":[{"path":"<file>","line":<n>,"side":"RIGHT","body":"<finding>"}]}]`
		return "printf '%s' '" + review + "' | ao review submit --session " + string(spec.WorkerID) + " --reviews -",
			`Give each finding its own entry in "comments". Use side RIGHT for the new version of a line, or LEFT for a deleted line with its line number on the base side. Leave "comments" empty only when nothing needs to change.`,
			`Command rules:
- Keep the command on one physical line. In the printf operand replace every single quote with '\''.
- Write the JSON on one line: in its strings write each newline as \n and escape double quotes and backslashes.
- "body" is your whole review Markdown.
- Use the worker session shown above and that task's exact run ID.`
	}
}
