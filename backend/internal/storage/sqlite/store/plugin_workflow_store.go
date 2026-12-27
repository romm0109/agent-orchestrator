package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

const endedWorkerFacts = 24 * time.Hour

// PluginFacts reads the workers, pull requests and reviews that plugin events
// come from. A worker that was closed keeps its pull requests in for a day, so
// a merge that closed it is still seen.
func (s *Store) PluginFacts(ctx context.Context) (domain.PluginFacts, error) {
	var facts domain.PluginFacts
	workers, err := s.qr.ListPluginWorkerFacts(ctx)
	if err != nil {
		return facts, errors.Errorf("list plugin worker facts: %w", err)
	}
	for _, r := range workers {
		facts.Workers = append(facts.Workers, domain.PluginWorkerFact{
			ID: r.ID, ProjectID: projectIDValue(r.ProjectID), Name: cmp.Or(r.DisplayName, string(r.ID)),
			Activity: domain.Activity{State: r.ActivityState, LastActivityAt: r.ActivityLastAt},
			Turn:     domain.WorkerTurn{SessionID: r.ID, StartedAt: timeFromNull(r.TurnStartedAt), EndedAt: timeFromNull(r.TurnEndedAt)},
		})
	}
	prs, err := s.qr.ListPluginPRFacts(ctx, time.Now().UTC().Add(-endedWorkerFacts))
	if err != nil {
		return facts, errors.Errorf("list plugin pr facts: %w", err)
	}
	reviewers, err := s.qr.ListPluginReviewFacts(ctx)
	if err != nil {
		return facts, errors.Errorf("list plugin review facts: %w", err)
	}
	reviews := map[string]*domain.PluginReviewFact{}
	for _, r := range reviewers {
		if reviews[r.PRURL] == nil {
			reviews[r.PRURL] = &domain.PluginReviewFact{RoundID: r.ID}
		}
		reviews[r.PRURL].Reviewers = append(reviews[r.PRURL].Reviewers, domain.PluginReviewerFact{Name: r.Name, Status: r.Status, Body: r.Body})
	}
	for i := range prs {
		r := &prs[i]
		facts.PRs = append(facts.PRs, domain.PluginPRFact{
			URL: r.URL, Number: int(r.Number), Title: r.Title, Branch: r.SourceBranch, HeadSHA: r.HeadSha, CI: r.CIState,
			Merged: r.IsMerged != 0, Closed: r.IsClosed != 0, SessionID: r.SessionID, ProjectID: projectIDValue(r.ProjectID),
			Name: cmp.Or(r.DisplayName, string(r.SessionID)), Review: reviews[r.URL],
		})
	}
	return facts, nil
}

// PluginSeen returns what a plugin was already told about, by subject.
func (s *Store) PluginSeen(ctx context.Context, id domain.PluginID) (map[string]string, error) {
	rows, err := s.qr.ListPluginSeen(ctx, string(id))
	if err != nil {
		return nil, errors.Errorf("list plugin seen: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Subject] = r.Value
	}
	return out, nil
}

// ResetPluginSeen replaces everything a plugin was told about.
func (s *Store) ResetPluginSeen(ctx context.Context, id domain.PluginID, seen []domain.PluginSeen) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "reset plugin seen", func(q *gen.Queries) error {
		if err := q.DeletePluginSeen(ctx, string(id)); err != nil {
			return err
		}
		for _, one := range seen {
			if err := q.PutPluginSeen(ctx, pluginSeenParams(id, one)); err != nil {
				return err
			}
		}
		return nil
	})
}

func pluginSeenParams(id domain.PluginID, seen domain.PluginSeen) gen.PutPluginSeenParams {
	params := gen.PutPluginSeenParams{PluginID: string(id), Subject: seen.Subject, Value: seen.Value}
	if seen.SessionID != "" {
		params.SessionID = &seen.SessionID
	}
	return params
}

