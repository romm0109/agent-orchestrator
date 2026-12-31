package controllers

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/mission"
)

const maxMissionBody = 1 << 20

// MissionManager is the controller-facing contract of a project's missions.
type MissionManager interface {
	List(ctx context.Context, project domain.ProjectID, dismissed bool) ([]mission.View, error)
	Add(ctx context.Context, project domain.ProjectID, in mission.New) (mission.View, error)
	Update(ctx context.Context, project domain.ProjectID, id string, change mission.Change) (mission.View, error)
	Start(ctx context.Context, project domain.ProjectID, id string) (mission.View, error)
	AddWorker(ctx context.Context, project domain.ProjectID, id string, session domain.SessionID) (mission.View, error)
}

// MissionsController owns the routes of a project's missions.
type MissionsController struct {
	Svc MissionManager
}

// Register mounts the mission routes on r.
func (c *MissionsController) Register(r chi.Router) {
	const missions = "/projects/{id}/missions"
	r.Group(func(r chi.Router) {
		r.Use(c.guard)
		r.Get(missions, c.list)
		r.Post(missions, c.add)
		r.Patch(missions+"/{missionId}", c.update)
		r.Post(missions+"/{missionId}/start", c.start)
		r.Post(missions+"/{missionId}/workers", c.addWorker)
	})
}

// MissionIDParam names a mission in the path.
type MissionIDParam struct {
	MissionID string `path:"missionId"`
}

// ListMissionsQuery picks which missions to list.
type ListMissionsQuery struct {
	Dismissed bool `query:"dismissed,omitempty" description:"Also return the missions the user dismissed."`
}

// MissionWorkerResponse is a worker on a mission.
type MissionWorkerResponse struct {
	SessionID domain.SessionID     `json:"sessionId"`
	Title     string               `json:"title"`
	Status    domain.DisplayStatus `json:"status" description:"The session's own status phrase."`
	State     mission.WorkerState  `json:"state" enum:"working,needs_you,ready,merged,ended"`
}

// MissionResponse is a mission with what its workers do now.
type MissionResponse struct {
	ID        string                  `json:"id"`
	Title     string                  `json:"title"`
	Details   string                  `json:"details,omitempty"`
	Assignee  domain.MissionAssignee  `json:"assignee" enum:"agents,me"`
	CreatedBy domain.MissionCreator   `json:"createdBy" enum:"user,orchestrator"`
	Reason    string                  `json:"reason,omitempty" description:"Why the orchestrator suggests it."`
	State     domain.MissionState     `json:"state" enum:"suggested,todo,in_progress,done,dismissed"`
	Progress  mission.Progress        `json:"progress,omitempty" enum:"working,needs_you,ready,stopped" description:"How far its workers are, while agents have it in progress."`
	Workers   []MissionWorkerResponse `json:"workers"`
	CreatedAt time.Time               `json:"createdAt"`
	DoneAt    time.Time               `json:"doneAt,omitzero"`
}

// MissionsResponse is a project's missions in board order.
type MissionsResponse struct {
	Missions []MissionResponse `json:"missions"`
}

// AddMissionRequest is a mission to add. From an orchestrator it waits for the user's OK.
type AddMissionRequest struct {
	Title    string                 `json:"title"`
	Details  string                 `json:"details,omitempty"`
	Assignee domain.MissionAssignee `json:"assignee,omitempty" enum:"agents,me" description:"Who does it. Omit for agents."`
	Reason   string                 `json:"reason,omitempty" description:"Why the orchestrator suggests it. Ignored from the user."`
}

// UpdateMissionRequest changes a mission. An omitted value stays as it is.
type UpdateMissionRequest struct {
	Title    *string                 `json:"title,omitempty"`
	Details  *string                 `json:"details,omitempty"`
	Assignee *domain.MissionAssignee `json:"assignee,omitempty" enum:"agents,me"`
	State    *domain.MissionState    `json:"state,omitempty" enum:"suggested,todo,in_progress,done,dismissed"`
	BeforeID *string                 `json:"beforeId,omitempty" description:"Put the mission above this one. Empty puts it last."`
}

// AddMissionWorkerRequest links a worker to a mission in progress.
type AddMissionWorkerRequest struct {
	SessionID domain.SessionID `json:"sessionId"`
}

func (c *MissionsController) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.Svc == nil {
			apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxMissionBody)
		next.ServeHTTP(w, r)
	})
}

func (c *MissionsController) list(w http.ResponseWriter, r *http.Request) {
	views, err := c.Svc.List(r.Context(), missionProject(r), r.URL.Query().Get("dismissed") == "true")
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	out := MissionsResponse{Missions: make([]MissionResponse, 0, len(views))}
	for _, view := range views {
		out.Missions = append(out.Missions, missionResponse(view))
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *MissionsController) add(w http.ResponseWriter, r *http.Request) {
	var in AddMissionRequest
	if readMission(w, r, &in) {
		view, err := c.Svc.Add(r.Context(), missionProject(r), mission.New{Title: in.Title, Details: in.Details, Assignee: in.Assignee, Reason: in.Reason})
		writeMission(w, r, http.StatusCreated, view, err)
	}
}

func (c *MissionsController) update(w http.ResponseWriter, r *http.Request) {
	var in UpdateMissionRequest
	if readMission(w, r, &in) {
		view, err := c.Svc.Update(r.Context(), missionProject(r), chi.URLParam(r, "missionId"),
			mission.Change{Title: in.Title, Details: in.Details, Assignee: in.Assignee, State: in.State, Before: in.BeforeID})
		writeMission(w, r, http.StatusOK, view, err)
	}
}

func (c *MissionsController) start(w http.ResponseWriter, r *http.Request) {
	view, err := c.Svc.Start(r.Context(), missionProject(r), chi.URLParam(r, "missionId"))
	writeMission(w, r, http.StatusOK, view, err)
}

func (c *MissionsController) addWorker(w http.ResponseWriter, r *http.Request) {
	var in AddMissionWorkerRequest
	if readMission(w, r, &in) {
		view, err := c.Svc.AddWorker(r.Context(), missionProject(r), chi.URLParam(r, "missionId"), in.SessionID)
		writeMission(w, r, http.StatusOK, view, err)
	}
}

func missionProject(r *http.Request) domain.ProjectID { return domain.ProjectID(chi.URLParam(r, "id")) }

func readMission(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := decodeJSON(r, in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return false
	}
	return true
}

func writeMission(w http.ResponseWriter, r *http.Request, status int, view mission.View, err error) {
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, status, missionResponse(view))
}

func missionResponse(view mission.View) MissionResponse {
	out := MissionResponse{
		ID: view.ID, Title: view.Title, Details: view.Details, Assignee: view.Assignee, CreatedBy: view.CreatedBy, Reason: view.Reason,
		State: view.State, Progress: view.Progress, Workers: make([]MissionWorkerResponse, 0, len(view.Workers)), CreatedAt: view.CreatedAt, DoneAt: view.DoneAt,
	}
	for _, worker := range view.Workers {
		out.Workers = append(out.Workers, MissionWorkerResponse(worker))
	}
	return out
}
