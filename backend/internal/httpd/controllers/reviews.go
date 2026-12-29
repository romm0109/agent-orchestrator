package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/autoreview"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
)

// ListReviewsResponse is the body of GET /api/v1/sessions/{sessionId}/reviews.
// reviewerHandleId is the live reviewer pane's runtime handle, for the UI to
// attach its terminal over /mux (empty when no reviewer has run).
type ListReviewsResponse struct {
	ReviewerHandleID      string                     `json:"reviewerHandleId"`
	ReviewerHarness       domain.ReviewerHarness     `json:"reviewerHarness,omitempty"`
	ReviewerActivityState string                     `json:"reviewerActivityState,omitempty" enum:"active,idle,waiting_input,blocked,exited"`
	Reviews               []reviewcore.PRReviewState `json:"reviews"`
	// Runs is every recorded pass for this session, newest first. Reviews only
	// carries the current and previous run per PR, which cannot answer "what did
	// the other reviewer say" once a third pass has run — so the client cannot
	// show one summary across reviewers without this.
	Runs            []domain.ReviewRun      `json:"runs"`
	ReviewerSurface *domain.ReviewerSurface `json:"reviewerSurface,omitempty"`
	// ActiveReviewers is every reviewer with a live pane or a running pass,
	// selected reviewer first. Several reviewers can work on one worker at once.
	ActiveReviewers []domain.ReviewerSurface `json:"activeReviewers"`
	// AutoReviewDecision is the latest diagnostic decision from the
	// daemon's auto-review coordinator for this session.
	AutoReviewDecision *AutoReviewDecision `json:"autoReviewDecision,omitempty"`
	// Rounds is the newest review round of each PR. An open round holds the
	// worker's feedback back.
	Rounds []domain.ReviewRound `json:"rounds"`
	// HeldFeedback is what the worker gets once its open rounds have ended.
	HeldFeedback []domain.HeldFeedback `json:"heldFeedback"`
	// Local is where the reviews of the changes on this computer stand. It is
	// absent where reviews happen on the pull request.
	Local *domain.LocalReview `json:"local,omitempty"`
}

// AutoReviewDecision describes the most recent per-session auto-review
// coordinator evaluation for diagnostic display.
type AutoReviewDecision struct {
	Code        string `json:"code" description:"Machine-readable auto-review decision code."`
	Reason      string `json:"reason" description:"Human-readable explanation of the latest auto-review decision."`
	IsError     bool   `json:"isError" description:"True when the latest evaluation represents a policy evaluation, configuration, or trigger failure."`
	EvaluatedAt string `json:"evaluatedAt" description:"RFC3339Nano timestamp of the latest auto-review decision."`
}

// ReviewRunResponse is the body of submit (200). It carries the run plus the
// reviewer pane handle so the UI can attach a terminal.
type ReviewRunResponse struct {
	Review           domain.ReviewRun   `json:"review"`
	Reviews          []domain.ReviewRun `json:"reviews"`
	ReviewerHandleID string             `json:"reviewerHandleId"`
}

// TriggerReviewResponse is the body of trigger (200/201). reviews carries the
// PR-scoped review state after the trigger.
type TriggerReviewResponse struct {
	ReviewerHandleID string                     `json:"reviewerHandleId"`
	Reviews          []reviewcore.PRReviewState `json:"reviews"`
	Runs             []domain.ReviewRun         `json:"runs"`
	ReviewerSurface  *domain.ReviewerSurface    `json:"reviewerSurface,omitempty"`
	// Created is true when a new review pass was started (HTTP 201) and false
	// when an existing run for the same commit was reused (HTTP 200).
	Created bool `json:"created" description:"True when a new review pass was started; false when an existing run for the same commit was reused."`
	// AutoInjectEnabled is true when this request turned the worker session's
	// review auto-inject on.
	AutoInjectEnabled bool `json:"autoInjectEnabled" description:"True when this request turned the worker session's review auto-inject on."`
	Queued            bool `json:"queued" description:"True when the review waits for a place under the project's reviewer limit, or for this reviewer to finish another review."`
	// Rounds is the newest review round of each PR after the trigger.
	Rounds []domain.ReviewRound `json:"rounds"`
}

