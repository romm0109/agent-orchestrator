package controllers

import (
	"context"
	"net/http"
	"sync"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/previewserver"
)

// ShownApps opens workers' apps beside a session's chat.
type ShownApps interface {
	ShowApps(ctx context.Context, viewer domain.SessionID, workers []domain.SessionID) (domain.Session, error)
}

// ShowAppsRequest names the workers whose apps the user sees.
type ShowAppsRequest struct {
	Sessions []domain.SessionID `json:"sessions" description:"Docker mode workers of this session's project, in the order they appear. Empty closes them."`
	KeepAsIs bool               `json:"keepAsIs,omitempty" description:"Only change what is open: do not start an app that does not run."`
}

// ShownAppsResponse is what each shown worker's app is doing.
type ShownAppsResponse struct {
	Apps []PreviewServerStatusResponse `json:"apps"`
}

func (c *SessionsController) shownAppsReady(w http.ResponseWriter, r *http.Request) bool {
	if c.Svc == nil || c.Shown == nil || c.PreviewServer == nil {
		apispec.NotImplemented(w, r, r.Method, "/api/v1/sessions/{sessionId}/shown-apps")
		return false
	}
	agent := caller.From(r.Context())
	if containerlink.FromContainer(r.RemoteAddr) || agent != "" && agent != string(sessionID(r)) {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "SHOWN_APPS_OWN_CHAT_ONLY", "An agent can only open workers' apps beside its own chat, and a worker in a container only its own app, with `ao preview start`", nil)
		return false
	}
	return true
}

func (c *SessionsController) shownApps(w http.ResponseWriter, r *http.Request) {
	if !c.shownAppsReady(w, r) {
		return
	}
	session, err := c.Svc.Get(r.Context(), sessionID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	c.writeShownApps(w, session, nil)
}

func (c *SessionsController) showApps(w http.ResponseWriter, r *http.Request) {
	if !c.shownAppsReady(w, r) {
		return
	}
	var in ShowAppsRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	session, err := c.Shown.ShowApps(r.Context(), sessionID(r), in.Sessions)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	failures := map[domain.SessionID]error{}
	if session.ShownApps != nil && !in.KeepAsIs {
		var starts sync.WaitGroup
		var mu sync.Mutex
		for _, id := range session.ShownApps.Sessions {
			if state := c.PreviewServer.Status(id).State; state == previewserver.StateReady || state == previewserver.StateStarting {
				continue
			}
			starts.Add(1)
			go func() {
				defer starts.Done()
				if _, err := c.runPreviewServer(r.Context(), id, ""); err != nil {
					mu.Lock()
					failures[id] = err
					mu.Unlock()
				}
			}()
		}
		starts.Wait()
	}
	c.writeShownApps(w, session, failures)
}

func (c *SessionsController) writeShownApps(w http.ResponseWriter, session domain.Session, failures map[domain.SessionID]error) {
	out := ShownAppsResponse{Apps: []PreviewServerStatusResponse{}}
	if session.ShownApps != nil {
		for _, id := range session.ShownApps.Sessions {
			status := c.PreviewServer.Status(id)
			if err := failures[id]; err != nil && status.Error == "" {
				status.State, status.Error = previewserver.StateFailed, err.Error()
			}
			out.Apps = append(out.Apps, previewServerStatusResponse(status))
		}
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *SessionsController) closeShownApps(w http.ResponseWriter, r *http.Request, session domain.Session) bool {
	if session.ShownApps == nil || c.Shown == nil {
		return true
	}
	if _, err := c.Shown.ShowApps(r.Context(), session.ID, nil); err != nil {
		envelope.WriteError(w, r, err)
		return false
	}
	return true
}
