// Package codex adapts the codex worker agent for code-review sessions.
package codex

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"time"

	workeragent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/codex"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/reviewer/agentrestore"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const codexServerListTimeout = 15 * time.Second

// Reviewer is the codex code-review adapter.
type Reviewer struct {
	agent ports.Agent
}

// New builds the codex reviewer adapter.
func New() *Reviewer {
	return &Reviewer{agent: workeragent.New()}
}

// Harness identifies this reviewer in the reviewer registry.
func (r *Reviewer) Harness() domain.ReviewerHarness {
	return domain.ReviewerCodex
}

// InvalidateBinaryResolution forgets the worker plugin's cached executable, so
// the next review runs the release an install just switched to.
func (r *Reviewer) InvalidateBinaryResolution() {
	if invalidator, ok := r.agent.(ports.AgentBinaryResolutionInvalidator); ok {
		invalidator.InvalidateBinaryResolution()
	}
}

var _ ports.Reviewer = (*Reviewer)(nil)
var _ ports.ReviewerCanceller = (*Reviewer)(nil)
var _ ports.ReviewerRestorer = (*Reviewer)(nil)
var _ ports.ReviewerChatProfile = (*Reviewer)(nil)
var _ ports.ReviewerCapabilityProvider = (*Reviewer)(nil)

// ReviewCapabilitySupport reports the permissions Codex's sandbox and config
// enforce.
func (r *Reviewer) ReviewCapabilitySupport() ports.ReviewerCapabilitySupport {
	supported := ports.ReviewerCapabilityStatus{Supported: true}
	return ports.ReviewerCapabilitySupport{
		Commands:    ports.ReviewerCapabilityStatus{Reason: "Codex's sandbox limits what a command can change, not which commands run, so it can't be held to a list."},
		LiveTesting: supported,
		Web:         supported,
		MCP:         ports.ReviewerCapabilityStatus{Reason: "Orchestrator hasn't confirmed that Codex can use connected tools without a person to approve each call."},
	}
}

// ReviewChatHarness selects Codex's typed app-server driver for review runs.
func (r *Reviewer) ReviewChatHarness() domain.AgentHarness { return domain.HarnessCodex }

// ReviewCommand launches the reviewer with an enforced read-only filesystem
// sandbox. Auto approval lets the headless session request the narrowly needed
// network access for posting the review and reporting its result.
func (r *Reviewer) ReviewCommand(ctx context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, error) {
	argv, err := r.agent.GetLaunchCommand(ctx, ports.LaunchConfig{
		Config:           inv.Config,
		DataDir:          inv.DataDir,
		Env:              inv.EndpointEnv,
		SessionID:        inv.ReviewerID,
		WorkspacePath:    inv.WorkspacePath,
		Prompt:           inv.Prompt,
		SystemPrompt:     inv.SystemPrompt,
		SystemPromptFile: inv.SystemPromptFile,
		Permissions:      ports.PermissionModeAuto,
	})
	if err != nil {
		return ports.ReviewCommandSpec{}, err
	}
	capabilityArgs, err := codexCapabilityArgs(ctx, argv, inv)
	if err != nil {
		return ports.ReviewCommandSpec{}, err
	}
	extra := append(codexSandboxArgs(inv), capabilityArgs...)
	return ports.ReviewCommandSpec{Argv: insertBeforePrompt(argv, extra...)}, nil
}

// ReviewRestoreCommand resumes the reviewer Codex conversation captured from
// Codex hooks when AO recreates the reviewer pane after worker restore.
func (r *Reviewer) ReviewRestoreCommand(ctx context.Context, inv ports.ReviewInvocation) (ports.ReviewCommandSpec, bool, error) {
	cmd, ok, err := agentrestore.Command(ctx, r.agent, inv, agentrestore.Options{Permissions: ports.PermissionModeAuto, Env: inv.EndpointEnv})
	if err != nil || !ok {
		return cmd, ok, err
	}
	capabilityArgs, err := codexCapabilityArgs(ctx, cmd.Argv, inv)
	if err != nil {
		return ports.ReviewCommandSpec{}, false, err
	}
	cmd.Argv = insertBeforePrompt(cmd.Argv, append(codexSandboxArgs(inv), capabilityArgs...)...)
	return cmd, true, nil
}

