package controllers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	pluginsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/plugin"
)

type agentPluginService struct {
	PluginService
	asked domain.SessionID
}

func (s *agentPluginService) AskToTurnOn(_ context.Context, id domain.PluginID, asker domain.SessionID) (pluginsvc.Plugin, error) {
	s.asked = asker
	return pluginsvc.Plugin{Record: domain.PluginRecord{ID: id}, State: pluginsvc.StateOff}, nil
}

func TestAgentCannotApprovePlugin(t *testing.T) {
	svc := &agentPluginService{}
	router := chi.NewRouter()
	router.Use(caller.Middleware)
	(&PluginsController{Svc: svc}).Register(router)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(caller.Header, "s-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(http.MethodPost, "/plugins/me.news/on", `{"hash":"h","allProjects":true}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"asked":true`) || svc.asked != "s-1" {
		t.Fatalf("turn on = %d %s, asker %q", rec.Code, rec.Body, svc.asked)
	}
	for _, path := range []string{"/plugins/off", "/plugins/me.news/off"} {
		if rec := call(http.MethodPost, path, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403", path, rec.Code)
		}
	}
	if rec := call(http.MethodDelete, "/plugins/me.news", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("remove = %d, want 403", rec.Code)
	}
}
