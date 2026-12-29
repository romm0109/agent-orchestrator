package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// While any of a worker's review rounds is open, its PR feedback waits. When
// the last one ends, everything that still applies goes out as one batch
// together with the reviewers' findings. The waiting batch is stored, because
// the observer does not report an unchanged PR again after a restart.

// reviewRoundStore is optional on the lifecycle store, like reviewNoticeStore.
type reviewRoundStore interface {
	ListUndeliveredReviewRounds(ctx context.Context) ([]domain.ReviewRound, error)
	MarkReviewRoundDelivered(ctx context.Context, id string, at time.Time) error
	GetReviewRun(ctx context.Context, id string) (domain.ReviewRun, bool, error)
	ListHeldFeedback(ctx context.Context, id domain.SessionID) ([]domain.HeldNudge, error)
	SaveHeldFeedback(ctx context.Context, id domain.SessionID, items []domain.HeldNudge, at time.Time) error
	MarkReviewRunNoticeSent(ctx context.Context, id string) (bool, error)
}

// DeliverRoundFeedback sends what id's ended rounds held back.
func (m *Manager) DeliverRoundFeedback(ctx context.Context, id domain.SessionID) error {
	return m.flushFeedback(ctx, id)
}

// undeliveredRounds returns id's rounds that still owe it feedback, and whether
// one of them is open.
func (m *Manager) undeliveredRounds(ctx context.Context, id domain.SessionID) (rounds []domain.ReviewRound, open bool, err error) {
	store, ok := m.store.(reviewRoundStore)
	if !ok {
		return nil, false, nil
	}
	all, err := store.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, round := range all {
		if round.SessionID == id {
			rounds = append(rounds, round)
			open = open || round.Status == domain.ReviewRoundOpen
		}
	}
	return rounds, open, nil
}

// prepareRoundBatch holds rec's batch while a round is open, and otherwise
// completes it with the findings of its ended rounds. Caller holds the flush
// lock.
func (m *Manager) prepareRoundBatch(ctx context.Context, rec domain.SessionRecord) (ended []domain.ReviewRound, held bool, err error) {
	rounds, open, err := m.undeliveredRounds(ctx, rec.ID)
	store, ok := m.store.(reviewRoundStore)
	if err != nil || len(rounds) == 0 || !ok {
		return nil, false, err
	}
	if err := m.restoreHeldBatch(ctx, store, rec.ID); err != nil {
		return nil, false, err
	}
	if open || rec.Activity.State.NeedsInput() || rec.Activity.State == domain.ActivityExited {
		return nil, true, m.saveHeldBatch(ctx, store, rec.ID)
	}
	if err := m.dropStaleHeld(ctx, rec.ID); err != nil {
		return nil, false, err
	}
	if rounds, err = m.withoutStuckReviews(ctx, rec, rounds); err != nil {
		return nil, false, err
	}
	sentBack := map[string]bool{}
	for _, round := range rounds {
		if err := m.addFindings(ctx, store, rec, round); err != nil {
			return nil, false, err
		}
		if err := m.addSendBacks(ctx, rec, round, sentBack); err != nil {
			return nil, false, err
		}
	}
	return rounds, false, nil
}

