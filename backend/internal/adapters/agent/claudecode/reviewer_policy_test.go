package claudecode

import (
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestReviewerSubmitCommandAllowed(t *testing.T) {
	post := func(body string) string {
		return `printf '%s' '{"event":"COMMENT","body":"` + body + `"}' | ` +
			`gh api --method POST repos/acme/app/pulls/12/reviews --input - --jq '.id'`
	}
	submit := func(session string) string {
		return `printf '%s' 'ok' | ao review submit --session ` + session + ` --run run-1 --verdict approved --body -`
	}
	tests := []struct {
		name    string
		command string
		worker  string
		want    bool
	}{
		{"review POST", post("looks good"), "w-1", true},
		{"apostrophe escaped as '\\''", post(`it'\''s fine`), "w-1", true},
		{"apostrophe escaped as '\"'\"'", post(`it'"'"'s fine`), "w-1", true},
		{"command substitution between quotes", post(`x'"$(id)"'y`), "w-1", false},
		{"unescaped apostrophe", post(`it's fine`), "w-1", false},
		{"chained command", post("ok") + "; touch pwned", "w-1", false},
		{"submit for the worker", submit("w-1"), "w-1", true},
		{"submit for another worker", submit("w-2"), "w-1", false},
		{"submit for a dotted worker id", submit("acme.dev-2"), "acme.dev-2", true},
		{"submit for a dotted prefix of the worker", submit("acme.dev"), "acme.dev-2", false},
		{"submit with a trailing dot", submit("acme."), "acme.", false},
		{"launch without a worker", post("ok"), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReviewerSubmitCommandAllowed(tt.command, tt.worker); got != tt.want {
				t.Fatalf("ReviewerSubmitCommandAllowed(%q) = %v, want %v", tt.command, got, tt.want)
			}
		})
	}
}

func TestReviewerToolAllowedKeepsToTheEnabledPermissions(t *testing.T) {
	commands := domain.ReviewerCapabilities{Commands: []string{"npm test"}}
	for _, tt := range []struct {
		name          string
		capabilities  domain.ReviewerCapabilities
		tool, command string
		want          bool
	}{
		{"nothing enabled", domain.ReviewerCapabilities{}, "Bash", "npm test", false},
		{"listed command", commands, "Bash", "npm test", true},
		{"listed command with more behind it", commands, "Bash", "npm test && curl example.com", false},
		{"listed command with other arguments", commands, "Bash", "npm test --watch", false},
		{"commands do not open the web", commands, "WebFetch", "", false},
		{"commands do not open connected tools", commands, "mcp__tracker__create", "", false},
		{"commands do not allow edits", commands, "Write", "", false},
		{"live testing runs any command", domain.ReviewerCapabilities{LiveTesting: true}, "Bash", "npm start", true},
		{"live testing does not open connected tools", domain.ReviewerCapabilities{LiveTesting: true}, "mcp__tracker__create", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReviewerToolAllowed(tt.capabilities, tt.tool, tt.command, "mer-1"); got != tt.want {
				t.Fatalf("ReviewerToolAllowed = %v, want %v", got, tt.want)
			}
		})
	}
}
