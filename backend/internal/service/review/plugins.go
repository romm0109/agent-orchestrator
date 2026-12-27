package review

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
)

// pluginReviewPoll is how often a plugin's review step looks at its review.
var pluginReviewPoll = 2 * time.Second

// JoinPlugin makes the worker's review rounds wait for a plugin workflow. A
// workflow that already joined keeps its place, unless again is set. prURL
// limits it to one pull request.
func (s *Service) JoinPlugin(ctx context.Context, workflow domain.PluginWorkflow, name, prURL string, again bool) error {
	_, err := s.holdForPlugin(ctx, workflow, name, prURL, again, true)
	return err
}

// PluginSendsBack puts a workflow's message to its worker into the worker's
// review rounds. It returns false when there is no round to put it in, so the
// message has to be sent on its own. Without open it only uses a round the
// workflow already joined.
func (s *Service) PluginSendsBack(ctx context.Context, workflow domain.PluginWorkflow, name, prURL string, open bool) (bool, error) {
	return s.holdForPlugin(ctx, workflow, name, prURL, true, open)
}

func (s *Service) holdForPlugin(ctx context.Context, workflow domain.PluginWorkflow, name, prURL string, again, open bool) (bool, error) {
	r := s.rounds
	if r == nil {
		return false, nil
	}
	worker, ok, err := s.store.GetSession(ctx, workflow.SessionID)
	if err != nil || !ok {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		r.mu.Unlock()
		<-ctx.Done()
		r.mu.Lock()
		return false, ctx.Err()
	}
	all, err := r.store.ListReviewRoundsBySession(ctx, workflow.SessionID)
	if err != nil {
		return false, err
	}
	joined := slices.ContainsFunc(all, func(round domain.ReviewRound) bool { return pluginIn(round, workflow.ID) >= 0 })
	if (joined && !again) || (!joined && !open) {
		return joined, nil
	}
	prs, err := s.openPRs(ctx, workflow.SessionID, prURL)
	if err != nil {
		return false, err
	}
	for _, pr := range prs {
		round := s.roundForPlugin(all, worker, pr)
		i := pluginIn(round, workflow.ID)
		if i < 0 {
			round.Plugins = append(round.Plugins, domain.RoundPlugin{WorkflowID: workflow.ID, PluginID: workflow.PluginID, Name: name, Event: workflow.Event})
			i = len(round.Plugins) - 1
		}
		plugin := &round.Plugins[i]
		plugin.TargetSHA, plugin.JoinedAt, plugin.Released = pr.HeadSHA, s.clock(), false
		if err := r.store.SaveReviewRound(ctx, round); err != nil {
			return false, err
		}
	}
	r.wake()
	return len(prs) > 0, nil
}

func pluginIn(round domain.ReviewRound, workflow string) int {
	return slices.IndexFunc(round.Plugins, func(plugin domain.RoundPlugin) bool { return plugin.WorkflowID == workflow })
}

// roundForPlugin returns pr's open round, or a new one. A new round has no
// commit yet while the worker's automatic reviewers have still to join it.
func (s *Service) roundForPlugin(all []domain.ReviewRound, worker domain.SessionRecord, pr domain.PullRequest) domain.ReviewRound {
	target := ""
	if !s.awaitsAutomatic(worker, pr) {
		target = pr.HeadSHA
	}
	for _, round := range all {
		if round.PRURL != pr.URL {
			continue
		}
		if round.Status == domain.ReviewRoundOpen {
			return cloneRound(round)
		}
		if round.TargetSHA == pr.HeadSHA {
			target = pr.HeadSHA
		}
	}
	return domain.ReviewRound{
		ID: uuid.NewString(), SessionID: worker.ID, ProjectID: worker.ProjectID, PRURL: pr.URL,
		TargetSHA: target, Status: domain.ReviewRoundOpen, StartedAt: s.clock(),
	}
}

func (s *Service) openPRs(ctx context.Context, id domain.SessionID, prURL string) ([]domain.PullRequest, error) {
	prs, err := s.store.ListPRsBySession(ctx, id)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(prs), func(pr domain.PullRequest) bool {
		return pr.Merged || pr.Closed || pr.HeadSHA == "" || (prURL != "" && pr.URL != prURL)
	}), nil
}

// ReleasePlugin stops the worker's rounds from waiting for a workflow that
// still goes on.
func (s *Service) ReleasePlugin(ctx context.Context, workflow domain.PluginWorkflow) error {
	r := s.rounds
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return nil
	}
	all, err := r.store.ListReviewRoundsBySession(ctx, workflow.SessionID)
	if err != nil {
		return err
	}
	for _, round := range all {
		i := pluginIn(round, workflow.ID)
		if i < 0 || round.Plugins[i].Released {
			continue
		}
		round.Plugins[i].Released = true
		if err := r.store.SaveReviewRound(ctx, round); err != nil {
			return err
		}
	}
	r.wake()
	return nil
}

