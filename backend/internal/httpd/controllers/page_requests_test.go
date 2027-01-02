package controllers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/access"
	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
)

type recordedPageRequests []domain.PageRequest

func (p *recordedPageRequests) Record(_ context.Context, _ domain.SessionID, request domain.PageRequest) error {
	*p = append(*p, request)
	return nil
}

func TestOnlyTheUserSendsPageRequests(t *testing.T) {
	recorded := &recordedPageRequests{}
	router := chi.NewRouter()
	(&controllers.SessionsController{PageRequests: recorded}).Register(router)
	send := func(ctx func(context.Context) context.Context) int {
		request := httptest.NewRequest(http.MethodPost, "/sessions/shop-1/page-requests",
			strings.NewReader(`{"id":"r1","workers":[{"sessionId":"shop-2","changes":[{"number":1,"kind":"Heading","text":"Checkout","comment":"Make this blue"}]}]}`))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request.WithContext(ctx(request.Context())))
		return recorder.Code
	}
	for name, as := range map[string]func(context.Context) context.Context{
		"agent shell": func(ctx context.Context) context.Context { return caller.With(ctx, "shop-2") },
		"agent session": func(ctx context.Context) context.Context {
			return access.WithCaller(ctx, access.Caller{Kind: access.CallerSession, ID: "shop-2"})
		},
		"agent token": func(ctx context.Context) context.Context {
			return access.WithCaller(ctx, access.Caller{Kind: access.CallerToken, ID: "t1"})
		},
	} {
		if code := send(as); code != http.StatusForbidden || len(*recorded) != 0 {
			t.Fatalf("%s: %d, recorded %+v", name, code, *recorded)
		}
	}
	if code := send(func(ctx context.Context) context.Context { return ctx }); code != http.StatusNoContent || len(*recorded) != 1 {
		t.Fatalf("user: %d, recorded %+v", code, *recorded)
	}
}
