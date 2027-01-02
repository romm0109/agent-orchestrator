package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/renderpage"
	pluginsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/plugin"
)

const maxPluginRenders = 1000

// PluginUIService draws what plugins add to the desktop app.
type PluginUIService interface {
	ListUI() []pluginsvc.UI
	RenderUI(ctx context.Context, id domain.PluginID, requests []pluginhost.UIRequest) ([]pluginhost.UIResult, error)
	ActUI(ctx context.Context, id domain.PluginID, action pluginhost.UIAction) (bool, error)
	UIPage(ctx context.Context, id domain.PluginID, page string) (string, error)
	ScreenFile(id domain.PluginID, hash, name string) (data []byte, contentType string, err error)
}

func (c *PluginsController) registerUI(r chi.Router) {
	r.Get("/plugins/ui", c.with(c.listUI))
	r.Post("/plugins/{pluginId}/ui/render", c.with(c.renderUI))
	r.Post("/plugins/{pluginId}/ui/act", c.with(c.actUI))
	r.Get("/plugins/{pluginId}/ui/pages/{pageId}", c.with(c.uiPage))
	r.Get("/plugins/{pluginId}/screen/{hash}/*", c.with(c.screenFile))
}

func (c *PluginsController) listUI(w http.ResponseWriter, _ *http.Request) {
	out := PluginUIsResponse{Plugins: []PluginUIView{}}
	for _, ui := range c.Svc.ListUI() {
		view := PluginUIView{
			ID: string(ui.ID), Name: ui.Name, AllProjects: ui.Record.AllProjects,
			ProjectIDs: append([]domain.ProjectID{}, ui.Record.ProjectIDs...), Parts: append([]domain.PluginUIPart{}, ui.Parts...),
		}
		if ui.Screen != "" {
			view.Screen = &PluginScreenView{File: ui.Screen, Hash: ui.Hash, Uses: append([]string{}, ui.Record.ApprovedUses.UI...), StartsWorkers: slices.Contains(ui.Record.ApprovedUses.Actions, pluginhost.ActionStartWorker)}
		}
		out.Plugins = append(out.Plugins, view)
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *PluginsController) renderUI(w http.ResponseWriter, r *http.Request) {
	var req PluginUIRenderRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	if len(req.Requests) > maxPluginRenders {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "TOO_MANY_PARTS", "at most 1000 parts can be drawn at once", nil)
		return
	}
	requests := make([]pluginhost.UIRequest, len(req.Requests))
	for i, request := range req.Requests {
		requests[i] = pluginhost.UIRequest(request)
	}
	results, err := c.Svc.RenderUI(r.Context(), pluginIDParam(r), requests)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	out := PluginUIRenderResponse{Results: make([]PluginUIResult, len(results))}
	for i, result := range results {
		out.Results[i].Error = result.Error
		if len(result.Node) > 0 {
			out.Results[i].Node = result.Node
		}
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *PluginsController) actUI(w http.ResponseWriter, r *http.Request) {
	if caller.From(r.Context()) != "" {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "PLUGIN_USER_ONLY", "Only the user can use a plugin's controls.", nil)
		return
	}
	var req PluginUIActRequest
	if !decodeConversationBody(w, r, &req) {
		return
	}
	value, err := json.Marshal(req.Value)
	if err != nil {
		envelope.WriteError(w, r, errors.Errorf("read plugin input: %w", err))
		return
	}
	running, err := c.Svc.ActUI(r.Context(), pluginIDParam(r), pluginhost.UIAction{
		UIRequest: pluginhost.UIRequest{Part: req.Part, Context: req.Context}, Call: req.Call, Value: value,
	})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, PluginUIActResponse{Running: running})
}

// pluginPageScript gives a plugin's web page its only way out: a message to
// its own plugin, and the data that plugin sends back.
const pluginPageScript = `<script>(function () {
var listeners = [], last, has = false;
addEventListener("message", function (event) {
	if (event.source !== parent || !event.data || event.data.type !== "ao/plugin-data") return;
	last = event.data.data; has = true;
	listeners.forEach(function (listener) { listener(last); });
});
window.ao = Object.freeze({
	send: function (value) { parent.postMessage({ type: "ao/plugin-message", value: value }, "*"); },
	onData: function (listener) { listeners.push(listener); if (has) listener(last); }
});
parent.postMessage({ type: "ao/plugin-ready" }, "*");
})();</script>`

func (c *PluginsController) uiPage(w http.ResponseWriter, r *http.Request) {
	page := chi.URLParam(r, "pageId")
	html, err := c.Svc.UIPage(r.Context(), pluginIDParam(r), page)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	serveSandboxed(w, r, renderpage.ContentSecurityPolicy, renderpage.DocumentWith([]byte(html), pluginPageScript),
		"text/html; charset=utf-8", renderpage.Version+"-plugin-"+page)
}

func (c *PluginsController) screenFile(w http.ResponseWriter, r *http.Request) {
	data, contentType, err := c.Svc.ScreenFile(pluginIDParam(r), chi.URLParam(r, "hash"), chi.URLParam(r, "*"))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
