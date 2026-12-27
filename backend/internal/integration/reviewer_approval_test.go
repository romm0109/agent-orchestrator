package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewersvc "github.com/aoagents/agent-orchestrator/backend/internal/service/reviewer"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

func TestAgentCannotSaveOrApproveABroaderReviewer(t *testing.T) {
	store := sqlitetest.MustOpen(t)
	now := time.Now().UTC()
	if err := store.UpsertProject(t.Context(), domain.ProjectRecord{ID: "app", Path: t.TempDir(), RegisteredAt: now}); err != nil {
		t.Fatal(err)
	}
	orchestrator, err := store.CreateSession(t.Context(), domain.SessionRecord{ProjectID: "app", Kind: domain.KindOrchestrator, Harness: domain.HarnessCodex, CreatedAt: now, UpdatedAt: now,
		Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(caller.Middleware)
	(&controllers.ReviewersController{Svc: reviewersvc.New(store, func(domain.ReviewerHarness) ports.ReviewerCapabilitySupport {
		yes := ports.ReviewerCapabilityStatus{Supported: true}
		return ports.ReviewerCapabilitySupport{Commands: yes, LiveTesting: yes, Web: yes, MCP: yes}
	})}).Register(router)

	call := func(session domain.SessionID, method, path, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != "" {
			req.Header.Set(caller.Header, string(session))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	saved := func() string {
		t.Helper()
		_, project := call("", http.MethodGet, "/projects/app/reviewers", "")
		_, global := call("", http.MethodGet, "/reviewers", "")
		return project + global
	}

	broader := map[string]string{
		"commands":  `"projectId":"app","capabilities":{"commands":["npm test"]}`,
		"live":      `"projectId":"app","capabilities":{"liveTesting":true}`,
		"web":       `"projectId":"app","capabilities":{"web":true}`,
		"mcp":       `"projectId":"app","capabilities":{"mcp":true}`,
		"automatic": `"projectId":"app","mode":"automatic"`,
		"global":    `"capabilities":{}`,
	}
	for name, fields := range broader {
		status, body := call(orchestrator.ID, http.MethodPost, "/reviewers", `{"name":"`+name+`","harness":"codex",`+fields+`}`)
		var answer struct {
			Proposal domain.ReviewerProposal `json:"proposal"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Proposal.ID == "" {
			t.Fatalf("%s: %d %s, want a request for the user", name, status, body)
		}
		if status, body := call(orchestrator.ID, http.MethodPost, "/reviewers/proposals/"+answer.Proposal.ID+"/approve", ""); status != http.StatusForbidden {
			t.Fatalf("%s: the agent's own approval returned %d %s", name, status, body)
		}
		if strings.Contains(saved(), `"name":"`+name+`"`) {
			t.Fatalf("%s was saved before the user answered", name)
		}
		if name == "global" {
			if status, body := call("", http.MethodPost, "/reviewers/proposals/"+answer.Proposal.ID+"/approve", ""); status != http.StatusOK || !strings.Contains(saved(), `"name":"global"`) {
				t.Fatalf("the user's approval did not save it: %d %s", status, body)
			}
		}
	}

	if status, body := call(orchestrator.ID, http.MethodPost, "/reviewers", `{"name":"plain","harness":"codex","projectId":"app"}`); status >= 300 || !strings.Contains(saved(), `"name":"plain"`) {
		t.Fatalf("an on-demand project reviewer was not saved at once: %d %s", status, body)
	}
}
