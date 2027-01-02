package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	pluginsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/plugin"
)

const (
	defaultPluginLogLines = 200
	maxPluginLogLines     = 20000
)

// PluginService manages user-written plugins.
type PluginService interface {
	List(ctx context.Context) ([]pluginsvc.Plugin, error)
	Get(ctx context.Context, id domain.PluginID) (pluginsvc.Plugin, error)
	Runtime(ctx context.Context) (pluginsvc.Runtime, error)
	Check(ctx context.Context, path string) (pluginhost.Manifest, []pluginhost.Problem, error)
	Add(ctx context.Context, path string, asker domain.SessionID) (pluginsvc.Plugin, error)
	TurnOn(ctx context.Context, id domain.PluginID, approval pluginsvc.Approval) (pluginsvc.Plugin, error)
	AskToTurnOn(ctx context.Context, id domain.PluginID, asker domain.SessionID) (pluginsvc.Plugin, error)
	TurnOff(ctx context.Context, id domain.PluginID) (pluginsvc.Plugin, error)
	TurnOffAll(ctx context.Context) error
	Reload(ctx context.Context, id domain.PluginID) (pluginsvc.Plugin, error)
	Remove(ctx context.Context, id domain.PluginID) error
	Logs(ctx context.Context, id domain.PluginID, lines int) (string, error)
	Workflows(ctx context.Context, session domain.SessionID) ([]pluginsvc.Workflow, error)
	Retry(ctx context.Context, workflow string) error
	Answer(ctx context.Context, workflow, step, answer string) error
	PluginUIService
}

// PluginsController serves plugins to this computer and to the devices paired
// with it: pairedOnly refuses these routes to every other remote caller.
type PluginsController struct {
	Svc PluginService
}

// Register adds the plugin routes.
func (c *PluginsController) Register(r chi.Router) {
	r.Get("/plugins", c.with(c.list))
	r.Post("/plugins", c.with(c.add))
	r.Post("/plugins/check", c.with(c.check))
	r.Get("/plugins/runtime", c.with(c.runtime))
	r.Post("/plugins/off", c.with(c.userOnly(c.offAll)))
	r.Get("/plugins/workflows", c.with(c.workflows))
	r.Post("/plugins/workflows/{workflowId}/retry", c.with(c.userOnly(c.retryWorkflow)))
	r.Post("/plugins/workflows/{workflowId}/answer", c.with(c.userOnly(c.answerWorkflow)))
	r.Get("/plugins/{pluginId}", c.with(c.get))
	r.Delete("/plugins/{pluginId}", c.with(c.userOnly(c.remove)))
	r.Post("/plugins/{pluginId}/on", c.with(c.on))
	r.Post("/plugins/{pluginId}/off", c.with(c.userOnly(c.off)))
	r.Post("/plugins/{pluginId}/reload", c.with(c.reload))
	r.Get("/plugins/{pluginId}/logs", c.with(c.logs))
	c.registerUI(r)
}

func (c *PluginsController) with(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c.Svc == nil {
			apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
			return
		}
		next(w, r)
	}
}

func (c *PluginsController) userOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if caller.From(r.Context()) != "" {
			envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "PLUGIN_USER_ONLY",
				"Only the user can do this with a plugin. Ask them to do it in PullCrew or in their own terminal.", nil)
			return
		}
		next(w, r)
	}
}

func pluginIDParam(r *http.Request) domain.PluginID {
	return domain.PluginID(chi.URLParam(r, "pluginId"))
}

func (c *PluginsController) list(w http.ResponseWriter, r *http.Request) {
	plugins, err := c.Svc.List(r.Context())
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	out := PluginsResponse{Plugins: make([]PluginView, 0, len(plugins))}
	for i := range plugins {
		out.Plugins = append(out.Plugins, pluginView(&plugins[i]))
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func writePlugin(w http.ResponseWriter, r *http.Request, plugin *pluginsvc.Plugin, err error) {
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, pluginView(plugin))
}

func (c *PluginsController) get(w http.ResponseWriter, r *http.Request) {
	plugin, err := c.Svc.Get(r.Context(), pluginIDParam(r))
	writePlugin(w, r, &plugin, err)
}

func (c *PluginsController) add(w http.ResponseWriter, r *http.Request) {
	var req PluginPathRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	plugin, err := c.Svc.Add(r.Context(), req.Path, domain.SessionID(caller.From(r.Context())))
	writePlugin(w, r, &plugin, err)
}

func (c *PluginsController) check(w http.ResponseWriter, r *http.Request) {
	var req PluginPathRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	manifest, problems, err := c.Svc.Check(r.Context(), req.Path)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	out := PluginCheckResponse{ID: string(manifest.ID), Problems: make([]PluginProblem, 0, len(problems))}
	for _, problem := range problems {
		out.Problems = append(out.Problems, PluginProblem(problem))
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *PluginsController) runtime(w http.ResponseWriter, r *http.Request) {
	runtime, err := c.Svc.Runtime(r.Context())
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, PluginRuntimeResponse{Node: runtime.Node, HostDir: runtime.HostDir})
}

func (c *PluginsController) on(w http.ResponseWriter, r *http.Request) {
	if asker := caller.From(r.Context()); asker != "" {
		plugin, err := c.Svc.AskToTurnOn(r.Context(), pluginIDParam(r), domain.SessionID(asker))
		if err != nil {
			envelope.WriteError(w, r, err)
			return
		}
		view := pluginView(&plugin)
		view.Asked = plugin.State != pluginsvc.StateOn && plugin.State != pluginsvc.StateStarting
		envelope.WriteJSON(w, http.StatusOK, view)
		return
	}
	var req PluginTurnOnRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	plugin, err := c.Svc.TurnOn(r.Context(), pluginIDParam(r), pluginsvc.Approval{
		Hash: req.Hash, AllProjects: req.AllProjects, ProjectIDs: req.ProjectIDs, ReloadOnSave: req.ReloadOnSave,
	})
	writePlugin(w, r, &plugin, err)
}

func (c *PluginsController) off(w http.ResponseWriter, r *http.Request) {
	plugin, err := c.Svc.TurnOff(r.Context(), pluginIDParam(r))
	writePlugin(w, r, &plugin, err)
}

func (c *PluginsController) offAll(w http.ResponseWriter, r *http.Request) {
	if err := c.Svc.TurnOffAll(r.Context()); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *PluginsController) reload(w http.ResponseWriter, r *http.Request) {
	plugin, err := c.Svc.Reload(r.Context(), pluginIDParam(r))
	writePlugin(w, r, &plugin, err)
}

func (c *PluginsController) remove(w http.ResponseWriter, r *http.Request) {
	if err := c.Svc.Remove(r.Context(), pluginIDParam(r)); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *PluginsController) logs(w http.ResponseWriter, r *http.Request) {
	lines := defaultPluginLogLines
	if raw := r.URL.Query().Get("lines"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxPluginLogLines {
			envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_LINES", "lines must be a number from 1 to 20000", nil)
			return
		}
		lines = n
	}
	text, err := c.Svc.Logs(r.Context(), pluginIDParam(r), lines)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, PluginLogsResponse{Text: text})
}