// RecordPluginEvent saves in one step that a plugin was told about something
// and the workflow that starts because of it. workflow is nil when nothing starts.
func (s *Store) RecordPluginEvent(ctx context.Context, id domain.PluginID, seen domain.PluginSeen, workflow *domain.PluginWorkflow) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "record plugin event", func(q *gen.Queries) error {
		if err := q.PutPluginSeen(ctx, pluginSeenParams(id, seen)); err != nil || workflow == nil {
			return err
		}
		if err := q.InsertPluginWorkflow(ctx, gen.InsertPluginWorkflowParams{
			ID: workflow.ID, PluginID: string(id), CodeHash: workflow.CodeHash, SessionID: workflow.SessionID, ProjectID: workflow.ProjectID,
			Event: workflow.Event, Data: string(workflow.Data), TurnAt: nullTime(workflow.TurnAt), CreatedAt: workflow.CreatedAt,
		}); err != nil {
			return err
		}
		return q.PrunePluginWorkflows(ctx, gen.PrunePluginWorkflowsParams{PluginID: string(id), SessionID: workflow.SessionID})
	})
}

// GetPluginWorkflow returns a workflow without its steps.
func (s *Store) GetPluginWorkflow(ctx context.Context, id string) (domain.PluginWorkflow, bool, error) {
	row, err := s.qr.GetPluginWorkflow(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PluginWorkflow{}, false, nil
	}
	if err != nil {
		return domain.PluginWorkflow{}, false, errors.Errorf("get plugin workflow: %w", err)
	}
	return pluginWorkflowFromRow(&row), true, nil
}

// ListOpenPluginWorkflows returns every workflow that has not ended, oldest
// first and without steps.
func (s *Store) ListOpenPluginWorkflows(ctx context.Context) ([]domain.PluginWorkflow, error) {
	rows, err := s.qr.ListOpenPluginWorkflows(ctx)
	if err != nil {
		return nil, errors.Errorf("list open plugin workflows: %w", err)
	}
	out := make([]domain.PluginWorkflow, 0, len(rows))
	for i := range rows {
		out = append(out, pluginWorkflowFromRow(&rows[i]))
	}
	return out, nil
}

// ListPluginWorkflows returns a worker's workflows with their steps, newest first.
func (s *Store) ListPluginWorkflows(ctx context.Context, session domain.SessionID) ([]domain.PluginWorkflow, error) {
	rows, err := s.qr.ListPluginWorkflowsBySession(ctx, session)
	if err != nil {
		return nil, errors.Errorf("list plugin workflows: %w", err)
	}
	steps, err := s.qr.ListPluginStepsBySession(ctx, session)
	if err != nil {
		return nil, errors.Errorf("list plugin workflow steps: %w", err)
	}
	byWorkflow := map[string][]domain.PluginStep{}
	for i := range steps {
		step := pluginStepFromRow(&steps[i])
		byWorkflow[step.WorkflowID] = append(byWorkflow[step.WorkflowID], step)
	}
	out := make([]domain.PluginWorkflow, 0, len(rows))
	for i := range rows {
		workflow := pluginWorkflowFromRow(&rows[i])
		workflow.Steps = byWorkflow[workflow.ID]
		out = append(out, workflow)
	}
	return out, nil
}

// EndPluginWorkflow ends an open workflow and stops its unfinished steps. It
// returns false when the workflow had already ended.
func (s *Store) EndPluginWorkflow(ctx context.Context, id string, state domain.PluginWorkflowState, reason string, at time.Time) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ended := false
	err := s.inTx(ctx, "end plugin workflow", func(q *gen.Queries) error {
		n, err := q.EndPluginWorkflow(ctx, gen.EndPluginWorkflowParams{State: string(state), Reason: reason, EndedAt: nullTime(at), ID: id})
		if err != nil || n == 0 {
			return err
		}
		ended = true
		return q.StopPluginSteps(ctx, gen.StopPluginStepsParams{EndedAt: nullTime(at), WorkflowID: id})
	})
	return ended && err == nil, err
}

// ReopenPluginWorkflow opens a failed workflow again and forgets the steps that
// did not finish. One that was cut off while reaching somebody counts as running,
// so it is not simply done again. With new code it also forgets finished steps, except the ones
// that reached somebody.
func (s *Store) ReopenPluginWorkflow(ctx context.Context, id, codeHash string, newCode bool, at time.Time) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	reopened := false
	err := s.inTx(ctx, "reopen plugin workflow", func(q *gen.Queries) error {
		n, err := q.ReopenPluginWorkflow(ctx, gen.ReopenPluginWorkflowParams{CodeHash: codeHash, RetriedAt: nullTime(at), ID: id})
		if err != nil || n == 0 {
			return err
		}
		reopened = true
		if newCode {
			if err := q.DeleteRepeatablePluginSteps(ctx, id); err != nil {
				return err
			}
		}
		if err := q.DeleteUnfinishedPluginSteps(ctx, id); err != nil {
			return err
		}
		return q.ResumeStoppedPluginSteps(ctx, id)
	})
	return reopened && err == nil, err
}

