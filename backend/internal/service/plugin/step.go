package plugin

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const sendTimeout = 20 * time.Second

var errWorkflowEnded = &pluginhost.CallError{Code: "WORKFLOW_ENDED", Message: "this workflow has ended"}

// stepRun is a step that is happening now. A plugin that restarted meanwhile
// waits for it instead of starting it again. result and err are set before done
// is closed.
type stepRun struct {
	done   chan struct{}
	answer chan json.RawMessage
	result json.RawMessage
	err    error
}

func (r *stepRun) answered(result json.RawMessage) {
	select {
	case r.answer <- result:
	default:
	}
}

// openStep finds the workflow a step belongs to and starts or joins its run.
func (s *Service) openStep(caller *instance, call pluginhost.StepCall) (f *flow, run *stepRun, started bool, err error) {
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	f = s.flows[call.Workflow]
	if f == nil || f.workflow.PluginID != caller.rec.ID || f.ctx.Err() != nil || f.sendingBack && f.steps[call.Name] == nil {
		return nil, nil, false, errWorkflowEnded
	}
	if run := f.steps[call.Name]; run != nil {
		return f, run, false, nil
	}
	run = &stepRun{done: make(chan struct{}), answer: make(chan json.RawMessage, 1)}
	f.steps[call.Name] = run
	return f, run, true, nil
}

