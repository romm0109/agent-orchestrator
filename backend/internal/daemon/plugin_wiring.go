package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

// pluginWorkers gives plugins the user's workers and projects.
type pluginWorkers struct {
	store    *sqlite.Store
	sessions *sessionsvc.Service
	manager  sessionLifecycle
}

func (w pluginWorkers) Send(ctx context.Context, id domain.SessionID, message, deliveryID, plugin string) error {
	err := w.manager.SendAutomationPrompt(ctx, id, message, deliveryID, plugin, "")
	if errors.Is(err, ports.ErrDeliveryUnconfirmed) {
		return nil
	}
	return err
}

func (w pluginWorkers) Sent(ctx context.Context, worker domain.SessionRecord, deliveryID string) (sent, repeatable bool, err error) {
	if domain.NormalizeSessionMode(worker.Mode) == domain.SessionModeChat {
		return false, true, nil
	}
	sent, err = w.store.SemanticDeliveryAccepted(ctx, worker.ID, worker.Metadata.RuntimeLaunchID, deliveryID)
	return sent, false, err
}

func (w pluginWorkers) Start(ctx context.Context, in pluginhost.StartWorkerInput, requestID string) (domain.SessionID, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return "", errors.Errorf("encode plugin worker: %w", err)
	}
	sum := sha256.Sum256(raw)
	session, _, _, err := w.sessions.Spawn(ctx, ports.SpawnConfig{
		ProjectID: in.ProjectID, Kind: domain.KindWorker, Harness: domain.AgentHarness(in.Agent), Prompt: in.Prompt,
		DisplayName: in.Name, DisplayNameExplicit: in.Name != "", CreatedBy: domain.SessionCreatedByAutomation,
		Branch: in.Branch, BaseBranch: in.BaseBranch, AgentConfig: domain.AgentConfig{Model: in.Model, Effort: in.Effort}, EffortOverride: in.Effort != "",
		ClientRequestID: requestID, ClientRequestHash: hex.EncodeToString(sum[:]), Async: true,
	})
	return session.ID, err
}

func (w pluginWorkers) Running(ctx context.Context, requestPrefix string) (int, error) {
	ids, err := w.store.ListSessionsByClientRequestPrefix(ctx, requestPrefix)
	if err != nil {
		return 0, err
	}
	running := 0
	for _, id := range ids {
		session, err := w.sessions.Get(ctx, id)
		if err != nil {
			return 0, err
		}
		if session.Status == domain.StatusWorking || session.WorkerQueue != nil || session.ProvisionState == domain.SessionProvisionProvisioning {
			running++
		}
	}
	return running, nil
}

func (w pluginWorkers) Projects(ctx context.Context) ([]pluginhost.Project, error) {
	projects, err := w.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]pluginhost.Project, 0, len(projects))
	for i := range projects {
		out = append(out, pluginhost.Project{ProjectID: domain.ProjectID(projects[i].ID), Name: projects[i].DisplayName, Path: projects[i].Path})
	}
	return out, nil
}

func (w pluginWorkers) List(ctx context.Context, project domain.ProjectID) ([]pluginhost.Worker, error) {
	active := true
	sessions, err := w.sessions.List(ctx, sessionsvc.ListFilter{ProjectID: project, Active: &active, Kind: domain.KindWorker})
	if err != nil {
		return nil, err
	}
	out := make([]pluginhost.Worker, 0, len(sessions))
	for i := range sessions {
		if s := &sessions[i]; s.Kind == domain.KindWorker && s.RequestedOutput != domain.RequestedOutputRoutine {
			worker, err := w.view(ctx, s)
			if err != nil {
				return nil, err
			}
			out = append(out, worker)
		}
	}
	return out, nil
}

func (w pluginWorkers) Get(ctx context.Context, id domain.SessionID) (pluginhost.Worker, error) {
	session, err := w.sessions.Get(ctx, id)
	if err != nil {
		return pluginhost.Worker{}, err
	}
	return w.view(ctx, &session)
}

func (w pluginWorkers) view(ctx context.Context, s *domain.Session) (pluginhost.Worker, error) {
	out := pluginhost.Worker{
		WorkerID: s.ID, WorkerName: cmp.Or(s.DisplayName, string(s.ID)), ProjectID: s.ProjectID, Status: s.Status, Agent: s.Harness,
		Branch: s.Metadata.Branch, Folder: s.Metadata.WorkspacePath, PRs: []pluginhost.WorkerPR{},
	}
	prs, err := w.store.ListPRsBySession(ctx, s.ID)
	if err != nil || len(prs) == 0 {
		return out, err
	}
	runs, err := w.store.ListReviewRunsBySession(ctx, s.ID)
	if err != nil {
		return out, err
	}
	for i := range prs {
		pr := &prs[i]
		view := pluginhost.WorkerPR{
			PREventPR: pluginhost.PREventPR{URL: pr.URL, Number: pr.Number, Title: pr.Title, Branch: pr.SourceBranch, HeadSHA: pr.HeadSHA},
			State:     "open", CI: cmp.Or(pr.CI, domain.CIUnknown), Reviews: []pluginhost.ReviewEventReview{},
		}
		switch {
		case pr.Merged:
			view.State = "merged"
		case pr.Closed:
			view.State = "closed"
		case pr.Draft:
			view.State = "draft"
		}
		for j := range runs {
			if run := &runs[j]; run.PRURL == pr.URL && run.Status == domain.ReviewRunCompleted {
				view.Reviews = append(view.Reviews, pluginhost.ReviewEventReview{Reviewer: run.ReviewerName, Verdict: string(run.Verdict), Body: run.Body})
			}
		}
		out.PRs = append(out.PRs, view)
	}
	return out, nil
}