// SkipReviewRequest is the body of POST /api/v1/sessions/{sessionId}/reviews/skip.
type SkipReviewRequest struct {
	Reviewer string `json:"reviewer" description:"Custom reviewer id or name, or default for the built-in reviewer."`
	PRURL    string `json:"prUrl,omitempty" description:"Skip the reviewer only on this PR. Omit for every open round of the worker."`
}

// RetryReviewRequest is the body of POST /api/v1/sessions/{sessionId}/reviews/retry.
type RetryReviewRequest struct {
	Reviewer string `json:"reviewer,omitempty" description:"Custom reviewer id or name, or default for the built-in reviewer. Omit to retry every reviewer missing from the latest rounds."`
	PRURL    string `json:"prUrl,omitempty" description:"Retry only on this PR."`
}

// CancelReviewResponse is the body of cancel (200). reviews carries the
// PR-scoped review state after running passes have been stopped.
type CancelReviewResponse struct {
	ReviewerHandleID string                     `json:"reviewerHandleId"`
	Reviews          []reviewcore.PRReviewState `json:"reviews"`
}

// RestoreReviewResponse is the body of reviewer session restore (200).
type RestoreReviewResponse struct {
	ReviewerHandleID string                     `json:"reviewerHandleId"`
	ReviewerHarness  domain.ReviewerHarness     `json:"reviewerHarness,omitempty"`
	Reviews          []reviewcore.PRReviewState `json:"reviews"`
	Runs             []domain.ReviewRun         `json:"runs"`
}

// KillReviewResponse is the body of reviewer session kill (200).
type KillReviewResponse struct {
	ReviewerHandleID string                     `json:"reviewerHandleId"`
	ReviewerHarness  domain.ReviewerHarness     `json:"reviewerHarness,omitempty"`
	Reviews          []reviewcore.PRReviewState `json:"reviews"`
	Runs             []domain.ReviewRun         `json:"runs"`
}

// SubmitReviewItem is one review result in a batched submit request.
type SubmitReviewItem struct {
	RunID          string                 `json:"runId" description:"Review run id being completed."`
	Verdict        string                 `json:"verdict" description:"Review verdict: approved or changes_requested."`
	Body           string                 `json:"body,omitempty" description:"Review body recorded by AO. Required for changes_requested."`
	Comments       []domain.ReviewFinding `json:"comments,omitempty" description:"Inline comments for a review AO posts."`
	GithubReviewID string                 `json:"githubReviewId,omitempty" description:"Id of the GitHub PR review the reviewer posted itself. Claude Code and Codex reviewers leave it out and AO posts their review."`
}

// SubmitReviewInput is the body of POST /api/v1/sessions/{sessionId}/reviews/submit.
type SubmitReviewInput struct {
	RunID          string                 `json:"runId,omitempty" description:"Review run id being completed."`
	Verdict        string                 `json:"verdict,omitempty" description:"Review verdict: approved or changes_requested."`
	Body           string                 `json:"body,omitempty" description:"Review body recorded by AO. Required for changes_requested."`
	Comments       []domain.ReviewFinding `json:"comments,omitempty" description:"Inline comments for a review AO posts."`
	GithubReviewID string                 `json:"githubReviewId,omitempty" description:"Id of the GitHub PR review the reviewer posted itself. Claude Code and Codex reviewers leave it out and AO posts their review."`
	Reviews        []SubmitReviewItem     `json:"reviews,omitempty" description:"Batched review results recorded by one reviewer CLI command."`
	// LiveTest replaces verdict, body and githubReviewId for a live tester.
	LiveTest *domain.LiveTestReport `json:"liveTest,omitempty" description:"A live tester's report. Orchestrator posts it to the pull request and derives the verdict."`
}

// PostReviewInput is the body of POST /api/v1/sessions/{sessionId}/reviews/post.
type PostReviewInput struct {
	Endpoint string           `json:"endpoint" description:"The GitHub API path of the pull request's reviews, as given to gh."`
	Review   PostReviewDetail `json:"review" description:"The review as GitHub's API takes it."`
}