// roundsFrozen reports whether Orchestrator is closing. A plugin step then waits
// for its context to end instead of failing, and is done again on the next start.
func (s *Service) roundsFrozen() bool {
	s.rounds.mu.Lock()
	defer s.rounds.mu.Unlock()
	return s.rounds.frozen
}

// WakeRounds makes rounds notice that a plugin workflow ended.
func (s *Service) WakeRounds() {
	if s.rounds != nil {
		s.rounds.wake()
	}
}

// PluginReview has a custom reviewer look at the newest commit of the worker's
// open pull requests and waits for its verdict. A commit it already reviewed is
// not reviewed again. since is when the plugin first asked: a review that failed
// after it is the answer, so a plugin that asks again after a restart does not
// start another one.
func (s *Service) PluginReview(ctx context.Context, id domain.SessionID, reviewer, prURL string, since time.Time) (domain.PluginReviewerFact, error) {
	var result domain.PluginReviewerFact
	if s.rounds == nil {
		return result, errors.Errorf("%w: review rounds are unavailable", ErrInvalid)
	}
	profile, err := s.customReviewer(ctx, id, TriggerRequest{Reviewer: reviewer})
	if err != nil {
		return result, err
	}
	if _, err := s.refreshPRs(ctx, id, prURL); err != nil {
		return result, err
	}
	result.Name, result.Status = profile.Name, domain.RoundReviewerApproved
	requested := map[string]bool{}
	ticker := time.NewTicker(pluginReviewPoll)
	defer ticker.Stop()
	for {
		prs, err := s.openPRs(ctx, id, prURL)
		if err != nil {
			return result, err
		}
		if len(prs) == 0 {
			return result, errors.Errorf("%w: the worker has no open pull request to review", ErrInvalid)
		}
		waiting := false
		var verdicts []domain.ReviewRun
		for _, pr := range prs {
			state, err := s.pluginReviewState(ctx, id, *profile, pr, since)
			switch {
			case err != nil:
				return result, err
			case state.pending:
				waiting = true
			case state.run.ID != "":
				verdicts = append(verdicts, state.run)
			case requested[pr.URL+pr.HeadSHA]:
				return result, errors.Errorf("%w: %s did not start", ErrConflict, profile.Name)
			default:
				requested[pr.URL+pr.HeadSHA] = true
				waiting = true
				trigger, err := s.requestReview(ctx, id, reviewcore.TriggerOptions{
					Harness: profile.Harness, Config: profile.AgentConfig, Profile: profile, Source: domain.ReviewTriggerManual, PRURL: pr.URL,
				})
				if err != nil && s.roundsFrozen() {
					<-ctx.Done()
					return result, ctx.Err()
				}
				if err != nil && !errors.Is(err, ErrReviewAlreadyRunning) {
					return result, err
				}
				if trigger.SkipReason != "" || err != nil {
					delete(requested, pr.URL+pr.HeadSHA)
				}
			}
		}
		if !waiting {
			for _, run := range verdicts {
				if run.Verdict == domain.VerdictChangesRequested {
					result.Status = domain.RoundReviewerChangesRequested
				}
				if result.Body != "" {
					result.Body += "\n\n"
				}
				result.Body += run.Body
			}
			return result, nil
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-ticker.C:
		}
	}
}

type pluginReviewState struct {
	pending bool
	run     domain.ReviewRun
}

// pluginReviewState finds where a custom reviewer stands on pr's newest commit.
func (s *Service) pluginReviewState(ctx context.Context, id domain.SessionID, profile domain.ReviewerProfile, pr domain.PullRequest, since time.Time) (pluginReviewState, error) {
	var state pluginReviewState
	all, err := s.rounds.store.ListReviewRoundsBySession(ctx, id)
	if err != nil {
		return state, err
	}
	runs, err := s.rounds.store.ListReviewRunsBySession(ctx, id)
	if err != nil {
		return state, err
	}
	var last domain.RoundReviewer
	for _, round := range all {
		for _, entry := range round.Reviewers {
			if round.PRURL != pr.URL || entry.ProfileID != profile.ID {
				continue
			}
			last = entry
			state.pending = state.pending || entry.Status.Pending()
		}
	}
	for _, run := range runs {
		if run.PRURL != pr.URL || run.ProfileID != profile.ID || run.TargetSHA != pr.HeadSHA {
			continue
		}
		state.pending = state.pending || run.Status.IsActive()
		if run.Status == domain.ReviewRunCompleted && run.Verdict.Valid() && (state.run.ID == "" || run.CreatedAt.After(state.run.CreatedAt)) {
			state.run = run
		}
	}
	if state.pending || state.run.ID != "" {
		return state, nil
	}
	if last.Status.Missing() && last.TargetSHA == pr.HeadSHA && last.EndedAt != nil && last.EndedAt.After(since) {
		detail := last.Detail
		if detail == "" {
			detail = "its review was " + string(last.Status)
		}
		return state, errors.Errorf("%s gave no review: %s", profile.Name, detail)
	}
	return state, nil
}
