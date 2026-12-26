package controllers

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	reviewersvc "github.com/aoagents/agent-orchestrator/backend/internal/service/reviewer"
)

// ReviewerService is the controller-facing custom reviewer contract.
type ReviewerService interface {
	List(ctx context.Context) ([]domain.ReviewerProfile, error)
	Create(ctx context.Context, projectID domain.ProjectID, settings reviewersvc.Settings) (domain.ReviewerProfile, error)
	Update(ctx context.Context, id string, settings reviewersvc.Settings) (domain.ReviewerProfile, error)
	Delete(ctx context.Context, id string) error
	ListForProject(ctx context.Context, id domain.ProjectID) (reviewersvc.BuiltIn, []reviewersvc.ProjectReviewer, error)
	SetForProject(ctx context.Context, projectID domain.ProjectID, id string, enabled bool, mode domain.ReviewerMode) (reviewersvc.ProjectReviewer, error)
}

// ReviewersController owns the custom reviewer routes.
type ReviewersController struct{ Svc ReviewerService }

// Register mounts custom reviewer routes on r.
func (c *ReviewersController) Register(r chi.Router) {
	r.Get("/reviewers", c.list)
	r.Post("/reviewers", c.create)
	r.Put("/reviewers/{reviewerId}", c.update)
	r.Delete("/reviewers/{reviewerId}", c.remove)
	r.Get("/projects/{id}/reviewers", c.listForProject)
	r.Put("/projects/{id}/reviewers/{reviewerId}", c.setForProject)
}

// ReviewerIDParam names a custom reviewer in the path.
type ReviewerIDParam struct {
	ReviewerID string `path:"reviewerId" description:"Custom reviewer id."`
}

// ReviewerSettings are the parts of a custom reviewer a person edits.
type ReviewerSettings struct {
	Name             string                      `json:"name" description:"Display name, unique among the project's own reviewers or among global ones."`
	Instructions     string                      `json:"instructions,omitempty" description:"What this reviewer checks. Added to the project's reviewer rules; it cannot loosen the reviewer's restrictions."`
	Harness          domain.ReviewerHarness      `json:"harness" enum:"claude-code,codex,copilot,cursor,kilocode,opencode,opencode-v2,kiro,pi,agy,devin,droid,kimi,kimchi,muse,amp,aider,grok,crush,auggie,cline,autohand"`
	Model            string                      `json:"model,omitempty" description:"Omit for the agent's default model."`
	Effort           string                      `json:"effort,omitempty" description:"Omit for the model's default effort."`
	Capabilities     domain.ReviewerCapabilities `json:"capabilities,omitempty" description:"What the reviewer may do beyond reading code. A permission the agent can't enforce returns 409 REVIEWER_CAPABILITY_UNAVAILABLE with the reason; GET /reviewers/capabilities lists them."`
	TimeLimitMinutes int                         `json:"timeLimitMinutes,omitempty" description:"Longest one review may run, 1 to 1440 minutes. Omit for 60."`
}

// CreateReviewerRequest is the body of POST /api/v1/reviewers.
type CreateReviewerRequest struct {
	ProjectID domain.ProjectID `json:"projectId,omitempty" description:"Owning project. Omit for a global reviewer any project can turn on."`
	ReviewerSettings
}

// ReviewerProfileResponse is one custom reviewer.
type ReviewerProfileResponse struct {
	ID        string           `json:"id"`
	ProjectID domain.ProjectID `json:"projectId,omitempty" description:"Owning project; empty for a global reviewer."`
	ReviewerSettings
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ListReviewersResponse lists every custom reviewer.
type ListReviewersResponse struct {
	Reviewers []ReviewerProfileResponse `json:"reviewers"`
}

// BuiltInReviewerResponse is the project's built-in reviewer. It is edited
// through the project's config.
type BuiltInReviewerResponse struct {
	Harness domain.ReviewerHarness `json:"harness"`
	Model   string                 `json:"model,omitempty"`
	Effort  string                 `json:"effort,omitempty"`
	Mode    domain.ReviewerMode    `json:"mode" enum:"on_demand,automatic"`
}

// ProjectReviewerResponse is a custom reviewer as one project sees it.
type ProjectReviewerResponse struct {
	Reviewer ReviewerProfileResponse `json:"reviewer"`
	Enabled  bool                    `json:"enabled" description:"Whether the project uses this reviewer. A project's own reviewers are always on."`
	Mode     domain.ReviewerMode     `json:"mode" enum:"on_demand,automatic"`
}

// ListProjectReviewersResponse lists a project's reviewers.
type ListProjectReviewersResponse struct {
	BuiltIn   BuiltInReviewerResponse   `json:"builtIn"`
	Reviewers []ProjectReviewerResponse `json:"reviewers"`
}

// SetProjectReviewerRequest turns a reviewer on or off in a project.
type SetProjectReviewerRequest struct {
	Enabled bool                `json:"enabled"`
	Mode    domain.ReviewerMode `json:"mode,omitempty" enum:"on_demand,automatic" description:"When the reviewer runs. automatic is not available for custom reviewers yet and returns 409 REVIEWER_AUTOMATIC_UNAVAILABLE."`
}

func (c *ReviewersController) list(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "GET", "/api/v1/reviewers")
		return
	}
	profiles, err := c.Svc.List(r.Context())
	if err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_LIST_FAILED", "Unable to list reviewers")
		return
	}
	out := ListReviewersResponse{Reviewers: make([]ReviewerProfileResponse, len(profiles))}
	for i, profile := range profiles {
		out.Reviewers[i] = reviewerProfileResponse(profile)
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *ReviewersController) create(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/reviewers")
		return
	}
	var in CreateReviewerRequest
	if err := decodeJSONStrict(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	profile, err := c.Svc.Create(r.Context(), in.ProjectID, reviewerSettings(in.ReviewerSettings))
	if err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_CREATE_FAILED", "Unable to create the reviewer")
		return
	}
	envelope.WriteJSON(w, http.StatusCreated, reviewerProfileResponse(profile))
}