// PostReviewDetail is a review in the shape of GitHub's API.
type PostReviewDetail struct {
	Event    string              `json:"event" description:"Always COMMENT."`
	CommitID string              `json:"commit_id" description:"The reviewed commit."`
	Body     string              `json:"body"`
	Comments []PostReviewComment `json:"comments,omitempty"`
}

// PostReviewComment is one inline comment of a review.
type PostReviewComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side,omitempty" description:"RIGHT or LEFT."`
	Body string `json:"body"`
}

// PostReviewResponse names the posted review.
type PostReviewResponse struct {
	GithubReviewID string `json:"githubReviewId"`
}

// ReviewerCapabilityStatus says whether an agent can enforce one optional
// reviewer permission.
type ReviewerCapabilityStatus struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty" description:"Why the permission is unavailable, for the user."`
}

// ReviewerCapabilitySupport is one agent's answer for each optional permission.
type ReviewerCapabilitySupport struct {
	Harness     domain.ReviewerHarness   `json:"harness"`
	Commands    ReviewerCapabilityStatus `json:"commands" description:"Run only the listed commands."`
	LiveTesting ReviewerCapabilityStatus `json:"liveTesting" description:"Run the app and test it with any command and a browser."`
	Web         ReviewerCapabilityStatus `json:"web" description:"Search and open web pages."`
	MCP         ReviewerCapabilityStatus `json:"mcp" description:"Use connected tools."`
}

// ListReviewerCapabilitiesResponse is the body of GET /api/v1/reviewers/capabilities.
type ListReviewerCapabilitiesResponse struct {
	Reviewers []ReviewerCapabilitySupport `json:"reviewers"`
}

// AutoReviewInspector reads the latest diagnostic auto-review decision for a session.
type AutoReviewInspector interface {
	InspectSession(ctx context.Context, id domain.SessionID) (autoreview.Decision, bool, error)
}

// ReviewsController owns the session-scoped /reviews routes. A nil Svc returns 501.
type ReviewsController struct {
	Svc        reviewsvc.Manager
	AutoReview AutoReviewInspector
}

// Register mounts the review routes on the supplied router.
func (c *ReviewsController) Register(r chi.Router) { //nolint:dupl // route tables share one shape by design; each line is a distinct route
	r.Post("/reviews/{reviewSessionID}/activity", c.activity)
	r.Get("/reviewers/capabilities", c.capabilities)
	r.Get("/sessions/{sessionId}/reviews", c.list)
	r.Post("/sessions/{sessionId}/reviews/trigger", c.trigger)
	r.Post("/sessions/{sessionId}/reviews/rerequest", c.rerequest)
	r.Post("/sessions/{sessionId}/reviews/comments/resolve", c.resolveComment)
	r.Post("/sessions/{sessionId}/reviews/cancel", c.cancel)
	r.Post("/sessions/{sessionId}/reviews/skip", c.skip)
	r.Post("/sessions/{sessionId}/reviews/retry", c.retry)
	r.Post("/sessions/{sessionId}/reviews/release", c.release)
	r.Post("/sessions/{sessionId}/reviews/local/refresh", c.refreshLocal)
	r.Post("/sessions/{sessionId}/reviews/local/publish", c.publishLocal)
	r.Post("/sessions/{sessionId}/reviews/kill", c.kill)
	r.Post("/sessions/{sessionId}/reviews/restore", c.restore)
	r.Post("/sessions/{sessionId}/reviews/switch", c.switchReviewer)
	r.Post("/sessions/{sessionId}/reviews/submit", c.submit)
	r.Post("/sessions/{sessionId}/reviews/post", c.post)
}

