package httpd

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
)

// reviewContainerMiddleware lets a reviewer's container do nothing with the
// daemon but its own review.
func reviewContainerMiddleware(reviews reviewsvc.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			container := containerlink.Session(r.RemoteAddr)
			if !box.DockerReview(container) || reviewContainerMay(reviews, container, r) {
				next.ServeHTTP(w, r)
				return
			}
			envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "REVIEWER_FORBIDDEN", "A reviewer's container can only do its own review", nil)
		})
	}
}

func reviewContainerMay(reviews reviewsvc.Manager, container string, r *http.Request) bool {
	switch route := r.Method + " " + r.URL.Path; route {
	case "GET /healthz", "GET /readyz", "POST /internal/telemetry/cli-invoked", "POST /internal/telemetry/cli-usage-error":
		return true
	case "POST /api/v1/sessions/" + container + "/docker-services":
		return true
	default:
		if reviews == nil {
			return false
		}
		reviewer, found, err := reviews.ContainerReviewer(domain.SessionID(container))
		if err != nil || !found {
			return false
		}
		worker := "/api/v1/sessions/" + string(reviewer.WorkerID) + "/reviews"
		return route == "GET "+worker || route == "POST "+worker+"/submit" || route == "POST "+worker+"/post" ||
			route == "POST /api/v1/reviews/"+reviewer.ReviewID+"/activity"
	}
}