// actionStep does an action as a step of a workflow and returns its result, or
// the saved one when it already happened.
func (s *Service) actionStep(ctx context.Context, caller *instance, call pluginhost.StepCall) (any, error) {
	if err := pluginhost.Allowed(caller.rec.ApprovedUses, call.Action); err != nil {
		return nil, err
	}
	spec, ok := pluginhost.Action(call.Action)
	if !ok {
		return nil, unknownAction(call.Action)
	}
	if err := spec.Validate(call.Input); err != nil {
		return nil, err
	}
	f, run, started, err := s.openStep(caller, call)
	if err != nil {
		return nil, err
	}
	if started {
		s.done.Go(func() {
			run.result, run.err = s.runStep(caller, f, run, call)
			s.flowMu.Lock()
			delete(f.steps, call.Name)
			f.quietSince = time.Now()
			s.flowMu.Unlock()
			close(run.done)
		})
	}
	select {
	case <-run.done:
		return run.result, run.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// savedStep returns a step's saved row, and its outcome when it already ended.
func (s *Service) savedStep(ctx context.Context, call pluginhost.StepCall, kind string) (saved domain.PluginStep, found, ended bool, err error) {
	saved, found, err = s.deps.Store.GetPluginStep(ctx, call.Workflow, call.Name)
	if err != nil || !found {
		return saved, found, false, err
	}
	if saved.Kind != kind {
		return saved, true, false, &pluginhost.CallError{Code: "STEP_CHANGED", Message: fmt.Sprintf("the step %q was %s before and is %s now", call.Name, saved.Kind, kind)}
	}
	switch saved.State {
	case domain.PluginStepDone:
		return saved, true, true, nil
	case domain.PluginStepFailed:
		return saved, true, true, &pluginhost.CallError{Code: "STEP_FAILED", Message: saved.Error}
	default:
		return saved, true, false, nil
	}
}

func (s *Service) runStep(caller *instance, f *flow, run *stepRun, call pluginhost.StepCall) (json.RawMessage, error) {
	ctx, w := f.ctx, &f.workflow
	saved, resumed, ended, err := s.savedStep(ctx, call, call.Action)
	if err != nil {
		return nil, err
	}
	if ended {
		if call.Action == pluginhost.ActionSendBack {
			s.end(w, domain.PluginWorkflowSentBack, "")
		}
		return saved.Result, nil
	}
	if err := s.cancelIfOver(ctx, w); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, errWorkflowEnded
	}
	if call.Action == pluginhost.ActionSendBack {
		if err := s.checkSendBacks(ctx, w); err != nil {
			return nil, err
		}
		s.flowMu.Lock()
		f.sendingBack = true
		s.flowMu.Unlock()
	}
	step := domain.PluginStep{
		WorkflowID: w.ID, Name: call.Name, Kind: call.Action, State: domain.PluginStepRunning, Input: call.Input, StartedAt: time.Now().UTC(),
	}
	if call.Action == pluginhost.ActionAsk {
		step.State = domain.PluginStepWaiting
	}
	if saved.State != domain.PluginStepWaiting {
		if err := s.deps.Store.StartPluginStep(ctx, step); err != nil {
			return nil, err
		}
	}
	since := step.StartedAt
	if resumed {
		since = saved.StartedAt
	}
	result, err := s.act(ctx, caller, f, run, call, resumed, since)
	cutOff := ctx.Err() != nil && (err != nil || !reachesSomebody(call.Action))
	if cutOff {
		return nil, errWorkflowEnded
	}
	if call.Action == pluginhost.ActionAsk && err == nil {
		return result, nil
	}
	step.State, step.Result, step.EndedAt = domain.PluginStepDone, result, time.Now().UTC()
	if err != nil {
		step.State, step.Error = domain.PluginStepFailed, err.Error()
	}
	if _, saveErr := s.deps.Store.EndPluginStep(context.WithoutCancel(ctx), step); saveErr != nil {
		return nil, saveErr
	}
	if call.Action == pluginhost.ActionSendBack {
		if err == nil {
			s.end(w, domain.PluginWorkflowSentBack, "")
			return result, nil
		}
		s.flowMu.Lock()
		f.sendingBack = false
		s.flowMu.Unlock()
	}
	return result, err
}

// reachesSomebody says whether an action does something that must not happen twice.
func reachesSomebody(action string) bool {
	return action != pluginhost.ActionRun && action != pluginhost.ActionReview && action != pluginhost.ActionAsk
}

// checkSendBacks stops a workflow that sent its worker back too often in a row.
func (s *Service) checkSendBacks(ctx context.Context, w *domain.PluginWorkflow) error {
	since := w.RetriedAt
	session, ok, err := s.deps.Store.GetSession(ctx, w.SessionID)
	if err != nil {
		return err
	}
	if ok && session.Metadata.LatestUserPromptAt.After(since) {
		since = session.Metadata.LatestUserPromptAt
	}
	n, err := s.deps.Store.CountPluginSendBacks(ctx, *w, since)
	if err != nil || n < maxSendBacks {
		return err
	}
	s.end(w, domain.PluginWorkflowFailed, fmt.Sprintf("it sent the worker back %d times in a row, so it stopped", maxSendBacks))
	return errWorkflowEnded
}

func (s *Service) act(ctx context.Context, caller *instance, f *flow, run *stepRun, call pluginhost.StepCall, resumed bool, since time.Time) (json.RawMessage, error) {
	w := &f.workflow
	switch call.Action {
	case pluginhost.ActionRun:
		in, err := pluginhost.ReadRun(call.Input)
		if err != nil {
			return nil, err
		}
		result, err := s.runCommand(ctx, w.SessionID, in)
		if err != nil {
			return nil, err
		}
		return marshalEvent(result)
	case pluginhost.ActionReview:
		in, err := pluginhost.ReadReview(call.Input)
		if err != nil {
			return nil, err
		}
		review, err := s.deps.Rounds.PluginReview(ctx, w.SessionID, in.Reviewer, eventPR(w), since)
		if err != nil {
			return nil, err
		}
		return marshalEvent(pluginhost.ReviewResult{Verdict: string(review.Status), Body: review.Body})
	case pluginhost.ActionAsk:
		in, err := pluginhost.ReadAsk(call.Input)
		if err != nil {
			return nil, err
		}
		if err := s.deps.Rounds.ReleasePlugin(ctx, *w); err != nil {
			return nil, err
		}
		s.notifyWorkflow(w, domain.NotificationPluginQuestion, "ask:"+shortHash(call.Name), func(plugin, worker string) (string, string) {
			return in.Question, plugin + " asks about " + worker
		})
		select {
		case answer := <-run.answer:
			return answer, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case pluginhost.ActionSendBack:
		in, err := pluginhost.ReadSendBack(call.Input)
		if err != nil {
			return nil, err
		}
		if joinsRound(caller, w.Event) {
			joined, err := s.deps.Rounds.PluginSendsBack(ctx, *w, caller.folder.Manifest.Name, eventPR(w), !resumed)
			if err != nil || joined {
				return nil, err
			}
		}
		return nil, s.send(ctx, caller, w.SessionID, in.Message, deliveryID(w.ID, call.Name), resumed)
	default:
		return s.actOnce(ctx, caller, call.Action, call.Input, deliveryID(w.ID, call.Name), resumed)
	}
}

func shortHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

func deliveryID(workflow, step string) string { return "plugin:" + workflow + ":" + shortHash(step) }

// actOnce does an action that exists in and outside workflows. The id is the
// same when a cut-off step is done again.
func (s *Service) actOnce(ctx context.Context, caller *instance, action string, input json.RawMessage, id string, resumed bool) (json.RawMessage, error) {
	switch action {
	case pluginhost.ActionMessage:
		in, err := pluginhost.ReadMessage(input)
		if err != nil {
			return nil, err
		}
		return nil, s.send(ctx, caller, in.WorkerID, in.Message, id, resumed)
	case pluginhost.ActionStartWorker:
		in, err := pluginhost.ReadStartWorker(input)
		if err != nil {
			return nil, err
		}
		if !caller.rec.OnFor(in.ProjectID) {
			return nil, &pluginhost.CallError{Code: "PROJECT_NOT_FOUND", Message: fmt.Sprintf("this plugin is not on for a project %q", in.ProjectID)}
		}
		worker, err := s.startWorker(context.WithoutCancel(ctx), caller, in, id, resumed)
		if err != nil {
			return nil, err
		}
		return marshalEvent(pluginhost.StartWorkerResult{WorkerID: worker})
	case pluginhost.ActionNotify:
		in, err := pluginhost.ReadNotify(input)
		if err != nil {
			return nil, err
		}
		session, err := s.workerOf(ctx, caller, in.WorkerID)
		if err != nil {
			return nil, err
		}
		return nil, s.deps.Notify(ctx, ports.NotificationIntent{
			Type: domain.NotificationOrchestratorMessage, SessionID: session.ID, ProjectID: session.ProjectID, SessionDisplayName: session.DisplayName,
			SourceKey: id + ":notify", Title: in.Title, Body: in.Body,
		})
	default:
		return nil, unknownAction(action)
	}
}

// maxUnasked is how many workers a plugin can have working at once that no
// click of the user started.
const maxUnasked = 3

func (s *Service) startWorker(ctx context.Context, caller *instance, in pluginhost.StartWorkerInput, id string, resumed bool) (domain.SessionID, error) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	prefix := "plugin-worker:" + string(caller.rec.ID) + ":"
	if !resumed && !s.takeClick(caller) {
		running, err := s.deps.Workers.Running(ctx, prefix)
		if err != nil {
			return "", err
		}
		if running >= maxUnasked {
			return "", &pluginhost.CallError{Code: "TOO_MANY_WORKERS", Message: fmt.Sprintf("%d workers this plugin started are still working; start the next one when one is done, or from the user's click", running)}
		}
	}
	return s.deps.Workers.Start(ctx, in, prefix+id)
}

func (s *Service) takeClick(caller *instance) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if caller.clicks == 0 {
		return false
	}
	caller.clicks--
	return true
}