func (c *ReviewsController) activity(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/reviews/{reviewSessionID}/activity")
		return
	}
	reviewSessionID := strings.TrimSpace(chi.URLParam(r, "reviewSessionID"))
	if reviewSessionID == "" {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "REVIEW_ACTIVITY_INVALID", "Review session id is required", nil)
		return
	}
	var in SetReviewActivityRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	state := domain.ActivityState(strings.TrimSpace(in.State))
	if state != "" {
		switch state {
		case domain.ActivityActive, domain.ActivityIdle, domain.ActivityWaitingInput, domain.ActivityBlocked, domain.ActivityExited:
		default:
			// Reviewer hooks are best-effort. If a reviewer CLI stops emitting one
			// of AO's known activity states, degrade to a no-op instead of turning
			// review-run polling into a surfaced hook failure.
			state = ""
		}
	}
	agentSessionID := capActivityMeta(domain.SanitizeControlChars(strings.TrimSpace(in.AgentSessionID)))
	if state == "" && agentSessionID == "" {
		envelope.WriteJSON(w, http.StatusOK, SetReviewActivityResponse{OK: true, ReviewSessionID: reviewSessionID})
		return
	}
	if err := c.Svc.ApplyReviewActivitySignal(r.Context(), reviewSessionID, reviewsvc.ActivitySignal{
		Event:          capActivityMeta(domain.SanitizeControlChars(in.Event)),
		State:          state,
		AgentSessionID: agentSessionID,
		LaunchID:       capActivityMeta(domain.SanitizeControlChars(strings.TrimSpace(in.LaunchID))),
	}); err != nil {
		if errors.Is(err, reviewsvc.ErrNotFound) {
			envelope.WriteAPIError(w, r, http.StatusNotFound, "not_found", "REVIEW_NOT_FOUND", "Unknown review session", nil)
			return
		}
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, SetReviewActivityResponse{OK: true, ReviewSessionID: reviewSessionID})
}

func (c *ReviewsController) capabilities(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "GET", "/api/v1/reviewers/capabilities")
		return
	}
	response := ListReviewerCapabilitiesResponse{Reviewers: []ReviewerCapabilitySupport{}}
	for _, harness := range domain.AllReviewerHarnesses {
		support := c.Svc.CapabilitySupport(harness)
		response.Reviewers = append(response.Reviewers, ReviewerCapabilitySupport{
			Harness:     harness,
			Commands:    ReviewerCapabilityStatus(support.Commands),
			LiveTesting: ReviewerCapabilityStatus(support.LiveTesting),
			Web:         ReviewerCapabilityStatus(support.Web),
			MCP:         ReviewerCapabilityStatus(support.MCP),
		})
	}
	envelope.WriteJSON(w, http.StatusOK, response)
}

func (c *ReviewsController) list(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "GET", "/api/v1/sessions/{sessionId}/reviews")
		return
	}
	id := sessionID(r)
	res, err := c.Svc.List(r.Context(), id)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	reviews := res.Reviews
	if reviews == nil {
		reviews = []reviewcore.PRReviewState{}
	}
	runs := res.Runs
	if runs == nil {
		runs = []domain.ReviewRun{}
	}
	resp := reviewsResponse(res, reviews, runs)
	if c.AutoReview != nil {
		if d, ok, err := c.AutoReview.InspectSession(r.Context(), id); err == nil && ok {
			resp.AutoReviewDecision = &AutoReviewDecision{
				Code:        d.Code,
				Reason:      d.Reason,
				IsError:     d.IsError,
				EvaluatedAt: d.EvaluatedAt.UTC().Format(time.RFC3339Nano),
			}
		}
	}
	envelope.WriteJSON(w, http.StatusOK, resp)
}

func (c *ReviewsController) trigger(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/trigger")
		return
	}
	// Body is optional: omitting it runs under the project's configured reviewer.
	var in TriggerReviewRequest
	if err := decodeJSON(r, &in); err != nil && !isEmptyBody(err) {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	res, err := c.Svc.TriggerRequested(r.Context(), sessionID(r), reviewsvc.TriggerRequest{
		Harness:            in.Harness,
		Config:             in.AgentConfig,
		Reviewer:           in.Reviewer,
		RequesterSessionID: in.RequesterSessionID,
		Source:             domain.ReviewTriggerSource(strings.TrimSpace(in.Source)),
		InterfaceMode:      in.InterfaceMode,
		PRURL:              strings.TrimSpace(in.PRURL),
		RejectReviewedHead: in.RejectReviewedHead,
		Rerun:              in.Rerun,
		EnableAutoInject:   in.EnableAutoInject,
	})
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	// 201 when a new pass was started; 200 when an existing run for the same
	// commit was reused.
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	reviews := res.Reviews
	if reviews == nil {
		reviews = []reviewcore.PRReviewState{}
	}
	runs := res.Runs
	if runs == nil {
		runs = []domain.ReviewRun{}
	}
	envelope.WriteJSON(w, status, TriggerReviewResponse{
		ReviewerHandleID:  res.ReviewerHandleID,
		Reviews:           reviews,
		Runs:              runs,
		Created:           res.Created,
		AutoInjectEnabled: res.AutoInjectEnabled,
		ReviewerSurface:   reviewerSurfacePayload(res.ReviewerSurface),
		Queued:            res.Queued,
		Rounds:            roundsPayload(res.Rounds),
	})
}