// GetPluginStep returns one step of a workflow.
func (s *Store) GetPluginStep(ctx context.Context, workflow, name string) (domain.PluginStep, bool, error) {
	row, err := s.qr.GetPluginStep(ctx, gen.GetPluginStepParams{WorkflowID: workflow, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PluginStep{}, false, nil
	}
	if err != nil {
		return domain.PluginStep{}, false, errors.Errorf("get plugin step: %w", err)
	}
	return pluginStepFromRow(&row), true, nil
}

// StartPluginStep saves that a step of an open workflow is running or waiting.
func (s *Store) StartPluginStep(ctx context.Context, step domain.PluginStep) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.StartPluginStep(ctx, gen.StartPluginStepParams{
		WorkflowID: step.WorkflowID, Name: step.Name, Kind: step.Kind, State: string(step.State), Input: jsonText(step.Input), StartedAt: step.StartedAt,
	}); err != nil {
		return errors.Errorf("start plugin step: %w", err)
	}
	return nil
}

// EndPluginStep saves how a running or waiting step ended. It returns false
// when the step had already ended.
func (s *Store) EndPluginStep(ctx context.Context, step domain.PluginStep) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.EndPluginStep(ctx, gen.EndPluginStepParams{
		State: string(step.State), Result: jsonText(step.Result), Error: step.Error, EndedAt: nullTime(step.EndedAt),
		WorkflowID: step.WorkflowID, Name: step.Name,
	})
	if err != nil {
		return false, errors.Errorf("end plugin step: %w", err)
	}
	return n > 0, nil
}

// CountPluginSendBacks counts how often in a row a plugin's earlier workflows
// for the same event sent the worker back, since a time.
func (s *Store) CountPluginSendBacks(ctx context.Context, workflow domain.PluginWorkflow, since time.Time) (int, error) {
	rows, err := s.qr.ListPluginSendBacks(ctx, gen.ListPluginSendBacksParams{
		PluginID: string(workflow.PluginID), SessionID: workflow.SessionID, Event: workflow.Event, ExceptID: workflow.ID,
	})
	if err != nil {
		return 0, errors.Errorf("count plugin send-backs: %w", err)
	}
	n := 0
	for _, r := range rows {
		if domain.PluginWorkflowState(r.State) != domain.PluginWorkflowSentBack || !timeFromNull(r.EndedAt).After(since) {
			break
		}
		n++
		if r.RetriedAt.Valid {
			break
		}
	}
	return n, nil
}

func jsonText(value json.RawMessage) string {
	if len(value) == 0 {
		return "null"
	}
	return string(value)
}

func pluginWorkflowFromRow(row *gen.PluginWorkflow) domain.PluginWorkflow {
	return domain.PluginWorkflow{
		ID: row.ID, PluginID: domain.PluginID(row.PluginID), CodeHash: row.CodeHash, SessionID: row.SessionID, ProjectID: row.ProjectID,
		Event: row.Event, Data: json.RawMessage(row.Data), TurnAt: timeFromNull(row.TurnAt), State: domain.PluginWorkflowState(row.State),
		Reason: row.Reason, CreatedAt: row.CreatedAt, RetriedAt: timeFromNull(row.RetriedAt), EndedAt: timeFromNull(row.EndedAt),
	}
}

func pluginStepFromRow(row *gen.PluginWorkflowStep) domain.PluginStep {
	return domain.PluginStep{
		WorkflowID: row.WorkflowID, Name: row.Name, Kind: row.Kind, State: domain.PluginStepState(row.State),
		Input: json.RawMessage(row.Input), Result: json.RawMessage(row.Result), Error: row.Error,
		StartedAt: row.StartedAt, EndedAt: timeFromNull(row.EndedAt),
	}
}
