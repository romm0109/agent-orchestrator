package review

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const capabilityUnconfirmed = "Orchestrator hasn't confirmed that this agent can enforce this permission."

// capabilityLauncher is the optional launcher side of reviewer permissions.
type capabilityLauncher interface {
	CapabilitySupport(harness domain.ReviewerHarness) ports.ReviewerCapabilitySupport
	LaunchedCapabilities(ctx context.Context, handleID, launchID string) domain.ReviewerCapabilities
}

var _ capabilityLauncher = (*agentLauncher)(nil)

// CapabilitySupport reports which optional permissions harness can enforce,
// with a reason for each one it can't.
func (l *agentLauncher) CapabilitySupport(harness domain.ReviewerHarness) ports.ReviewerCapabilitySupport {
	var support ports.ReviewerCapabilitySupport
	if reviewer, ok := l.reviewers.Reviewer(harness); ok {
		if provider, ok := reviewer.(ports.ReviewerCapabilityProvider); ok {
			support = provider.ReviewCapabilitySupport()
		}
	}
	for _, status := range []*ports.ReviewerCapabilityStatus{&support.Commands, &support.LiveTesting, &support.Web, &support.MCP} {
		if !status.Supported && status.Reason == "" {
			status.Reason = capabilityUnconfirmed
		}
	}
	return support
}

// LaunchedCapabilities returns the permissions the live reviewer was started
// with. They are fixed for the life of its process.
func (l *agentLauncher) LaunchedCapabilities(ctx context.Context, handleID, launchID string) domain.ReviewerCapabilities {
	stamp, ok := l.readLaunchPolicy(ctx, handleID)
	if !ok || launchID == "" || stamp.LaunchID != launchID {
		return domain.ReviewerCapabilities{}
	}
	return stamp.Capabilities
}

// CapabilitySupport reports which optional permissions harness can enforce.
func (e *Engine) CapabilitySupport(harness domain.ReviewerHarness) ports.ReviewerCapabilitySupport {
	if launcher, ok := e.launcher.(capabilityLauncher); ok {
		return launcher.CapabilitySupport(harness)
	}
	unconfirmed := ports.ReviewerCapabilityStatus{Reason: capabilityUnconfirmed}
	return ports.ReviewerCapabilitySupport{Commands: unconfirmed, LiveTesting: unconfirmed, Web: unconfirmed, MCP: unconfirmed}
}

func (e *Engine) checkCapabilities(harness domain.ReviewerHarness, capabilities domain.ReviewerCapabilities) error {
	if err := capabilities.Validate(); err != nil {
		return errors.Errorf("%w: reviewer permissions: %w", ErrInvalid, err)
	}
	if capabilities.IsZero() {
		return nil
	}
	support := e.CapabilitySupport(harness)
	for _, check := range []struct {
		name   string
		wanted bool
		status ports.ReviewerCapabilityStatus
	}{
		{"listed commands", len(capabilities.Commands) > 0, support.Commands},
		{"live testing", capabilities.LiveTesting, support.LiveTesting},
		{"web", capabilities.Web, support.Web},
		{"MCP", capabilities.MCP, support.MCP},
	} {
		if check.wanted && !check.status.Supported {
			return errors.Errorf("%w: %s is unavailable for %s: %s", ErrInvalid, check.name, harness, check.status.Reason)
		}
	}
	return nil
}

func (e *Engine) launchedCapabilities(ctx context.Context, review domain.Review) domain.ReviewerCapabilities {
	launcher, ok := e.launcher.(capabilityLauncher)
	if !ok || review.ReviewerHandleID == "" {
		return domain.ReviewerCapabilities{}
	}
	return launcher.LaunchedCapabilities(ctx, review.ReviewerHandleID, review.ReviewerLaunchID)
}