func (c *ReviewsController) resolveComment(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/comments/resolve")
		return
	}
	var in ResolveReviewCommentRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	if err := c.Svc.ResolveReviewComment(r.Context(), sessionID(r), in.PullRequestURL, in.CommentURL); err != nil {
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, ResolveReviewCommentResponse{OK: true})
}

func (c *ReviewsController) rerequest(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/rerequest")
		return
	}
	var in RequestRereviewRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	if err := c.Svc.RequestRereview(r.Context(), sessionID(r), in.PullRequestURL, in.ReviewerID); err != nil {
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, RequestRereviewResponse{OK: true})
}

func (c *ReviewsController) cancel(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/cancel")
		return
	}
	res, err := c.Svc.Cancel(r.Context(), sessionID(r))
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	reviews := res.Reviews
	if reviews == nil {
		reviews = []reviewcore.PRReviewState{}
	}
	envelope.WriteJSON(w, http.StatusOK, CancelReviewResponse{
		ReviewerHandleID: res.ReviewerHandleID,
		Reviews:          reviews,
	})
}

func (c *ReviewsController) skip(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/skip")
		return
	}
	var in SkipReviewRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	c.writeRounds(w, r, c.Svc.SkipReviewer(r.Context(), sessionID(r), strings.TrimSpace(in.Reviewer), strings.TrimSpace(in.PRURL)))
}

func (c *ReviewsController) retry(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/retry")
		return
	}
	var in RetryReviewRequest
	if err := decodeJSON(r, &in); err != nil && !isEmptyBody(err) {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	c.writeRounds(w, r, c.Svc.RetryReviewers(r.Context(), sessionID(r), strings.TrimSpace(in.Reviewer), strings.TrimSpace(in.PRURL)))
}

func (c *ReviewsController) release(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/release")
		return
	}
	c.writeRounds(w, r, c.Svc.ReleaseFeedback(r.Context(), sessionID(r)))
}

func (c *ReviewsController) refreshLocal(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/local/refresh")
		return
	}
	c.writeRounds(w, r, c.Svc.RefreshLocalReview(r.Context(), sessionID(r)))
}

func (c *ReviewsController) publishLocal(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/local/publish")
		return
	}
	c.writeRounds(w, r, c.Svc.PublishLocalChanges(r.Context(), sessionID(r)))
}

func (c *ReviewsController) writeRounds(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	res, err := c.Svc.List(r.Context(), sessionID(r))
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, reviewsResponse(res, nil, nil))
}

func (c *ReviewsController) kill(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/kill")
		return
	}
	workerID := sessionID(r)
	if err := c.Svc.ArchiveReviewer(r.Context(), workerID); err != nil {
		writeReviewError(w, r, err)
		return
	}
	res, err := c.Svc.List(r.Context(), workerID)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	response := reviewsResponse(res, nil, nil)
	envelope.WriteJSON(w, http.StatusOK, KillReviewResponse{ReviewerHandleID: response.ReviewerHandleID, ReviewerHarness: response.ReviewerHarness, Reviews: response.Reviews, Runs: response.Runs})
}

