package httpd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	"github.com/aoagents/agent-orchestrator/backend/internal/telemetrymeta"
)

func TestRequestSurfaceMiddleware(t *testing.T) {
	const renderer = "app://renderer"
	cases := []struct {
		name  string
		setup func(*http.Request) *http.Request
		want  domain.RequestSurface
	}{
		{"desktop renderer origin", func(r *http.Request) *http.Request { r.Header.Set("Origin", renderer); return r }, domain.RequestSurfaceDesktop},
		{"native client", func(r *http.Request) *http.Request { return r }, domain.RequestSurfaceCLI},
		{"unlisted origin is not desktop", func(r *http.Request) *http.Request { r.Header.Set("Origin", "http://localhost:3000"); return r }, domain.RequestSurfaceCLI},
		{"phone install header", func(r *http.Request) *http.Request { r.Header.Set(InstallIDHeader, "phone-1"); return r }, domain.RequestSurfaceMobile},
		{"authenticated LAN bearer", func(r *http.Request) *http.Request {
			r.Header.Set("Origin", "http://localhost")
			return r.WithContext(context.WithValue(r.Context(), lanBearerContextKey{}, true))
		}, domain.RequestSurfaceMobile},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got domain.RequestSurface
			var ok bool
			h := requestSurfaceMiddleware([]string{renderer})(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, ok = telemetrymeta.SurfaceFromContext(r.Context())
			}))
			h.ServeHTTP(httptest.NewRecorder(), tc.setup(httptest.NewRequest(http.MethodPost, "/api/v1/sessions/x/send", nil)))
			if !ok || got != tc.want {
				t.Fatalf("surface = %q (ok=%v), want %q", got, ok, tc.want)
			}
		})
	}
}

type containerReviewManager struct{ reviewsvc.Manager }

func (containerReviewManager) ContainerReviewer(container domain.SessionID) (reviewcore.ContainerReviewer, bool, error) {
	return reviewcore.ContainerReviewer{WorkerID: "shop-1", ReviewID: "r1", RunID: "run-1"}, container == "docker-review-r1", nil
}

func TestReviewContainerMayOnlyDoItsOwnReview(t *testing.T) {
	cases := []struct {
		container, method, path string
		want                    bool
	}{
		{"docker-review-r1", http.MethodGet, "/api/v1/sessions/shop-1/reviews", true},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/shop-1/reviews/post", true},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/shop-1/reviews/submit", true},
		{"docker-review-r1", http.MethodPost, "/api/v1/reviews/r1/activity", true},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/docker-review-r1/docker-services", true},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/shop-1/docker-services", false},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/shop-2/reviews/post", false},
		{"docker-review-r1", http.MethodPost, "/api/v1/reviews/r2/activity", false},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions/shop-1/send", false},
		{"docker-review-r1", http.MethodGet, "/api/v1/sessions", false},
		{"docker-review-r1", http.MethodPost, "/api/v1/sessions", false},
		{"docker-review-gone", http.MethodPost, "/api/v1/sessions/shop-1/reviews/post", false},
	}
	for _, tc := range cases {
		request := httptest.NewRequest(tc.method, tc.path, http.NoBody)
		if got := reviewContainerMay(containerReviewManager{}, tc.container, request); got != tc.want {
			t.Errorf("%s: %s %s allowed = %v, want %v", tc.container, tc.method, tc.path, got, tc.want)
		}
	}
}
