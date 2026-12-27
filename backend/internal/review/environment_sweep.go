package review

import (
	"context"
	"log/slog"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func (e *Engine) prepareEnvironment(ctx context.Context, projectID domain.ProjectID, spec LaunchSpec, pr domain.PullRequest) (*Environment, error) {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok {
		return nil, errors.New("this launcher cannot give a reviewer its own checkout")
	}
	instructions := ""
	if spec.Capabilities.LiveTesting && e.projects != nil {
		project, found, err := e.projects.GetProject(ctx, string(projectID))
		if err != nil {
			return nil, err
		}
		if found {
			instructions = project.Config.LiveTestInstructions
		}
	}
	return launcher.PrepareEnvironment(ctx, spec, pr, instructions)
}

// IsLiveTestRun reports whether runID is served by a live tester, whose review
// Orchestrator posts.
func (e *Engine) IsLiveTestRun(runID string) (bool, error) {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok || runID == "" {
		return false, nil
	}
	environments, err := launcher.Environments()
	if err != nil {
		return false, err
	}
	for _, env := range environments {
		if env.RunID == runID {
			return env.LiveTesting, nil
		}
	}
	return false, nil
}

// environmentTargets keeps the reaper passing by while any environment is on
// disk, also after its run ended. They name no reviewer to probe.
func (e *Engine) environmentTargets() []ports.ReviewerTarget {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok {
		return nil
	}
	environments, err := launcher.Environments()
	if err != nil {
		slog.Default().Warn("list reviewer checkouts", "err", err)
		return nil
	}
	var targets []ports.ReviewerTarget
	for _, env := range environments {
		targets = append(targets, ports.ReviewerTarget{SessionID: env.WorkerID})
	}
	return targets
}

// sweepEnvironments stops and removes every environment whose review ended,
// however it ended and whichever daemon started it.
func (e *Engine) sweepEnvironments(ctx context.Context) error {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok {
		return nil
	}
	environments, err := launcher.Environments()
	if err != nil {
		return err
	}
	var errs []error
	for _, env := range environments {
		if err := e.sweepEnvironment(ctx, launcher, env); err != nil {
			errs = append(errs, errors.Errorf("clean up after reviewer launch %s: %w", env.LaunchID, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) sweepEnvironment(ctx context.Context, launcher environmentLauncher, env *Environment) error {
	unlock, ok := e.tryLockWorker(env.WorkerID)
	if !ok {
		return nil
	}
	defer unlock()
	// The path is reused, so env may since have made way for a newer launch.
	current, err := launcher.Environments()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(current, func(other *Environment) bool { return other.root == env.root && other.LaunchID == env.LaunchID }) {
		return nil
	}
	ended, err := e.environmentEnded(ctx, env)
	if err != nil || !ended {
		return err
	}
	reviews, err := e.store.ListReviewsBySession(ctx, env.WorkerID)
	if err != nil {
		return err
	}
	for _, review := range reviews {
		if review.ID != env.ReviewID || review.ReviewerLaunchID != env.LaunchID || review.ReviewerHandleID == "" {
			continue
		}
		if err := e.stopEndedReviewer(ctx, review); err != nil {
			return err
		}
	}
	return launcher.RemoveEnvironment(ctx, env)
}

func (e *Engine) environmentEnded(ctx context.Context, env *Environment) (bool, error) {
	if env.RunID == "" {
		return e.clock().Sub(env.CreatedAt) > e.runs.config.LaunchTimeout, nil
	}
	run, found, err := e.store.GetReviewRun(ctx, env.RunID)
	if err != nil || !found {
		return !found, err
	}
	return run.Status.IsFinal() && (run.EndedAt == nil || e.clock().Sub(*run.EndedAt) >= environmentEndGrace), nil
}

// removeEndedEnvironments clears what this reviewer's ended reviews left
// behind, so its next one can use the same path. What it cannot remove stays
// for the sweep.
func (e *Engine) removeEndedEnvironments(ctx context.Context, review domain.Review) error {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok {
		return nil
	}
	environments, err := launcher.Environments()
	if err != nil {
		return err
	}
	for _, env := range environments {
		if env.ReviewID != review.ID {
			continue
		}
		if err := e.stopEndedReviewer(ctx, review); err != nil {
			return err
		}
		if err := launcher.RemoveEnvironment(ctx, env); err != nil {
			slog.Default().WarnContext(ctx, "remove previous reviewer checkout", "launch", env.LaunchID, "err", err)
		}
	}
	return nil
}

// stopEndedReviewer ends a reviewer whose checkout is about to go. Its native
// conversation stays on record for its next review.
func (e *Engine) stopEndedReviewer(ctx context.Context, review domain.Review) error {
	stopped, err := e.forceStop(ctx, review)
	if err != nil {
		return err
	}
	if !stopped {
		return errors.Errorf("reviewer %s is not confirmed stopped", review.ID)
	}
	return e.store.ClearReviewerHandleByReviewer(ctx, review.SessionID, review.Key())
}