func (c *ReviewsController) restore(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/restore")
		return
	}
	workerID := sessionID(r)
	if err := c.Svc.RestoreReviewer(r.Context(), workerID); err != nil {
		writeReviewError(w, r, err)
		return
	}
	res, err := c.Svc.List(r.Context(), workerID)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	reviews := res.Reviews
	if reviews == nil {
		reviews = []reviewcore.PRReviewState{}
	}
	runs := res.Runs
	if runs == nil {
		runs = []domain.ReviewRun{}
	}
	envelope.WriteJSON(w, http.StatusOK, RestoreReviewResponse{ReviewerHandleID: res.ReviewerHandleID, ReviewerHarness: res.ReviewerHarness, Reviews: reviews, Runs: runs})
}

func (c *ReviewsController) switchReviewer(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/switch")
		return
	}
	var in SetSessionReviewerRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	res, err := c.Svc.SwitchReviewer(r.Context(), sessionID(r), in.Harness, in.AgentConfig)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, reviewsResponse(res, nil, nil))
}

func reviewsResponse(res reviewcore.SessionReviews, reviews []reviewcore.PRReviewState, runs []domain.ReviewRun) ListReviewsResponse {
	if reviews == nil {
		reviews = res.Reviews
	}
	if reviews == nil {
		reviews = []reviewcore.PRReviewState{}
	}
	if runs == nil {
		runs = res.Runs
	}
	if runs == nil {
		runs = []domain.ReviewRun{}
	}
	return ListReviewsResponse{
		ReviewerHandleID:      res.ReviewerHandleID,
		ReviewerHarness:       res.ReviewerHarness,
		ReviewerActivityState: string(res.ReviewerActivityState),
		Reviews:               reviews,
		Runs:                  runs,
		ReviewerSurface:       reviewerSurfacePayload(res.ReviewerSurface),
		ActiveReviewers:       activeReviewersPayload(res.ActiveReviewers),
		Rounds:                roundsPayload(res.Rounds),
		HeldFeedback:          heldFeedbackPayload(res.HeldFeedback),
		Local:                 res.Local,
	}
}

func roundsPayload(rounds []domain.ReviewRound) []domain.ReviewRound {
	if rounds == nil {
		return []domain.ReviewRound{}
	}
	return rounds
}

func heldFeedbackPayload(held []domain.HeldFeedback) []domain.HeldFeedback {
	if held == nil {
		return []domain.HeldFeedback{}
	}
	return held
}

func activeReviewersPayload(surfaces []domain.ReviewerSurface) []domain.ReviewerSurface {
	if surfaces == nil {
		return []domain.ReviewerSurface{}
	}
	return surfaces
}

func reviewerSurfacePayload(surface domain.ReviewerSurface) *domain.ReviewerSurface {
	if surface.ReviewID == "" {
		return nil
	}
	return &surface
}

func (c *ReviewsController) submit(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/submit")
		return
	}
	var in SubmitReviewInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_BODY", "Invalid request body", nil)
		return
	}
	reviews := make([]reviewsvc.SubmittedReview, 0, len(in.Reviews))
	if len(in.Reviews) > 0 {
		for _, item := range in.Reviews {
			reviews = append(reviews, reviewsvc.SubmittedReview{
				RunID:          item.RunID,
				Verdict:        domain.ReviewVerdict(item.Verdict),
				Body:           item.Body,
				Findings:       item.Comments,
				GithubReviewID: item.GithubReviewID,
			})
		}
	} else {
		reviews = append(reviews, reviewsvc.SubmittedReview{
			RunID:          in.RunID,
			Verdict:        domain.ReviewVerdict(in.Verdict),
			Body:           in.Body,
			Findings:       in.Comments,
			GithubReviewID: in.GithubReviewID,
			LiveTest:       in.LiveTest,
		})
	}
	reviewer, contained, ok := c.containerReviewer(w, r)
	if !ok {
		return
	}
	for _, review := range reviews {
		if contained && review.RunID != reviewer.RunID {
			writeReviewError(w, r, errors.Errorf("%w: review run %q is not yours", reviewsvc.ErrInvalid, review.RunID))
			return
		}
	}
	runs, err := c.Svc.SubmitMany(r.Context(), sessionID(r), reviews)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	first := domain.ReviewRun{}
	if len(runs) > 0 {
		first = runs[0]
	}
	envelope.WriteJSON(w, http.StatusOK, ReviewRunResponse{Review: first, Reviews: runs})
}

