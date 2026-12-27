package controllers

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// DockerController prepares the agents of this computer for Docker mode.
type DockerController struct{ Agents ports.DockerAgents }

// Register adds the Docker mode routes.
func (c *DockerController) Register(r chi.Router) {
	r.Get("/docker/agents", c.list)
	r.Post("/docker/agents/sync", c.sync)
	r.Post("/docker/agents/{agent}/sign-in", c.signIn)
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