// finishRounds records rounds as delivered once id's batch is empty, and keeps
// what is left of it stored otherwise.
func (m *Manager) finishRounds(ctx context.Context, id domain.SessionID, rounds []domain.ReviewRound) error {
	store, ok := m.store.(reviewRoundStore)
	if len(rounds) == 0 || !ok {
		return nil
	}
	if err := m.saveHeldBatch(ctx, store, id); err != nil || len(m.heldBatch(id)) > 0 {
		return err
	}
	m.batch.mu.Lock()
	delete(m.batch.restored, id)
	m.batch.mu.Unlock()
	if err := m.countLocalFixes(ctx, id, rounds); err != nil {
		return err
	}
	for _, round := range rounds {
		if err := store.MarkReviewRoundDelivered(ctx, round.ID, m.clock()); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) restoreHeldBatch(ctx context.Context, store reviewRoundStore, id domain.SessionID) error {
	m.batch.mu.Lock()
	restored := m.batch.restored[id]
	m.batch.mu.Unlock()
	if restored {
		return nil
	}
	items, err := store.ListHeldFeedback(ctx, id)
	if err != nil {
		return err
	}
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	if m.batch.restored == nil {
		m.batch.restored = map[domain.SessionID]bool{}
	}
	m.batch.restored[id] = true
	if len(items) == 0 {
		return nil
	}
	sb := m.sessionBatchLocked(id)
	current := map[string]bool{}
	for _, pr := range sb.prs {
		current[pr.url] = true
	}
	for _, item := range items {
		if current[item.PRURL] {
			continue
		}
		pr := sb.pr(item.PRURL, item.PRIdent)
		pr.nudges = append(pr.nudges, pendingNudge{
			key: item.Key, sig: item.Signature, msg: item.Text, maxAttempts: item.MaxAttempts, urgent: item.Urgent, threadID: item.ThreadID,
			fb: feedbackFacts{kind: item.Kind, eventAt: item.EventAt, observedAt: item.ObservedAt, trigger: item.Trigger},
		})
	}
	return nil
}

// saveHeldBatch stores id's batch without the findings, which are read again
// from their runs.
func (m *Manager) saveHeldBatch(ctx context.Context, store reviewRoundStore, id domain.SessionID) error {
	items := slices.DeleteFunc(m.heldBatch(id), func(item domain.HeldNudge) bool { return strings.HasPrefix(item.Key, "finding:") })
	return store.SaveHeldFeedback(ctx, id, items, m.clock())
}

// closeRounds records a closed worker's rounds as done: nothing is sent to it.
func (m *Manager) closeRounds(ctx context.Context, id domain.SessionID) error {
	rounds, _, err := m.undeliveredRounds(ctx, id)
	if err != nil {
		return err
	}
	return m.finishRounds(ctx, id, rounds)
}

func (m *Manager) heldBatch(id domain.SessionID) []domain.HeldNudge {
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	sb := m.batch.sessions[id]
	if sb == nil {
		return nil
	}
	var items []domain.HeldNudge
	for _, pr := range sb.prs {
		for _, n := range pr.nudges {
			items = append(items, domain.HeldNudge{
				PRURL: pr.url, PRIdent: pr.ident, Key: n.key, Signature: n.sig, Text: n.msg, MaxAttempts: n.maxAttempts,
				Urgent: n.urgent, ThreadID: n.threadID, Kind: n.fb.kind, EventAt: n.fb.eventAt, ObservedAt: n.fb.observedAt, Trigger: n.fb.trigger,
			})
		}
	}
	return items
}

// dropStaleHeld rechecks id's batch against the stored PR facts: it may have
// waited for a long review.
func (m *Manager) dropStaleHeld(ctx context.Context, id domain.SessionID) error {
	stale := map[string]bool{}
	for _, item := range m.heldBatch(id) {
		pr, found, err := m.store.GetPR(ctx, item.PRURL)
		if err != nil {
			return err
		}
		if found && (pr.Merged || pr.Closed) {
			stale[item.Key] = true
			continue
		}
		drop, _, err := m.nudgeStale(ctx, id, item.Key)
		if err != nil {
			return err
		}
		stale[item.Key] = drop
	}
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	sb := m.batch.sessions[id]
	if sb == nil {
		return nil
	}
	for i := range sb.prs {
		sb.prs[i].nudges = slices.DeleteFunc(sb.prs[i].nudges, func(n pendingNudge) bool { return stale[n.key] })
	}
	sb.prs = slices.DeleteFunc(sb.prs, func(pr prBatch) bool { return len(pr.nudges) == 0 })
	return nil
}

// addFindings puts the changes a round's reviewers asked for into rec's batch,
// and labels their inline comments that are about an older commit.
func (m *Manager) addFindings(ctx context.Context, store reviewRoundStore, rec domain.SessionRecord, round domain.ReviewRound) error {
	pr, found, err := m.reviewTarget(ctx, round)
	if err != nil || !found || pr.Merged || pr.Closed {
		return err
	}
	comments, err := m.store.ListPRComments(ctx, round.PRURL)
	if err != nil {
		return err
	}
	ident := prIdent(pr)
	format := formatFindingMessage
	if domain.IsLocalReview(round.PRURL) {
		format = formatLocalFindingMessage
	}
	for _, reviewer := range round.Reviewers {
		if reviewer.RunID == "" {
			continue
		}
		run, ok, err := store.GetReviewRun(ctx, reviewer.RunID)
		if err != nil {
			return err
		}
		if !ok || run.Status != domain.ReviewRunCompleted {
			continue
		}
		if run.TargetSHA != pr.HeadSHA {
			m.labelOldComments(rec.ID, round.PRURL, run, comments)
		}
		if run.Verdict != domain.VerdictChangesRequested {
			continue
		}
		if run.RequesterSessionID == rec.ID {
			if _, err := store.MarkReviewRunNoticeSent(ctx, run.ID); err != nil {
				return err
			}
		}
		if findingResolved(run, comments) {
			continue
		}
		m.addToBatch(rec.ID, round.PRURL, ident, pendingNudge{
			key: "finding:" + round.PRURL + ":" + run.ID, sig: "finding", maxAttempts: reviewMaxNudge,
			msg: format(run, pr),
		})
	}
	return nil
}

// addSendBacks puts what a round's plugins send rec back with into its batch,
// once for a workflow that joined the rounds of several PRs. Unlike a reviewer's
// findings it goes out with auto-inject off: sending back is all it is for.
func (m *Manager) addSendBacks(ctx context.Context, rec domain.SessionRecord, round domain.ReviewRound, added map[string]bool) error {
	pr, found, err := m.reviewTarget(ctx, round)
	if err != nil || !found || pr.Merged || pr.Closed {
		return err
	}
	for _, plugin := range round.Plugins {
		if plugin.Released || plugin.Status != domain.RoundPluginChangesRequested || added[plugin.WorkflowID] {
			continue
		}
		added[plugin.WorkflowID] = true
		m.addToBatch(rec.ID, round.PRURL, prIdent(pr), pendingNudge{
			key: plugin.NudgeKey(round.PRURL), sig: "plugin", maxAttempts: reviewMaxNudge,
			msg: fmt.Sprintf("%s sent your work back.\n\n%s", domain.SanitizeControlChars(plugin.Name), strings.TrimSpace(domain.SanitizeControlChars(plugin.Message))),
		})
	}
	return nil
}

func prIdent(pr domain.PullRequest) string {
	if pr.Provider == domain.LocalReviewProvider {
		return "your changes"
	}
	if pr.Number > 0 {
		return fmt.Sprintf("PR #%d", pr.Number)
	}
	return "your PR"
}

// findingResolved reports whether every inline comment the review left was
// resolved, so nothing it asked for is still open.
func findingResolved(run domain.ReviewRun, comments []domain.PullRequestComment) bool {
	if run.GithubReviewID == "" {
		return false
	}
	found := false
	for _, comment := range comments {
		if comment.ReviewID != run.GithubReviewID {
			continue
		}
		if !comment.Resolved {
			return false
		}
		found = true
	}
	return found
}

func formatFindingMessage(run domain.ReviewRun, pr domain.PullRequest) string {
	name := domain.SanitizeControlChars(run.ReviewerName)
	if name == "" {
		name = "PullCrew's reviewer"
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "%s requested changes on your PR.\nPR: %s\nReviewed commit: %s", name, domain.SanitizeControlChars(run.PRURL), domain.SanitizeControlChars(run.TargetSHA))
	if run.TargetSHA != pr.HeadSHA {
		msg.WriteString(" (older than the newest commit, so check that it still applies)")
	}
	if ref, err := domain.ParseChangeRequestURL(firstSCMNonEmpty(pr.HTMLURL, pr.URL)); err == nil && ref.Provider == "github" && run.GithubReviewID != "" {
		fmt.Fprintf(&msg, "\nReview: %s#pullrequestreview-%s", ref.URL, domain.SanitizeControlChars(run.GithubReviewID))
	}
	fmt.Fprintf(&msg, "\n\n%s\n\nFix what it asks for and push. Inline comments, if any, are sent separately.", strings.TrimSpace(domain.SanitizeControlChars(run.Body)))
	return msg.String()
}

func (m *Manager) labelOldComments(id domain.SessionID, prURL string, run domain.ReviewRun, comments []domain.PullRequestComment) {
	if run.GithubReviewID == "" {
		return
	}
	keys := map[string]bool{}
	for _, comment := range comments {
		if comment.ReviewID == run.GithubReviewID {
			keys[commentNudgeKey(prURL, ports.PRCommentObservation{ID: comment.ID, ThreadID: comment.ThreadID})] = true
		}
	}
	label := "This comment is about an older commit, " + shortCommit(run.TargetSHA) + ".\n"
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	sb := m.batch.sessions[id]
	if sb == nil {
		return
	}
	for i := range sb.prs {
		for j, n := range sb.prs[i].nudges {
			if keys[n.key] && !strings.HasPrefix(n.msg, label) {
				sb.prs[i].nudges[j].msg = label + n.msg
			}
		}
	}
}

func shortCommit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func (m *Manager) sessionBatchLocked(id domain.SessionID) *sessionBatch {
	if m.batch.sessions == nil {
		m.batch.sessions = map[domain.SessionID]*sessionBatch{}
	}
	if m.batch.sessions[id] == nil {
		m.batch.sessions[id] = &sessionBatch{}
	}
	return m.batch.sessions[id]
}

func (sb *sessionBatch) pr(url, ident string) *prBatch {
	i := slices.IndexFunc(sb.prs, func(pr prBatch) bool { return pr.url == url })
	if i < 0 {
		sb.prs = append(sb.prs, prBatch{url: url, ident: ident})
		i = len(sb.prs) - 1
	}
	return &sb.prs[i]
}

// addToBatch adds n unless id's batch already has it.
func (m *Manager) addToBatch(id domain.SessionID, prURL, ident string, n pendingNudge) {
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	pr := m.sessionBatchLocked(id).pr(prURL, ident)
	if !slices.ContainsFunc(pr.nudges, func(other pendingNudge) bool { return other.key == n.key }) {
		pr.nudges = append(pr.nudges, n)
	}
}

func (m *Manager) inBatch(id domain.SessionID, key string) bool {
	m.batch.mu.Lock()
	defer m.batch.mu.Unlock()
	sb := m.batch.sessions[id]
	return sb != nil && slices.ContainsFunc(sb.prs, func(pr prBatch) bool {
		return slices.ContainsFunc(pr.nudges, func(n pendingNudge) bool { return n.key == key })
	})
}

// holdsQueued reports whether a nudge Chat queued before a round opened must
// go back to the batch, so it does not go out with the user's next message.
func (m *Manager) holdsQueued(ctx context.Context, id domain.SessionID, key, kind string) (bool, error) {
	if m.guard == nil || (kind == "comment" && !m.inBatch(id, key)) {
		return false, nil
	}
	_, open, err := m.undeliveredRounds(ctx, id)
	return open, err
}

// takeBackQueued returns a nudge Chat dropped for an open round to id's batch.
func (m *Manager) takeBackQueued(ctx context.Context, id domain.SessionID, target nudgeTarget, key, text string) error {
	_, open, err := m.undeliveredRounds(ctx, id)
	store, ok := m.store.(reviewRoundStore)
	if err != nil || !open || !ok {
		return err
	}
	if stale, _, err := m.nudgeStale(ctx, id, key); err != nil || stale {
		return err
	}
	pr, found, err := m.store.GetPR(ctx, target.prURL)
	if err != nil {
		return err
	}
	if target.kind == "comment" {
		m.react.mu.Lock()
		defer m.react.mu.Unlock()
		m.react.attempts[key]++
		return m.persistPRSignaturesLocked(ctx, target.prURL)
	}
	if _, _, err := m.nudgeDue(ctx, target.prURL, key, "", 0); err != nil {
		return err
	}
	m.react.mu.Lock()
	sig := m.react.seen[key]
	m.react.mu.Unlock()
	if !found || sig == "" {
		return nil
	}
	m.addToBatch(id, target.prURL, prIdent(pr), pendingNudge{key: key, sig: sig, msg: strings.TrimPrefix(text, conflictFirst+"\n\n"), urgent: target.kind == "merge-conflict"})
	return errors.Join(m.restoreHeldBatch(ctx, store, id), m.saveHeldBatch(ctx, store, id))
}

// nudgeRank orders one PR's items: what blocks the rest goes first, and what
// people wrote goes last.
func nudgeRank(n pendingNudge) int {
	switch {
	case n.urgent:
		return 0
	case strings.HasPrefix(n.key, "ci:"):
		return 1
	case strings.HasPrefix(n.key, "finding:"), strings.HasPrefix(n.key, "plugin:"):
		return 2
	default:
		return 3
	}
}
