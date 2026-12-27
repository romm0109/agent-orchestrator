package controllers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/dockersetup"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/shellterm"
)

// Shorter than a request's time limit; the start goes on without the request.
const dockerServicesWait = 45 * time.Second

// DockerSetupService is the controller-facing Docker setup contract.
type DockerSetupService interface {
	Get(ctx context.Context, id domain.ProjectID) (dockersetup.Status, error)
	Try(ctx context.Context, id domain.ProjectID, setup []byte) (domain.DockerTry, error)
	Propose(ctx context.Context, id domain.ProjectID, by domain.SessionID, setup []byte) (dockersetup.Status, error)
	Approve(ctx context.Context, id domain.ProjectID, digest string) (dockersetup.Status, error)
	Decline(ctx context.Context, id domain.ProjectID, digest string) (dockersetup.Status, error)
	Write(ctx context.Context, id domain.ProjectID, harness domain.AgentHarness, change string) (domain.Session, error)
	Usage(ctx context.Context) (ports.DockerStatus, error)
	Clean(ctx context.Context, clean ports.DockerClean) ([]ports.DockerRemovable, error)
	UseWorktree(ctx context.Context, id domain.SessionID) (domain.Session, error)
	StartServices(ctx context.Context, id domain.SessionID, reset bool) (ports.ContainerApps, error)
}

// DockerSignInOpener opens a terminal that signs an agent in for containers only.
type DockerSignInOpener func(ctx context.Context, agent domain.AgentHarness) (shellterm.ShellTerminal, error)

// DockerController owns the project Docker setup routes.
type DockerController struct {
	Svc    DockerSetupService
	Agents ports.DockerAgents
	SignIn DockerSignInOpener
	HostID string
}

// Register mounts the Docker setup routes on r.
//
//nolint:dupl // a route table is not shared logic
func (c *DockerController) Register(r chi.Router) {
	r.Get("/projects/{id}/docker-setup", c.get)
	r.Post("/projects/{id}/docker-setup/try", c.try)
	r.Post("/projects/{id}/docker-setup/propose", c.propose)
	r.Post("/projects/{id}/docker-setup/approve", c.approve)
	r.Post("/projects/{id}/docker-setup/decline", c.decline)
	r.Post("/projects/{id}/docker-setup/write", c.write)
	r.Post("/sessions/{sessionId}/docker-services", c.services)
	r.Post("/sessions/{sessionId}/docker-worktree", c.worktree)
	r.Get("/docker/status", c.status)
	r.Post("/docker/clean", c.clean)
	r.Get("/docker/agents", c.list)
	r.Post("/docker/agents/sync", c.sync)
	r.Post("/docker/agents/{agent}/sign-in", c.signIn)
	r.Post("/docker/agents/{agent}/sign-in/terminal", c.signInTerminal)
}

// DockerSetupRequest carries a setup to try or propose.
type DockerSetupRequest struct {
	Setup json.RawMessage `json:"setup" description:"A Docker setup. Fields that are not part of its format are refused."`
}

// DockerSetupAnswerRequest names the proposal that the user read.
type DockerSetupAnswerRequest struct {
	Digest string `json:"digest"`
}

// WriteDockerSetupRequest starts an agent that writes the setup.
type WriteDockerSetupRequest struct {
	Harness domain.AgentHarness `json:"harness,omitempty" description:"Omit for the project's worker agent."`
	Change  string              `json:"change,omitempty" description:"What to change in the approved setup."`
}

// StartDockerServicesRequest starts the services of a worker's container.
type StartDockerServicesRequest struct {
	Reset bool `json:"reset,omitempty" description:"Delete the data first, so the sample data is loaded again."`
}

// CleanDockerRequest says what to remove besides leftovers, old images and old copies of Orchestrator.
type CleanDockerRequest struct {
	Images bool `json:"images,omitempty" description:"Also remove recent images that no worker uses; the next worker builds them again."`
	Logins bool `json:"logins,omitempty" description:"Also remove copied logins that no running container uses. A worker copies its login again when it starts."`
}

// CleanDockerResponse says what was removed.
type CleanDockerResponse struct {
	Removed []ports.DockerRemovable `json:"removed"`
}

// DockerServicesResponse says how the start of the services went.
type DockerServicesResponse struct {
	Ready bool   `json:"ready" description:"False while the start goes on; send the request again to wait for it."`
	Step  string `json:"step,omitempty"`
}

// ProposedDockerSetup is a setup that waits for the user.
type ProposedDockerSetup struct {
	Setup      domain.DockerSetup `json:"setup"`
	Digest     string             `json:"digest"`
	SessionID  domain.SessionID   `json:"sessionId,omitempty" description:"The session whose agent proposed it."`
	ProposedAt time.Time          `json:"proposedAt"`
}