func pluginView(p *pluginsvc.Plugin) PluginView {
	m, rec := p.Manifest, p.Record
	return PluginView{
		ID: string(rec.ID), Name: m.Name, Description: m.Description, Version: m.Version, State: string(p.State), Reason: p.Reason,
		Enabled: rec.Enabled, Uses: pluginUses(m.Uses), ApprovedUses: pluginUses(rec.ApprovedUses),
		AllProjects: rec.AllProjects, ProjectIDs: append([]domain.ProjectID{}, rec.ProjectIDs...), ReloadOnSave: rec.ReloadOnSave,
		Screen: m.Screen != "", Hash: p.Hash, Path: p.Path,
	}
}

func pluginUses(uses domain.PluginUses) PluginUses {
	return PluginUses{
		Events: append([]string{}, uses.Events...), Actions: append([]string{}, uses.Actions...), UI: append([]string{}, uses.UI...),
	}
}

func (c *PluginsController) workflows(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("sessionId")
	if session == "" {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "SESSION_ID_REQUIRED", "sessionId is required", nil)
		return
	}
	workflows, err := c.Svc.Workflows(r.Context(), domain.SessionID(session))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	out := PluginWorkflowsResponse{Workflows: make([]PluginWorkflowView, 0, len(workflows))}
	for i := range workflows {
		out.Workflows = append(out.Workflows, pluginWorkflowView(&workflows[i]))
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *PluginsController) retryWorkflow(w http.ResponseWriter, r *http.Request) {
	if err := c.Svc.Retry(r.Context(), chi.URLParam(r, "workflowId")); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *PluginsController) answerWorkflow(w http.ResponseWriter, r *http.Request) {
	var req PluginAnswerRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	if err := c.Svc.Answer(r.Context(), chi.URLParam(r, "workflowId"), req.Step, req.Answer); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pluginWorkflowView(w *pluginsvc.Workflow) PluginWorkflowView {
	view := PluginWorkflowView{
		ID: w.ID, PluginID: string(w.PluginID), PluginName: w.PluginName, Event: w.Event, State: string(w.State), Reason: w.Reason,
		CreatedAt: w.CreatedAt, EndedAt: timePtr(w.EndedAt), Steps: make([]PluginStepView, 0, len(w.Steps)),
	}
	for i := range w.Steps {
		view.Steps = append(view.Steps, pluginStepView(&w.Steps[i]))
	}
	return view
}

func pluginStepView(step *domain.PluginStep) PluginStepView {
	view := PluginStepView{
		Name: step.Name, Kind: step.Kind, State: string(step.State), Error: step.Error, StartedAt: step.StartedAt, EndedAt: timePtr(step.EndedAt),
	}
	switch step.Kind {
	case pluginhost.ActionRun:
		if in, err := pluginhost.ReadRun(step.Input); err == nil {
			view.Command = in.Command
		}
		var result pluginhost.RunResult
		if step.State == domain.PluginStepDone && json.Unmarshal(step.Result, &result) == nil {
			view.Output, view.ExitCode, view.CommandFailed = result.Output, result.ExitCode, !result.OK
		}
	case pluginhost.ActionReview:
		if in, err := pluginhost.ReadReview(step.Input); err == nil {
			view.Reviewer = in.Reviewer
		}
		var result pluginhost.ReviewResult
		if step.State == domain.PluginStepDone && json.Unmarshal(step.Result, &result) == nil {
			view.Verdict, view.Review = result.Verdict, result.Body
		}
	case pluginhost.ActionAsk:
		if in, err := pluginhost.ReadAsk(step.Input); err == nil {
			view.Question, view.Options = in.Question, in.Options
		}
		_ = json.Unmarshal(step.Result, &view.Answer)
	case pluginhost.ActionSendBack, pluginhost.ActionMessage:
		var in struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(step.Input, &in)
		view.Message = in.Message
	}
	return view
}
