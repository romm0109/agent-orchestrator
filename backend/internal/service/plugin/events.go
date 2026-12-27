package plugin

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/autoreview"
	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
)

// finishedAfter is how long a worker is idle before it counts as finished.
var finishedAfter = autoreview.DefaultIdleThreshold

// seenBaseline marks that a plugin was told where things stood when it was
// turned on.
const seenBaseline = "baseline"

// occurrence is the current value of something plugins hear about. A plugin
// that knows another value, or none, gets an event.
type occurrence struct {
	domain.PluginSeen
	// first is the event when the plugin knows no value yet, and changed when it
	// knows another one. Either can be "", which only remembers the value.
	first, changed string
	project        domain.ProjectID
	turn           time.Time
	data           any
}

func (o occurrence) event(known bool) string {
	if known {
		return o.changed
	}
	return o.first
}

// Observe looks for plugin events after the daemon changed something.
func (s *Service) Observe(cdc.Event) {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func occurrences(facts domain.PluginFacts, now time.Time) []occurrence {
	var out []occurrence
	for i := range facts.Workers {
		w := &facts.Workers[i]
		data := pluginhost.WorkerEvent{WorkerID: w.ID, WorkerName: w.Name, ProjectID: w.ProjectID}
		add := func(subject, value, first, changed string) *occurrence {
			out = append(out, occurrence{
				PluginSeen: domain.PluginSeen{Subject: subject + ":" + string(w.ID), Value: value, SessionID: w.ID},
				first:      first, changed: changed, project: w.ProjectID, data: data,
			})
			return &out[len(out)-1]
		}
		add("started", "yes", pluginhost.EventWorkerStarted, "")
		if w.Activity.State.NeedsInput() {
			add("needsInput", "yes", pluginhost.EventWorkerNeedsInput, pluginhost.EventWorkerNeedsInput)
		} else {
			add("needsInput", "no", "", "")
		}
		if w.Activity.State == domain.ActivityIdle && !w.Turn.EndedAt.IsZero() && now.Sub(w.Activity.LastActivityAt) >= finishedAfter {
			finished := pluginhost.EventWorkerFinished
			add("finished", w.Turn.StartedAt.UTC().Format(time.RFC3339Nano), finished, finished).turn = w.Turn.StartedAt
		}
	}
	for i := range facts.PRs {
		pr := &facts.PRs[i]
		data := pluginhost.PREvent{
			WorkerEvent: pluginhost.WorkerEvent{WorkerID: pr.SessionID, WorkerName: pr.Name, ProjectID: pr.ProjectID},
			PR:          pluginhost.PREventPR{URL: pr.URL, Number: pr.Number, Title: pr.Title, Branch: pr.Branch, HeadSHA: pr.HeadSHA},
		}
		add := func(subject, value, first, changed string, data any) {
			out = append(out, occurrence{
				PluginSeen: domain.PluginSeen{Subject: subject + ":" + pr.URL, Value: value, SessionID: pr.SessionID},
				first:      first, changed: changed, project: pr.ProjectID, data: data,
			})
		}
		if pr.Merged {
			add("merged", "yes", pluginhost.EventPRMerged, "", data)
			continue
		}
		if pr.Closed || pr.HeadSHA == "" {
			continue
		}
		add("pr", pr.HeadSHA, pluginhost.EventPROpened, pluginhost.EventPRUpdated, data)
		switch pr.CI {
		case domain.CIPassing:
			add("ci", pr.HeadSHA+" passed", pluginhost.EventCIPassed, pluginhost.EventCIPassed, data)
		case domain.CIFailing:
			add("ci", pr.HeadSHA+" failed", pluginhost.EventCIFailed, pluginhost.EventCIFailed, data)
		case domain.CIPending:
			add("ci", pr.HeadSHA+" running", "", "", data)
		}
		if review := pr.Review; review != nil {
			add("review", review.RoundID, pluginhost.EventReviewFinished, pluginhost.EventReviewFinished, pluginhost.ReviewEvent{
				PREvent: data, Review: roundOutcome(review.Reviewers),
			})
		}
	}
	return out
}

// roundOutcome sums up a review round: it asks for changes when one reviewer
// does, and otherwise failed when a review is missing.
func roundOutcome(reviewers []domain.PluginReviewerFact) pluginhost.ReviewEventReview {
	out := pluginhost.ReviewEventReview{Verdict: string(domain.VerdictApproved)}
	var bodies []string
	for _, reviewer := range reviewers {
		verdict := string(reviewer.Status)
		switch reviewer.Status {
		case domain.RoundReviewerApproved:
		case domain.RoundReviewerChangesRequested:
			out.Verdict = verdict
		default:
			verdict = "failed"
			if out.Verdict == string(domain.VerdictApproved) {
				out.Verdict = verdict
			}
		}
		out.Reviews = append(out.Reviews, pluginhost.ReviewEventReview{Reviewer: reviewer.Name, Verdict: verdict, Body: reviewer.Body})
		if reviewer.Body != "" {
			bodies = append(bodies, reviewer.Body)
		}
	}
	out.Body = strings.Join(bodies, "\n\n")
	return out
}

func marshalEvent(data any) (json.RawMessage, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, errors.Errorf("encode plugin event: %w", err)
	}
	return raw, nil
}