// ReviewMessage returns the centrally-authored task for an existing pane.
func (r *Reviewer) ReviewMessage(_ context.Context, inv ports.ReviewInvocation) (string, error) {
	return inv.Prompt, nil
}

// ReviewCancel stops the active Codex reviewer turn while preserving the
// terminal pane for inspection. Codex advertises "esc to interrupt", and a
// single Escape stops the active turn without queuing prompt text.
func (r *Reviewer) ReviewCancel(context.Context) (ports.ReviewCancelSpec, error) {
	return ports.ReviewCancelSpec{
		Mode:  ports.ReviewCancelInput,
		Input: "\x1b",
	}, nil
}

func insertBeforePrompt(argv []string, extra ...string) []string {
	// Codex CLI 0.173.0+ treats everything after "--" as positional, so the
	// options must go before the delimiter when a prompt is present.
	for i, arg := range argv {
		if arg == "--" {
			out := make([]string, 0, len(argv)+len(extra))
			out = append(out, argv[:i]...)
			out = append(out, extra...)
			return append(out, argv[i:]...)
		}
	}
	// Without a prompt there is no delimiter to insert before: appending keeps
	// trailing option/value pairs like "-c model_instructions_file=..." intact,
	// and Codex parses options after the resume session id too.
	return append(argv, extra...)
}

var codexServerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// codexCapabilityArgs turns off what a reviewer with capabilities was not
// given. Codex has no switch for all MCP servers, so each is disabled by name.
func codexCapabilityArgs(ctx context.Context, argv []string, inv ports.ReviewInvocation) ([]string, error) {
	if inv.Capabilities.IsZero() {
		return nil, nil
	}
	search := "disabled"
	if inv.Capabilities.Web {
		search = "live"
	}
	args := []string{"-c", `web_search="` + search + `"`, "--disable", "apps"}
	listCtx, cancel := context.WithTimeout(ctx, codexServerListTimeout)
	defer cancel()
	cmd := aoprocess.CommandContext(listCtx, argv[0], "mcp", "list", "--json")
	cmd.Dir = inv.WorkspacePath
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Errorf("list Codex MCP servers to turn them off: %w", err)
	}
	var servers []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &servers); err != nil {
		return nil, errors.Errorf("read Codex MCP servers to turn them off: %w", err)
	}
	for _, server := range servers {
		if !codexServerName.MatchString(server.Name) {
			return nil, errors.Errorf("Codex MCP server %q can't be turned off for this review; rename it using only letters, digits, - and _", server.Name)
		}
		args = append(args, "-c", "mcp_servers."+server.Name+".enabled=false")
	}
	return args, nil
}

func codexSandboxArgs(inv ports.ReviewInvocation) []string {
	sandbox := "read-only"
	if inv.Capabilities.LiveTesting || box.DockerRoot(inv.WorkspacePath) != "" {
		sandbox = "danger-full-access"
	}
	args := append([]string{"--sandbox", sandbox}, workeragent.ReviewerShellOverrides(inv.ShellEnv)...)
	return append(args, workeragent.ReviewerShellArgs(map[string]string{
		"AO_PORT":                     os.Getenv("AO_PORT"),
		"AO_DATA_DIR":                 firstNonEmpty(inv.DataDir, os.Getenv("AO_DATA_DIR")),
		"AO_RUN_FILE":                 firstNonEmpty(inv.RunFilePath, os.Getenv("AO_RUN_FILE")),
		"AO_REVIEW_WORKER_SESSION_ID": string(inv.WorkerSessionID),
	})...)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
