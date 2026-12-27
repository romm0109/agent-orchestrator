package plugin

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// scanEvery is how often plugin events are looked for when nothing changes.
var scanEvery = 5 * time.Second

const (
	scanPause    = 300 * time.Millisecond
	maxSendBacks = 5
)

// flow is an open workflow that a plugin's process is working on. Its fields
// below cancel are guarded by Service.flowMu.
type flow struct {
	workflow domain.PluginWorkflow
	ctx      context.Context
	cancel   context.CancelFunc

	process *pluginhost.Process
	steps   map[string]*stepRun
	// custom holds the steps that run in the plugin's own process.
	custom map[string]bool
	// sendingBack is set once the workflow is about to end by sending the worker
	// back, so the worker starting again does not cancel it.
	sendingBack bool
	quietSince  time.Time
}

// Workflow is a workflow with the name of its plugin.
type Workflow struct {
	domain.PluginWorkflow
	PluginName string
}

// scanWorkflows turns changes into workflows and cancels the ones that no
// longer apply, until ctx ends.
func (s *Service) scanWorkflows(ctx context.Context) {
	for {
		if err := s.scan(ctx); err != nil && ctx.Err() == nil {
			s.deps.Log.Warn("look for plugin events", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			select {
			case <-ctx.Done():
				return
			case <-time.After(scanPause):
			}
		case <-time.After(scanEvery):
		}
	}
}

func (s *Service) scan(ctx context.Context) error {
	s.flowMu.Lock()
	var open []domain.PluginWorkflow
	for _, f := range s.flows {
		if !f.sendingBack {
			open = append(open, f.workflow)
		}
	}
	s.flowMu.Unlock()
	for i := range open {
		if err := s.cancelIfOver(ctx, &open[i]); err != nil {
			return err
		}
	}
	s.mu.Lock()
	var listening []*instance
	for _, inst := range s.running {
		if len(inst.rec.ApprovedUses.Events) > 0 {
			listening = append(listening, inst)
		}
	}
	s.mu.Unlock()
	if len(listening) == 0 {
		return nil
	}
	facts, err := s.deps.Store.PluginFacts(ctx)
	if err != nil {
		return err
	}
	now := occurrences(facts, time.Now())
	for _, inst := range listening {
		if err := s.tellPlugin(ctx, inst, now); err != nil {
			return err
		}
	}
	return nil
}

// tellPlugin starts a workflow for each thing the plugin does not know yet.
func (s *Service) tellPlugin(ctx context.Context, inst *instance, now []occurrence) error {
	inst.tellMu.Lock()
	defer inst.tellMu.Unlock()
	seen, err := s.deps.Store.PluginSeen(ctx, inst.rec.ID)
	if err != nil {
		return err
	}
	if _, ok := seen[seenBaseline]; !ok {
		return s.resetSeen(ctx, inst.rec.ID, now)
	}
	for _, o := range now {
		value, known := seen[o.Subject]
		if known && value == o.Value {
			continue
		}
		s.mu.Lock()
		current, paused := s.running[inst.rec.ID] == inst, inst.state == StatePaused
		s.mu.Unlock()
		if !current {
			return nil
		}
		var workflow *domain.PluginWorkflow
		event := o.event(known)
		if !paused && slices.Contains(inst.rec.ApprovedUses.Events, event) && inst.rec.OnFor(o.project) {
			data, err := marshalEvent(o.data)
			if err != nil {
				return err
			}
			workflow = &domain.PluginWorkflow{
				ID: uuid.NewString(), PluginID: inst.rec.ID, CodeHash: inst.folder.Hash, SessionID: o.SessionID, ProjectID: o.project,
				Event: event, Data: data, TurnAt: o.turn, State: domain.PluginWorkflowOpen, CreatedAt: time.Now().UTC(),
			}
		}
		if err := s.deps.Store.RecordPluginEvent(ctx, inst.rec.ID, o.PluginSeen, workflow); err != nil {
			return err
		}
		if workflow != nil {
			s.dispatch(inst, *workflow)
		}
	}
	return nil
}

func (s *Service) resetSeen(ctx context.Context, id domain.PluginID, now []occurrence) error {
	seen := make([]domain.PluginSeen, 0, 1+len(now))
	seen = append(seen, domain.PluginSeen{Subject: seenBaseline, Value: "yes"})
	for _, o := range now {
		seen = append(seen, o.PluginSeen)
	}
	return s.deps.Store.ResetPluginSeen(ctx, id, seen)
}

// baseline makes a plugin that is being turned on hear only about what happens
// from now on.
func (s *Service) baseline(ctx context.Context, id domain.PluginID) error {
	facts, err := s.deps.Store.PluginFacts(ctx)
	if err != nil {
		return err
	}
	return s.resetSeen(ctx, id, occurrences(facts, time.Now()))
}

// resume continues a plugin's open workflows after its process started.
func (s *Service) resume(ctx context.Context, inst *instance) error {
	open, err := s.deps.Store.ListOpenPluginWorkflows(ctx)
	if err != nil {
		return err
	}
	for i := range open {
		w := &open[i]
		switch {
		case w.PluginID != inst.rec.ID:
		case w.CodeHash != inst.folder.Hash || !inst.rec.OnFor(w.ProjectID):
			s.end(w, domain.PluginWorkflowCancelled, "the plugin changed")
		default:
			s.dispatch(inst, *w)
		}
	}
	return nil
}

// dispatch runs a workflow's function in the plugin's process, from the top. It
// does nothing while the process is not running: resume does it then.
func (s *Service) dispatch(inst *instance, workflow domain.PluginWorkflow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	process := inst.process
	if s.closed || process == nil {
		return
	}
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	f := s.flows[workflow.ID]
	if f == nil {
		f = &flow{workflow: workflow, steps: map[string]*stepRun{}}
		f.ctx, f.cancel = context.WithCancel(s.ctx)
		s.flows[workflow.ID] = f
	}
	if f.process == process {
		return
	}
	f.process, f.custom, f.quietSince = process, map[string]bool{}, time.Now()
	s.done.Go(func() { s.runWorkflow(inst, process, f) })
}

func (s *Service) runWorkflow(inst *instance, process *pluginhost.Process, f *flow) {
	w := &f.workflow
	if err := s.cancelIfOver(f.ctx, w); err != nil {
		inst.log.note("%s for %s: %v", w.Event, w.SessionID, err)
	}
	if f.ctx.Err() != nil {
		return
	}
	if joinsRound(inst, w.Event) {
		if err := s.deps.Rounds.JoinPlugin(f.ctx, *w, inst.folder.Manifest.Name, eventPR(w), false); err != nil && f.ctx.Err() == nil {
			inst.log.note("%s for %s could not join the review round: %v", w.Event, w.SessionID, err)
		}
	}
	var outcome pluginhost.EventOutcome
	err := process.Call(f.ctx, "event", pluginhost.EventCall{Name: w.Event, Event: w.Data, Workflow: w.ID}, &outcome)
	if f.ctx.Err() != nil || errors.Is(err, pluginhost.ErrExited) {
		return
	}
	if err != nil {
		outcome = pluginhost.EventOutcome{Message: err.Error()}
	}
	if outcome.OK {
		s.end(w, domain.PluginWorkflowPassed, "")
		return
	}
	inst.log.note("%s for %s failed: %s", w.Event, w.SessionID, cmp.Or(outcome.Stack, outcome.Message))
	reason := firstLine(errors.New(cmp.Or(outcome.Message, "it failed")))
	if outcome.Step != "" {
		reason = outcome.Step + ": " + reason
	}
	s.end(w, domain.PluginWorkflowFailed, reason)
}

// joinsRound reports whether a plugin's workflows for an event belong to the
// worker's review rounds: it checks the work or sends it back, and the event is
// about work that is ready to be looked at.
func joinsRound(inst *instance, event string) bool {
	switch event {
	case pluginhost.EventWorkerStarted, pluginhost.EventWorkerNeedsInput, pluginhost.EventPRMerged:
		return false
	}
	return slices.ContainsFunc(inst.rec.ApprovedUses.Actions, func(action string) bool {
		return action == pluginhost.ActionRun || action == pluginhost.ActionReview || action == pluginhost.ActionSendBack
	})
}

// eventPR is the pull request a workflow's event is about, or "" for all of the
// worker's.
func eventPR(w *domain.PluginWorkflow) string {
	var event pluginhost.PREvent
	if err := json.Unmarshal(w.Data, &event); err != nil {
		return ""
	}
	return event.PR.URL
}

// end ends an open workflow and tells the user when it failed.
func (s *Service) end(w *domain.PluginWorkflow, state domain.PluginWorkflowState, reason string) {
	if s.finish(w, state, reason) && state == domain.PluginWorkflowFailed {
		s.notifyWorkflow(w, domain.NotificationPluginFailed, "failed:"+strconv.FormatInt(time.Now().UnixNano(), 36), func(plugin, worker string) (string, string) {
			return fmt.Sprintf("%s failed on %s", plugin, worker), reason
		})
	}
}

func (s *Service) finish(w *domain.PluginWorkflow, state domain.PluginWorkflowState, reason string) bool {
	ctx := context.WithoutCancel(s.ctx)
	ended, err := s.deps.Store.EndPluginWorkflow(ctx, w.ID, state, reason, time.Now().UTC())
	if err != nil {
		s.deps.Log.Error("end plugin workflow", "workflow", w.ID, "err", err)
		return false
	}
	s.flowMu.Lock()
	if f := s.flows[w.ID]; f != nil {
		f.cancel()
		delete(s.flows, w.ID)
	}
	s.flowMu.Unlock()
	if ended {
		s.deps.Rounds.WakeRounds()
		s.settleQuestions(ctx, w.SessionID)
	}
	return ended
}

func (s *Service) cancelIfOver(ctx context.Context, w *domain.PluginWorkflow) error {
	reason, err := s.overBecause(ctx, w)
	if err != nil || reason == "" {
		return err
	}
	s.end(w, domain.PluginWorkflowCancelled, reason)
	return nil
}

// overBecause says why an open workflow no longer applies, or "".
func (s *Service) overBecause(ctx context.Context, w *domain.PluginWorkflow) (string, error) {
	session, ok, err := s.deps.Store.GetSession(ctx, w.SessionID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "the worker was deleted", nil
	}
	if w.Event == pluginhost.EventPRMerged {
		return "", nil
	}
	if session.IsTerminated {
		return "the worker was closed", nil
	}
	if w.Event == pluginhost.EventWorkerFinished {
		if session.Activity.State == domain.ActivityActive {
			return "the worker started again", nil
		}
		turns, err := s.deps.Store.ListWorkerTurns(ctx)
		if err != nil {
			return "", err
		}
		if turns[w.SessionID].StartedAt.After(w.TurnAt) {
			return "the worker started again", nil
		}
	}
	prs, err := s.deps.Store.ListPRsBySession(ctx, w.SessionID)
	if err != nil {
		return "", err
	}
	merged := false
	for i := range prs {
		if !prs[i].Merged && !prs[i].Closed {
			return "", nil
		}
		merged = merged || (prs[i].Merged && prs[i].StateChangedAt.After(w.CreatedAt))
	}
	if merged {
		return "the pull request was merged", nil
	}
	return "", nil
}

// cancelPlugin cancels a plugin's open workflows, except the ones that belong
// to the code and projects of keep.
func (s *Service) cancelPlugin(ctx context.Context, id domain.PluginID, keep *instance, reason string) {
	open, err := s.deps.Store.ListOpenPluginWorkflows(ctx)
	if err != nil {
		s.deps.Log.Error("cancel plugin workflows", "plugin", id, "err", err)
		return
	}
	for i := range open {
		w := &open[i]
		if w.PluginID != id || (keep != nil && w.CodeHash == keep.folder.Hash && keep.rec.OnFor(w.ProjectID)) {
			continue
		}
		s.end(w, domain.PluginWorkflowCancelled, reason)
	}
}

// cancelOrphans cancels the open workflows of plugins that are off or gone.
func (s *Service) cancelOrphans(ctx context.Context) error {
	open, err := s.deps.Store.ListOpenPluginWorkflows(ctx)
	if err != nil {
		return err
	}
	for i := range open {
		rec, ok, err := s.deps.Store.GetPlugin(ctx, open[i].PluginID)
		if err != nil {
			return err
		}
		if !ok || !rec.Enabled {
			s.end(&open[i], domain.PluginWorkflowCancelled, "the plugin is off")
		}
	}
	return nil
}

// failPaused fails the open workflows of a plugin that crashed too often and
// tells the user once.
func (s *Service) failPaused(ctx context.Context, inst *instance, reason string) {
	open, err := s.deps.Store.ListOpenPluginWorkflows(ctx)
	if err != nil {
		s.deps.Log.Error("fail plugin workflows", "plugin", inst.rec.ID, "err", err)
	}
	var session domain.SessionID
	for i := range open {
		if w := &open[i]; w.PluginID == inst.rec.ID && s.finish(w, domain.PluginWorkflowFailed, "the plugin "+reason) {
			session = w.SessionID
		}
	}
	if session == "" {
		session = s.latestWorker(ctx, inst.rec)
	}
	s.notify(ctx, session, domain.NotificationPluginFailed, "plugin:"+string(inst.rec.ID)+":paused:"+uuid.NewString(), func(string) (string, string) {
		return inst.folder.Manifest.Name + " was paused", "The plugin " + reason + "\nAfter fixing it, run: ao plugin reload " + string(inst.rec.ID)
	})
}

func (s *Service) latestWorker(ctx context.Context, rec domain.PluginRecord) domain.SessionID {
	facts, err := s.deps.Store.PluginFacts(ctx)
	if err != nil {
		return ""
	}
	var latest domain.PluginWorkerFact
	for i := range facts.Workers {
		if w := facts.Workers[i]; rec.OnFor(w.ProjectID) && !w.Activity.LastActivityAt.Before(latest.Activity.LastActivityAt) {
			latest = w
		}
	}
	return latest.ID
}

func (s *Service) notifyWorkflow(w *domain.PluginWorkflow, kind domain.NotificationType, key string, text func(plugin, worker string) (string, string)) {
	ctx := context.WithoutCancel(s.ctx)
	s.notify(ctx, w.SessionID, kind, domain.PluginWorkflowSourceKey(w.ID, key), func(worker string) (string, string) {
		return text(s.pluginName(w.PluginID), worker)
	})
}

func (s *Service) notify(ctx context.Context, id domain.SessionID, kind domain.NotificationType, sourceKey string, text func(worker string) (string, string)) {
	session, ok, err := s.deps.Store.GetSession(ctx, id)
	if err != nil || !ok {
		s.deps.Log.Warn("plugin notification has no worker", "worker", id, "err", err)
		return
	}
	title, body := text(cmp.Or(session.DisplayName, string(session.ID)))
	if err := s.deps.Notify(ctx, ports.NotificationIntent{
		Type: kind, SessionID: session.ID, ProjectID: session.ProjectID, SessionDisplayName: session.DisplayName,
		SourceKey: sourceKey, Title: title, Body: body,
	}); err != nil {
		s.deps.Log.Warn("plugin notification failed", "worker", id, "err", err)
	}
}

func (s *Service) pluginName(id domain.PluginID) string {
	s.mu.Lock()
	inst := s.running[id]
	s.mu.Unlock()
	if inst != nil {
		return inst.folder.Manifest.Name
	}
	if e, err := s.find(id); err == nil {
		return cmp.Or(e.folder.Manifest.Name, string(id))
	}
	return string(id)
}

// quietFlow returns a workflow of process that ran no step for too long.
func (s *Service) quietFlow(process *pluginhost.Process) (domain.PluginWorkflow, bool) {
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	for _, f := range s.flows {
		if f.process == process && len(f.steps) == 0 && len(f.custom) == 0 && time.Since(f.quietSince) > hangLimit {
			return f.workflow, true
		}
	}
	return domain.PluginWorkflow{}, false
}

// Workflows returns what plugins did for a worker, newest first. Functions that
// passed without a step are left out.
func (s *Service) Workflows(ctx context.Context, session domain.SessionID) ([]Workflow, error) {
	all, err := s.deps.Store.ListPluginWorkflows(ctx, session)
	if err != nil {
		return nil, err
	}
	names := map[domain.PluginID]string{}
	out := []Workflow{}
	for i := range all {
		w := all[i]
		if len(w.Steps) == 0 && w.State != domain.PluginWorkflowFailed {
			continue
		}
		if _, ok := names[w.PluginID]; !ok {
			names[w.PluginID] = s.pluginName(w.PluginID)
		}
		out = append(out, Workflow{PluginWorkflow: w, PluginName: names[w.PluginID]})
	}
	return out, nil
}

func (s *Service) workflow(ctx context.Context, id string) (domain.PluginWorkflow, error) {
	w, ok, err := s.deps.Store.GetPluginWorkflow(ctx, id)
	if err != nil {
		return w, err
	}
	if !ok {
		return w, apierr.NotFound("PLUGIN_WORKFLOW_NOT_FOUND", "There is no such workflow")
	}
	return w, nil
}

// Retry runs a failed workflow again. Its finished steps are kept.
func (s *Service) Retry(ctx context.Context, id string) error {
	w, err := s.workflow(ctx, id)
	if err != nil {
		return err
	}
	if w.State != domain.PluginWorkflowFailed {
		return apierr.Conflict("PLUGIN_WORKFLOW_NOT_FAILED", "Only a failed workflow can be retried", nil)
	}
	s.mu.Lock()
	inst := s.running[w.PluginID]
	usable := inst != nil && inst.state != StatePaused && inst.rec.OnFor(w.ProjectID) && slices.Contains(inst.rec.ApprovedUses.Events, w.Event)
	s.mu.Unlock()
	if !usable {
		return apierr.Conflict("PLUGIN_NOT_RUNNING", "The plugin is not running for this project. Turn it on or reload it first.", nil)
	}
	over, err := s.overBecause(ctx, &w)
	if err != nil {
		return err
	}
	if over != "" {
		return apierr.Conflict("PLUGIN_WORKFLOW_OVER", "This can't be retried: "+over, nil)
	}
	hash := inst.folder.Hash
	reopened, err := s.deps.Store.ReopenPluginWorkflow(ctx, id, hash, hash != w.CodeHash, time.Now().UTC())
	if err != nil {
		return err
	}
	if !reopened {
		return apierr.Conflict("PLUGIN_WORKFLOW_NOT_FAILED", "Only a failed workflow can be retried", nil)
	}
	if w, err = s.workflow(ctx, id); err != nil {
		return err
	}
	if joinsRound(inst, w.Event) {
		if err := s.deps.Rounds.JoinPlugin(ctx, w, inst.folder.Manifest.Name, eventPR(&w), true); err != nil {
			inst.log.note("%s for %s could not join the review round: %v", w.Event, w.SessionID, err)
		}
	}
	s.dispatch(inst, w)
	return nil
}

// Answer answers a question a workflow is waiting on.
func (s *Service) Answer(ctx context.Context, id, step, answer string) error {
	w, err := s.workflow(ctx, id)
	if err != nil {
		return err
	}
	saved, ok, err := s.deps.Store.GetPluginStep(ctx, id, step)
	if err != nil {
		return err
	}
	if !ok || w.State != domain.PluginWorkflowOpen || saved.State != domain.PluginStepWaiting {
		return apierr.Conflict("PLUGIN_QUESTION_CLOSED", "This question is no longer waiting for an answer", nil)
	}
	in, err := pluginhost.ReadAsk(saved.Input)
	if err != nil {
		return err
	}
	if !slices.Contains(in.Options, answer) {
		return apierr.Invalid("PLUGIN_ANSWER_INVALID", "Choose one of: "+strings.Join(in.Options, ", "), nil)
	}
	saved.State, saved.EndedAt = domain.PluginStepDone, time.Now().UTC()
	if saved.Result, err = marshalEvent(answer); err != nil {
		return err
	}
	ended, err := s.deps.Store.EndPluginStep(ctx, saved)
	if err != nil {
		return err
	}
	if !ended {
		return apierr.Conflict("PLUGIN_QUESTION_CLOSED", "This question is no longer waiting for an answer", nil)
	}
	s.flowMu.Lock()
	if f := s.flows[id]; f != nil && f.steps[step] != nil {
		f.steps[step].answered(saved.Result)
	}
	s.flowMu.Unlock()
	s.settleQuestions(ctx, w.SessionID)
	return nil
}

// settleQuestions closes a worker's question notifications once no question is
// left.
func (s *Service) settleQuestions(ctx context.Context, session domain.SessionID) {
	all, err := s.deps.Store.ListPluginWorkflows(ctx, session)
	if err != nil {
		s.deps.Log.Warn("read plugin questions", "worker", session, "err", err)
		return
	}
	for i := range all {
		if all[i].State == domain.PluginWorkflowOpen && slices.ContainsFunc(all[i].Steps, func(step domain.PluginStep) bool { return step.State == domain.PluginStepWaiting }) {
			return
		}
	}
	if err := s.deps.ResolveNotification(ctx, ports.NotificationResolution{Type: domain.NotificationPluginQuestion, SessionID: session, ResolvedAt: time.Now().UTC()}); err != nil {
		s.deps.Log.Warn("close plugin question notification", "worker", session, "err", err)
	}
}