// containerReviewer finds the reviewer whose container the request came from.
func (c *ReviewsController) containerReviewer(w http.ResponseWriter, r *http.Request) (reviewer reviewcore.ContainerReviewer, contained, ok bool) {
	container := containerlink.Session(r.RemoteAddr)
	if !box.DockerReview(container) {
		return reviewer, false, true
	}
	reviewer, found, err := c.Svc.ContainerReviewer(domain.SessionID(container))
	if err == nil && !found {
		err = errors.Errorf("%w: this review has ended", reviewsvc.ErrNotFound)
	}
	if err != nil {
		writeReviewError(w, r, err)
	}
	return reviewer, true, err == nil
}

func (c *ReviewsController) post(w http.ResponseWriter, r *http.Request) {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, "POST", "/api/v1/sessions/{sessionId}/reviews/post")
		return
	}
	var in PostReviewInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_BODY", "Invalid request body", nil)
		return
	}
	reviewer, contained, ok := c.containerReviewer(w, r)
	if !ok {
		return
	}
	if !contained {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "REVIEW_POST_FORBIDDEN", "Only a reviewer in a container posts its review this way", nil)
		return
	}
	review := reviewsvc.ContainerReview{Endpoint: in.Endpoint, Event: in.Review.Event, CommitSHA: in.Review.CommitID, Body: in.Review.Body}
	for _, comment := range in.Review.Comments {
		side := comment.Side
		if side == "" {
			side = "RIGHT"
		}
		review.Comments = append(review.Comments, ports.SCMReviewComment{Path: comment.Path, Line: comment.Line, Side: side, Body: comment.Body})
	}
	id, err := c.Svc.PostContainerReview(r.Context(), reviewer, review)
	if err != nil {
		writeReviewError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, PostReviewResponse{GithubReviewID: id})
}

func writeReviewError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, reviewsvc.ErrInvalid):
		envelope.WriteAPIError(w, r, http.StatusUnprocessableEntity, "unprocessable", "REVIEW_INVALID", err.Error(), nil)
	case errors.Is(err, reviewsvc.ErrNotFound):
		envelope.WriteAPIError(w, r, http.StatusNotFound, "not_found", "REVIEW_NOT_FOUND", err.Error(), nil)
	case errors.Is(err, reviewsvc.ErrReviewAlreadyRunning):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "REVIEW_ALREADY_RUNNING", err.Error(), nil)
	case errors.Is(err, reviewsvc.ErrHeadAlreadyReviewed):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "REVIEW_HEAD_ALREADY_REVIEWED", err.Error(), nil)
	case errors.Is(err, reviewsvc.ErrPROwnedElsewhere):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "REVIEW_PR_OWNED_BY_OTHER_SESSION", err.Error(), nil)
	case errors.Is(err, reviewsvc.ErrAgentBinaryNotFound):
		envelope.WriteAPIError(w, r, http.StatusUnprocessableEntity, "unprocessable", "REVIEWER_BINARY_NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ports.ErrChatAuthRequired):
		// Only adapter-written sign-in guidance is shown; other auth errors may
		// wrap provider internals and keep the fixed message.
		message := "The reviewer agent is installed but not authenticated"
		var authErr *ports.ReviewerAuthRequiredError
		if errors.As(err, &authErr) && strings.TrimSpace(authErr.Guidance) != "" {
			message = authErr.Guidance
		}
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "REVIEWER_AUTH_REQUIRED", message, nil)
	case errors.Is(err, ports.ErrDockerUnavailable), errors.Is(err, ports.ErrDockerDiskFull), errors.Is(err, ports.ErrDockerAgentNotReady), errors.Is(err, ports.ErrDockerSetupFailed):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "REVIEWER_CONTAINER_FAILED", err.Error(), nil)
	default:
		envelope.CaptureError(r, err)
		envelope.WriteAPIError(w, r, http.StatusInternalServerError, "internal", "REVIEW_OPERATION_FAILED", "Review operation failed", nil)
	}
}