// ApprovedDockerSetup is the setup that new containers run.
type ApprovedDockerSetup struct {
	Setup      domain.DockerSetup `json:"setup"`
	Digest     string             `json:"digest"`
	ApprovedAt time.Time          `json:"approvedAt"`
}

// DockerSetupResponse is a project's Docker setup.
type DockerSetupResponse struct {
	Enabled          bool                 `json:"enabled" description:"Whether new workers of the project start in containers."`
	Approved         *ApprovedDockerSetup `json:"approved,omitempty"`
	Proposed         *ProposedDockerSetup `json:"proposed,omitempty"`
	Try              *domain.DockerTry    `json:"try,omitempty" description:"The running or last try-out. Its digest names the setup it tried."`
	SuggestedWorkers int                  `json:"suggestedWorkers,omitempty" description:"How many workers fit in Docker's memory, when the project has no limit."`
}

func dockerSetupResponse(status dockersetup.Status) DockerSetupResponse {
	out := DockerSetupResponse{Enabled: status.Enabled, Try: status.Try, SuggestedWorkers: status.SuggestedWorkers}
	if status.Approved != nil {
		out.Approved = &ApprovedDockerSetup{Setup: *status.Approved, Digest: status.Approved.Digest(), ApprovedAt: status.ApprovedAt}
	}
	if status.Proposed != nil {
		out.Proposed = &ProposedDockerSetup{Setup: *status.Proposed, Digest: status.Proposed.Digest(), SessionID: status.ProposedBy, ProposedAt: status.ProposedAt}
	}
	return out
}

func writeDockerSetup(w http.ResponseWriter, r *http.Request, status dockersetup.Status, err error) {
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, dockerSetupResponse(status))
}

func (c *DockerController) ready(w http.ResponseWriter, r *http.Request, in any) bool {
	if c.Svc == nil {
		apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
		return false
	}
	if in == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4*domain.MaxDockerSetupBytes)
	if err := decodeJSON(r, in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return false
	}
	return true
}

func dockerProject(r *http.Request) domain.ProjectID { return domain.ProjectID(chi.URLParam(r, "id")) }

func (c *DockerController) get(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w, r, nil) {
		return
	}
	status, err := c.Svc.Get(r.Context(), dockerProject(r))
	writeDockerSetup(w, r, status, err)
}

func (c *DockerController) try(w http.ResponseWriter, r *http.Request) {
	var in DockerSetupRequest
	if !c.ready(w, r, &in) {
		return
	}
	try, err := c.Svc.Try(r.Context(), dockerProject(r), in.Setup)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusAccepted, try)
}

func (c *DockerController) propose(w http.ResponseWriter, r *http.Request) {
	var in DockerSetupRequest
	if !c.ready(w, r, &in) {
		return
	}
	status, err := c.Svc.Propose(r.Context(), dockerProject(r), domain.SessionID(caller.From(r.Context())), in.Setup)
	writeDockerSetup(w, r, status, err)
}

func (c *DockerController) approve(w http.ResponseWriter, r *http.Request) {
	var in DockerSetupAnswerRequest
	if !c.ready(w, r, &in) || !userAnswersDocker(w, r) {
		return
	}
	status, err := c.Svc.Approve(r.Context(), dockerProject(r), in.Digest)
	writeDockerSetup(w, r, status, err)
}

func (c *DockerController) decline(w http.ResponseWriter, r *http.Request) {
	var in DockerSetupAnswerRequest
	if !c.ready(w, r, &in) || !userAnswersDocker(w, r) {
		return
	}
	status, err := c.Svc.Decline(r.Context(), dockerProject(r), in.Digest)
	writeDockerSetup(w, r, status, err)
}

func userAnswersDocker(w http.ResponseWriter, r *http.Request) bool {
	if caller.From(r.Context()) == "" && !containerlink.FromContainer(r.RemoteAddr) {
		return true
	}
	envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "DOCKER_SETUP_USER_ONLY", "Only the user can approve or decline a Docker setup", nil)
	return false
}

func (c *DockerController) write(w http.ResponseWriter, r *http.Request) {
	var in WriteDockerSetupRequest
	if !c.ready(w, r, &in) {
		return
	}
	session, err := c.Svc.Write(r.Context(), dockerProject(r), in.Harness, in.Change)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusCreated, SessionResponse{Session: sessionView(r, c.HostID, session)})
}