func unknownAction(name string) error {
	return &pluginhost.CallError{Code: "UNKNOWN_ACTION", Message: fmt.Sprintf("this version of PullCrew has no action %q", name)}
}

func (s *Service) workerOf(ctx context.Context, caller *instance, id domain.SessionID) (domain.SessionRecord, error) {
	session, ok, err := s.deps.Store.GetSession(ctx, id)
	if err != nil {
		return session, err
	}
	if !ok || !caller.rec.OnFor(session.ProjectID) {
		return session, &pluginhost.CallError{Code: "WORKER_NOT_FOUND", Message: fmt.Sprintf("there is no worker %q in this plugin's projects", id)}
	}
	return session, nil
}

// send messages a worker at most once. It finishes even when the workflow ends
// or Orchestrator quits meanwhile.
func (s *Service) send(ctx context.Context, caller *instance, id domain.SessionID, message, delivery string, resumed bool) error {
	session, err := s.workerOf(ctx, caller, id)
	if err != nil {
		return err
	}
	if session.IsTerminated {
		return &pluginhost.CallError{Code: "WORKER_CLOSED", Message: "the worker is closed"}
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	if resumed {
		sent, safe, err := s.deps.Workers.Sent(sendCtx, session, delivery)
		if err != nil {
			return err
		}
		if sent {
			return nil
		}
		if !safe {
			return &pluginhost.CallError{Code: "MESSAGE_UNCERTAIN", Message: "PullCrew closed while it was sending this message, so it may not have arrived. It was not sent again"}
		}
	}
	return s.deps.Workers.Send(sendCtx, id, message, delivery, cmp.Or(caller.folder.Manifest.Name, string(caller.rec.ID)))
}

// beginStep starts a step that runs the plugin's own code.
func (s *Service) beginStep(caller *instance, call pluginhost.StepCall) (any, error) {
	f, run, started, err := s.openStep(caller, call)
	if err != nil {
		return nil, err
	}
	if !started {
		return nil, &pluginhost.CallError{Code: "STEP_RUNNING", Message: fmt.Sprintf("the step %q is already running", call.Name)}
	}
	defer func() {
		s.flowMu.Lock()
		delete(f.steps, call.Name)
		f.quietSince = time.Now()
		s.flowMu.Unlock()
		close(run.done)
	}()
	saved, _, ended, err := s.savedStep(f.ctx, call, pluginhost.StepCustom)
	if err != nil {
		return nil, err
	}
	if ended {
		return pluginhost.StepBegun{Done: true, Result: saved.Result}, nil
	}
	if err := s.cancelIfOver(f.ctx, &f.workflow); err != nil {
		return nil, err
	}
	if f.ctx.Err() != nil {
		return nil, errWorkflowEnded
	}
	if err := s.deps.Store.StartPluginStep(f.ctx, domain.PluginStep{
		WorkflowID: call.Workflow, Name: call.Name, Kind: pluginhost.StepCustom, State: domain.PluginStepRunning, StartedAt: time.Now().UTC(),
	}); err != nil {
		return nil, err
	}
	s.flowMu.Lock()
	f.custom[call.Name] = true
	s.flowMu.Unlock()
	return pluginhost.StepBegun{}, nil
}

// endStep saves the result of a step that ran the plugin's own code.
func (s *Service) endStep(caller *instance, call pluginhost.StepCall) (any, error) {
	s.flowMu.Lock()
	f := s.flows[call.Workflow]
	if f == nil || f.workflow.PluginID != caller.rec.ID || !f.custom[call.Name] {
		s.flowMu.Unlock()
		return nil, errWorkflowEnded
	}
	delete(f.custom, call.Name)
	f.quietSince = time.Now()
	s.flowMu.Unlock()
	step := domain.PluginStep{WorkflowID: call.Workflow, Name: call.Name, State: domain.PluginStepDone, Result: call.Result, EndedAt: time.Now().UTC()}
	if call.Error != "" {
		step.State, step.Result, step.Error = domain.PluginStepFailed, nil, call.Error
	}
	ended, err := s.deps.Store.EndPluginStep(context.WithoutCancel(f.ctx), step)
	if err != nil {
		return nil, err
	}
	if !ended {
		return nil, errWorkflowEnded
	}
	return nil, nil
}

// handle answers everything a plugin's process asks for.
func (s *Service) handle(ctx context.Context, caller *instance, method string, params json.RawMessage) (any, error) {
	switch method {
	case "action":
		var call pluginhost.ActionCall
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, errors.Errorf("read action: %w", err)
		}
		if err := pluginhost.Allowed(caller.rec.ApprovedUses, call.Name); err != nil {
			return nil, err
		}
		if spec, ok := pluginhost.Action(call.Name); !ok || spec.StepOnly {
			return nil, unknownAction(call.Name)
		}
		return s.actOnce(ctx, caller, call.Name, call.Input, "plugin:"+uuid.NewString(), false)
	case "step", "step.begin", "step.end":
		call, err := pluginhost.ReadStep(params)
		if err != nil {
			return nil, err
		}
		switch method {
		case "step":
			return s.actionStep(ctx, caller, call)
		case "step.begin":
			return s.beginStep(caller, call)
		default:
			return s.endStep(caller, call)
		}
	case "read":
		var call pluginhost.ReadCall
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, errors.Errorf("read plugin question: %w", err)
		}
		return s.read(ctx, caller, call)
	default:
		return pluginhost.HandleStorage(ctx, storage{s.deps.Store, caller.rec.ID}, method, params)
	}
}

func (s *Service) read(ctx context.Context, caller *instance, call pluginhost.ReadCall) (any, error) {
	switch call.What {
	case "projects":
		all, err := s.deps.Workers.Projects(ctx)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(all, func(p pluginhost.Project) bool { return !caller.rec.OnFor(p.ProjectID) }), nil
	case "workers":
		all, err := s.deps.Workers.List(ctx, call.ProjectID)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(all, func(w pluginhost.Worker) bool { return !caller.rec.OnFor(w.ProjectID) }), nil
	case "worker":
		if _, err := s.workerOf(ctx, caller, call.WorkerID); err != nil {
			return nil, err
		}
		return s.deps.Workers.Get(ctx, call.WorkerID)
	default:
		return nil, &pluginhost.CallError{Code: "UNKNOWN_METHOD", Message: "unknown method read " + call.What}
	}
}
