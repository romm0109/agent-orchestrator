package opencodev2

import (
	"encoding/json"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors/errorstest"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestErrorOriginStack(t *testing.T) {
	_, _, err := applyReviewerPolicy([]string{"opencode"}, ports.ReviewInvocation{}, "linux")
	errorstest.RequireOriginStack(t, err, "adapters/reviewer/opencodev2")
}

func TestWindowsReviewerUsesGitBash(t *testing.T) {
	const worker = configContentPrefix + `{"shell":"pwsh","default_agent":"a","agents":{"a":{}}}`
	for goos, want := range map[string]string{"windows": "bash", "linux": "pwsh"} {
		_, content, err := applyReviewerPolicy([]string{"env", worker, "opencode"}, ports.ReviewInvocation{}, goos)
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			Shell string `json:"shell"`
		}
		if err := json.Unmarshal([]byte(content), &config); err != nil || config.Shell != want {
			t.Fatalf("%s shell = %q (%v), want %q", goos, config.Shell, err, want)
		}
	}
}
