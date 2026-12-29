package specgen

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// localServiceOperations declares how the services on the user's computer are kept, run and switched.
func localServiceOperations() []operation {
	const services = "/api/v1/projects/{id}/services"
	project := []any{controllers.ProjectIDParam{}}
	service := []any{controllers.ProjectIDParam{}, controllers.LocalServiceIDParam{}}
	resps := func(status int, body any) []respUnit {
		out := []respUnit{{status, body}}
		for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError, http.StatusNotImplemented} {
			out = append(out, respUnit{status, envelope.APIError{}})
		}
		return out
	}
	status := resps(http.StatusOK, controllers.LocalServicesResponse{})
	return []operation{{
		method: http.MethodGet, path: services, id: "listLocalServices", tag: "projects",
		summary:    "List the services the user runs on this computer, what each does, and which code its folder holds",
		pathParams: project, resps: status,
	}, {
		method: http.MethodPost, path: services, id: "addLocalService", tag: "projects",
		summary:    "Add a service without starting it",
		pathParams: project, reqBody: domain.LocalServiceConfig{}, resps: resps(http.StatusCreated, domain.LocalService{}),
	}, {
		method: http.MethodPut, path: services + "/{serviceId}", id: "updateLocalService", tag: "projects",
		summary:    "Replace how a service runs; a running one keeps its old settings until it restarts",
		pathParams: service, reqBody: domain.LocalServiceConfig{}, resps: resps(http.StatusOK, domain.LocalService{}),
	}, {
		method: http.MethodDelete, path: services + "/{serviceId}", id: "removeLocalService", tag: "projects",
		summary:    "Stop a service and forget it",
		pathParams: service, resps: resps(http.StatusNoContent, nil),
	}, {
		method: http.MethodPost, path: services + "/run", id: "runLocalServices", tag: "projects",
		summary:    "Start services, after switching their folders to a branch or a worker's task when asked; returns questions instead when the user must answer first",
		pathParams: project, reqBody: controllers.RunLocalServicesRequest{}, resps: resps(http.StatusOK, controllers.RunLocalServicesResponse{}),
	}, {
		method: http.MethodPost, path: services + "/stop", id: "stopLocalServices", tag: "projects",
		summary:    "Stop services",
		pathParams: project, reqBody: controllers.StopLocalServicesRequest{}, resps: status,
	}, {
		method: http.MethodPost, path: services + "/cancel", id: "cancelLocalServices", tag: "projects",
		summary:    "Cancel a switch or start and go back to what ran before",
		pathParams: project, reqBody: controllers.CancelLocalServicesRequest{}, resps: status,
	}, {
		method: http.MethodPost, path: services + "/put-back", id: "putBackLocalFiles", tag: "projects",
		summary:    "Bring unfinished files that were put aside back into their folder",
		pathParams: project, reqBody: controllers.PutBackLocalFilesRequest{}, resps: status,
	}, {
		method: http.MethodGet, path: services + "/targets", id: "listLocalServiceTargets", tag: "projects",
		summary:    "List the workers' tasks and the branches the services can run",
		pathParams: project, resps: resps(http.StatusOK, controllers.LocalServiceTargetsResponse{}),
	}, {
		method: http.MethodGet, path: services + "/{serviceId}/logs", id: "getLocalServiceLogs", tag: "projects",
		summary:    "Read a service's output",
		pathParams: append(service, controllers.LocalServiceLogsQuery{}), resps: resps(http.StatusOK, controllers.LocalServiceLogsResponse{}),
	}}
}