func (c *DockerController) status(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w, r, nil) {
		return
	}
	status, err := c.Svc.Usage(r.Context())
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, status)
}

func (c *DockerController) clean(w http.ResponseWriter, r *http.Request) {
	var in CleanDockerRequest
	if !c.ready(w, r, &in) {
		return
	}
	if containerlink.FromContainer(r.RemoteAddr) {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "DOCKER_CLEAN_FROM_CONTAINER", "A worker in a container cannot clean up Docker on this computer", nil)
		return
	}
	removed, err := c.Svc.Clean(r.Context(), ports.DockerClean{Images: in.Images, Logins: in.Logins})
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, CleanDockerResponse{Removed: removed})
}

func (c *DockerController) worktree(w http.ResponseWriter, r *http.Request) {
	if !c.ready(w, r, nil) {
		return
	}
	if caller.From(r.Context()) != "" || containerlink.FromContainer(r.RemoteAddr) {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "DOCKER_WORKTREE_USER_ONLY", "Only the user can start a Docker mode worker in a worktree instead", nil)
		return
	}
	session, err := c.Svc.UseWorktree(r.Context(), sessionID(r))
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, SessionResponse{Session: sessionView(r, c.HostID, session)})
}

func (c *DockerController) services(w http.ResponseWriter, r *http.Request) {
	var in StartDockerServicesRequest
	if !c.ready(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dockerServicesWait)
	defer cancel()
	started, err := c.Svc.StartServices(ctx, sessionID(r), in.Reset)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, DockerServicesResponse{Ready: started.Step == "", Step: started.Step})
}

func (c *DockerController) available(w http.ResponseWriter, r *http.Request) bool {
	if c.Agents == nil {
		envelope.WriteAPIError(w, r, http.StatusNotImplemented, "not_implemented", "DOCKER_UNAVAILABLE", "Docker mode is not available in this daemon", nil)
	}
	return c.Agents != nil
}

func (c *DockerController) list(w http.ResponseWriter, r *http.Request) {
	if !c.available(w, r) {
		return
	}
	report, err := c.Agents.AgentReport()
	c.reply(w, r, http.StatusOK, report, err)
}

func (c *DockerController) sync(w http.ResponseWriter, r *http.Request) {
	if !c.available(w, r) {
		return
	}
	var body SyncDockerAgentsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Body must be valid JSON", nil)
		return
	}
	report, err := c.Agents.SyncAgents(r.Context(), body.Agents)
	c.reply(w, r, http.StatusAccepted, report, err)
}

func (c *DockerController) reply(w http.ResponseWriter, r *http.Request, status int, report ports.DockerAgentReport, err error) {
	if err != nil {
		writeDockerError(w, r, err)
		return
	}
	envelope.WriteJSON(w, status, DockerAgentsResponse{
		Running: report.Running, Error: report.Error,
		Pending: append([]domain.AgentHarness{}, report.Pending...), Agents: append([]ports.DockerAgent{}, report.Agents...),
	})
}

func (c *DockerController) signIn(w http.ResponseWriter, r *http.Request) {
	if !c.available(w, r) {
		return
	}
	command, err := c.Agents.SignInCommand(r.Context(), domain.AgentHarness(chi.URLParam(r, "agent")))
	if err != nil {
		writeDockerError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, DockerSignInResponse{Command: command})
}

func (c *DockerController) signInTerminal(w http.ResponseWriter, r *http.Request) {
	if c.SignIn == nil {
		apispec.NotImplemented(w, r, http.MethodPost, "/api/v1/docker/agents/{agent}/sign-in/terminal")
		return
	}
	if caller.From(r.Context()) != "" || containerlink.FromContainer(r.RemoteAddr) {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "DOCKER_SIGN_IN_USER_ONLY", "Only the user can sign an agent in", nil)
		return
	}
	agent := domain.AgentHarness(chi.URLParam(r, "agent"))
	if !agent.IsKnown() {
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "DOCKER_AGENT_NOT_READY", ports.ErrDockerAgentNotReady.Error(), nil)
		return
	}
	terminal, err := c.SignIn(r.Context(), agent)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusCreated, ShellTerminalEnvelope{ShellTerminal: shellTerminalResponse(terminal)})
}

func writeDockerError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ports.ErrDockerUnavailable):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "DOCKER_UNAVAILABLE", ports.ErrDockerUnavailable.Error(), nil)
	case errors.Is(err, ports.ErrDockerAgentNotReady):
		envelope.WriteAPIError(w, r, http.StatusConflict, "conflict", "DOCKER_AGENT_NOT_READY", err.Error(), nil)
	default:
		envelope.WriteError(w, r, err)
	}
}