func (c *ReviewersController) update(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "PUT", "/api/v1/reviewers/{reviewerId}")
		return
	}
	var in ReviewerSettings
	if err := decodeJSONStrict(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	profile, err := c.Svc.Update(r.Context(), chi.URLParam(r, "reviewerId"), reviewerSettings(in))
	if err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_UPDATE_FAILED", "Unable to update the reviewer")
		return
	}
	envelope.WriteJSON(w, http.StatusOK, reviewerProfileResponse(profile))
}

func (c *ReviewersController) remove(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "DELETE", "/api/v1/reviewers/{reviewerId}")
		return
	}
	if err := c.Svc.Delete(r.Context(), chi.URLParam(r, "reviewerId")); err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_DELETE_FAILED", "Unable to delete the reviewer")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ReviewersController) listForProject(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "GET", "/api/v1/projects/{id}/reviewers")
		return
	}
	builtIn, reviewers, err := c.Svc.ListForProject(r.Context(), domain.ProjectID(chi.URLParam(r, "id")))
	if err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_LIST_FAILED", "Unable to list reviewers")
		return
	}
	out := ListProjectReviewersResponse{
		BuiltIn:   BuiltInReviewerResponse{Harness: builtIn.Harness, Model: builtIn.Model, Effort: builtIn.Effort, Mode: builtIn.Mode},
		Reviewers: make([]ProjectReviewerResponse, len(reviewers)),
	}
	for i, reviewer := range reviewers {
		out.Reviewers[i] = projectReviewerResponse(reviewer)
	}
	envelope.WriteJSON(w, http.StatusOK, out)
}

func (c *ReviewersController) setForProject(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "PUT", "/api/v1/projects/{id}/reviewers/{reviewerId}")
		return
	}
	var in SetProjectReviewerRequest
	if err := decodeJSONStrict(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	reviewer, err := c.Svc.SetForProject(r.Context(), domain.ProjectID(chi.URLParam(r, "id")), chi.URLParam(r, "reviewerId"), in.Enabled, in.Mode)
	if err != nil {
		envelope.WriteErrorWithCode(w, r, err, "REVIEWER_UPDATE_FAILED", "Unable to update the reviewer")
		return
	}
	envelope.WriteJSON(w, http.StatusOK, projectReviewerResponse(reviewer))
}

func reviewerSettings(in ReviewerSettings) reviewersvc.Settings {
	return reviewersvc.Settings{
		Name: in.Name, Instructions: in.Instructions, Harness: in.Harness, Model: in.Model, Effort: in.Effort,
		Capabilities: in.Capabilities, TimeLimitMinutes: in.TimeLimitMinutes,
	}
}

func reviewerProfileResponse(p domain.ReviewerProfile) ReviewerProfileResponse {
	return ReviewerProfileResponse{
		ID: p.ID, ProjectID: p.ProjectID,
		ReviewerSettings: ReviewerSettings{
			Name: p.Name, Instructions: p.Instructions, Harness: p.Harness, Model: p.AgentConfig.Model, Effort: p.AgentConfig.Effort,
			Capabilities: p.Capabilities, TimeLimitMinutes: p.TimeLimitMinutes,
		},
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func projectReviewerResponse(r reviewersvc.ProjectReviewer) ProjectReviewerResponse {
	return ProjectReviewerResponse{Reviewer: reviewerProfileResponse(r.Profile), Enabled: r.Enabled, Mode: r.Mode}
}
