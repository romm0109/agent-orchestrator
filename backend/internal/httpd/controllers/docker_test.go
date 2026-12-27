package controllers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/dockersetup"
)

type approvals struct {
	controllers.DockerSetupService
	count int
}

func (a *approvals) Approve(context.Context, domain.ProjectID, string) (dockersetup.Status, error) {
	a.count++
	return dockersetup.Status{}, nil
}

func TestOnlyTheUserApprovesADockerSetup(t *testing.T) {
	svc := &approvals{}
	router := chi.NewRouter()
	(&controllers.DockerController{Svc: svc}).Register(router)
	for _, test := range []struct {
		session         string
		status, answers int
	}{{"ao-1", http.StatusForbidden, 0}, {"", http.StatusOK, 1}} {
		request := httptest.NewRequest(http.MethodPost, "/projects/app/docker-setup/approve", strings.NewReader(`{"digest":"x"}`))
		if test.session != "" {
			request = request.WithContext(caller.With(request.Context(), test.session))
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != test.status || svc.count != test.answers {
			t.Fatalf("caller %q: %d with %d approvals", test.session, recorder.Code, svc.count)
		}
	}
}
