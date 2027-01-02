package specgen

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// dockerOperations declares how a project's Docker setup is written, tried and approved.
func dockerOperations() []operation {
	const setup = "/api/v1/projects/{id}/docker-setup"
	project := []any{controllers.ProjectIDParam{}}
	resps := func(status int, body any) []respUnit {
		failures := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError, http.StatusNotImplemented}
		out := make([]respUnit, 0, 1+len(failures))
		out = append(out, respUnit{status, body})
		for _, status := range failures {
			out = append(out, respUnit{status, envelope.APIError{}})
		}
		return out
	}
	return []operation{{
		method: http.MethodGet, path: setup, id: "getDockerSetup", tag: "projects",
		summary:    "Get a project's approved and proposed Docker setup and its last try-out",
		pathParams: project,
		resps:      resps(http.StatusOK, controllers.DockerSetupResponse{}),
	}, {
		method: http.MethodPost, path: setup + "/write", id: "writeDockerSetup", tag: "projects",
		summary:    "Start a Docker mode worker that writes the project's setup, or changes the approved one",
		pathParams: project,
		reqBody:    controllers.WriteDockerSetupRequest{},
		resps:      resps(http.StatusCreated, controllers.SessionResponse{}),
	}, {
		method: http.MethodPost, path: setup + "/try", id: "tryDockerSetup", tag: "projects",
		summary:    "Start a try-out of a setup in a throwaway container; read the setup for its result",
		pathParams: project,
		reqBody:    controllers.DockerSetupRequest{},
		resps:      resps(http.StatusAccepted, domain.DockerTry{}),
	}, {
		method: http.MethodPost, path: setup + "/propose", id: "proposeDockerSetup", tag: "projects",
		summary:    "Save a setup that waits for the user's approval",
		pathParams: project,
		reqBody:    controllers.DockerSetupRequest{},
		resps:      resps(http.StatusOK, controllers.DockerSetupResponse{}),
	}, {
		method: http.MethodPost, path: setup + "/approve", id: "approveDockerSetup", tag: "projects",
		summary:    "Let the project's workers run the proposed setup; refused for agents",
		pathParams: project,
		reqBody:    controllers.DockerSetupAnswerRequest{},
		resps:      resps(http.StatusOK, controllers.DockerSetupResponse{}),
	}, {
		method: http.MethodPost, path: setup + "/decline", id: "declineDockerSetup", tag: "projects",
		summary:    "Drop the proposed setup; refused for agents",
		pathParams: project,
		reqBody:    controllers.DockerSetupAnswerRequest{},
		resps:      resps(http.StatusOK, controllers.DockerSetupResponse{}),
	}, {
		method: http.MethodPost, path: "/api/v1/sessions/{sessionId}/docker-services", id: "startDockerServices", tag: "sessions",
		summary:    "Start the services of a Docker mode worker and load its sample data",
		pathParams: []any{controllers.SessionIDParam{}},
		reqBody:    controllers.StartDockerServicesRequest{},
		resps:      resps(http.StatusOK, controllers.DockerServicesResponse{}),
	}, {
		method: http.MethodGet, path: "/api/v1/sessions/{sessionId}/shown-apps", id: "getShownApps", tag: "sessions",
		summary:    "Show what the workers' apps beside a session's chat are doing",
		pathParams: []any{controllers.SessionIDParam{}},
		resps:      resps(http.StatusOK, controllers.ShownAppsResponse{}),
	}, {
		method: http.MethodPost, path: "/api/v1/sessions/{sessionId}/shown-apps", id: "showApps", tag: "sessions",
		summary:    "Start the apps of Docker mode workers and open them beside a session's chat",
		pathParams: []any{controllers.SessionIDParam{}},
		reqBody:    controllers.ShowAppsRequest{},
		resps:      resps(http.StatusOK, controllers.ShownAppsResponse{}),
	}, {
		method: http.MethodPost, path: "/api/v1/sessions/{sessionId}/page-requests", id: "recordPageRequest", tag: "sessions",
		summary:    "Show a chat what the user sent workers from the pages beside it, and tell its orchestrator; refused for agents",
		pathParams: []any{controllers.SessionIDParam{}},
		reqBody:    controllers.RecordPageRequestRequest{},
		resps:      resps(http.StatusNoContent, nil),
	}, {
		method: http.MethodPost, path: "/api/v1/sessions/{sessionId}/docker-worktree", id: "startDockerWorkerInWorktree", tag: "sessions",
		summary:    "Start a Docker mode worker that waits for its container in a worktree instead; refused for agents",
		pathParams: []any{controllers.SessionIDParam{}},
		resps:      resps(http.StatusOK, controllers.SessionResponse{}),
	}, {
		method: http.MethodGet, path: "/api/v1/docker/status", id: "getDockerStatus", tag: "system",
		summary: "Show whether Docker runs, the containers of workers, the free disk space and what a clean-up can remove",
		resps:   resps(http.StatusOK, ports.DockerStatus{}),
	}, {
		method: http.MethodPost, path: "/api/v1/docker/clean", id: "cleanDocker", tag: "system",
		summary: "Remove containers, data, images and copies that no worker uses",
		reqBody: controllers.CleanDockerRequest{},
		resps:   resps(http.StatusOK, controllers.CleanDockerResponse{}),
	}}
}
