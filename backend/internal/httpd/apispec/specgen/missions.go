package specgen

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// missionOperations declares how a project's missions are planned, suggested and started.
func missionOperations() []operation {
	const missions = "/api/v1/projects/{id}/missions"
	project := []any{controllers.ProjectIDParam{}}
	one := []any{controllers.ProjectIDParam{}, controllers.MissionIDParam{}}
	resps := func(status int, body any) []respUnit {
		problem := envelope.APIError{}
		return []respUnit{
			{status, body}, {http.StatusBadRequest, problem}, {http.StatusForbidden, problem}, {http.StatusNotFound, problem},
			{http.StatusConflict, problem}, {http.StatusInternalServerError, problem}, {http.StatusNotImplemented, problem},
		}
	}
	return []operation{{
		method: http.MethodGet, path: missions, id: "listMissions", tag: "projects",
		summary:    "List a project's missions, and what the workers on them do",
		pathParams: append(project[:1:1], controllers.ListMissionsQuery{}), resps: resps(http.StatusOK, controllers.MissionsResponse{}),
	}, {
		method: http.MethodPost, path: missions, id: "addMission", tag: "projects",
		summary:    "Add a mission; one from the orchestrator waits for the user's OK",
		pathParams: project, reqBody: controllers.AddMissionRequest{}, resps: resps(http.StatusCreated, controllers.MissionResponse{}),
	}, {
		method: http.MethodPatch, path: missions + "/{missionId}", id: "updateMission", tag: "projects",
		summary:    "Change a mission's text, move it, or dismiss it",
		pathParams: one, reqBody: controllers.UpdateMissionRequest{}, resps: resps(http.StatusOK, controllers.MissionResponse{}),
	}, {
		method: http.MethodPost, path: missions + "/{missionId}/start", id: "startMission", tag: "projects",
		summary:    "Start a worker on a mission",
		pathParams: one, resps: resps(http.StatusOK, controllers.MissionResponse{}),
	}, {
		method: http.MethodPost, path: missions + "/{missionId}/workers", id: "addMissionWorker", tag: "projects",
		summary:    "Link another worker to a mission in progress",
		pathParams: one, reqBody: controllers.AddMissionWorkerRequest{}, resps: resps(http.StatusOK, controllers.MissionResponse{}),
	}}
}
