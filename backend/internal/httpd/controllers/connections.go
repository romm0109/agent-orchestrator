package controllers

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/requestscope"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/opencodeconfig"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/serverconnections"
)

const maxConfigBytes = 4 << 20

// ServerConnectionsService is the controller-facing contract of a server's connections.
type ServerConnectionsService interface {
	Get() serverconnections.Settings
	Check(ctx context.Context, in serverconnections.Input) serverconnections.Check
	Save(ctx context.Context, in serverconnections.Input) (serverconnections.Check, error)
}

// OpenCodeConfigService is the controller-facing contract of OpenCode's config file.
type OpenCodeConfigService interface {
	Read() (opencodeconfig.File, error)
	Save(ctx context.Context, content, revision string) (opencodeconfig.Saved, error)
}

// ConnectionsController owns the routes that connect a server to GitLab and the AI.
type ConnectionsController struct {
	Server   ServerConnectionsService
	OpenCode OpenCodeConfigService
}

// Register mounts the routes on r.
func (c *ConnectionsController) Register(r chi.Router) {
	r.Get("/server-connections", c.get)
	r.Post("/server-connections/check", c.check)
	r.Put("/server-connections", c.save)
	r.Get("/opencode-config", c.readConfig)
	r.Put("/opencode-config", c.saveConfig)
}

// ServerConnectionsResponse is how a PullCrew server is connected.
type ServerConnectionsResponse struct {
	GitLabAddress         string `json:"gitlabAddress"`
	GitLabTokenSaved      bool   `json:"gitlabTokenSaved"`
	AIAddress             string `json:"aiAddress"`
	AIKeySaved            bool   `json:"aiKeySaved"`
	Model                 string `json:"model" description:"The model agents start with."`
	GitName               string `json:"gitName"`
	GitEmail              string `json:"gitEmail"`
	NpmRegistry           string `json:"npmRegistry" description:"Where packages come from. Empty means the public registry."`
	NpmTokenSaved         bool   `json:"npmTokenSaved"`
	SkipCertificateChecks bool   `json:"skipCertificateChecks"`
	Restarting            bool   `json:"restarting" description:"True from a save until the server has started again."`
}

// ServerConnectionsRequest is what the user entered.
type ServerConnectionsRequest struct {
	GitLabAddress         string `json:"gitlabAddress"`
	GitLabToken           string `json:"gitlabToken,omitempty" description:"Omit to keep the saved one, which only works for the same address."`
	AIAddress             string `json:"aiAddress" description:"A LiteLLM, OpenRouter or any address with OpenAI's API."`
	AIKey                 string `json:"aiKey,omitempty" description:"Omit to keep the saved one, which only works for the same address."`
	Model                 string `json:"model,omitempty" description:"Omit for the first one."`
	GitName               string `json:"gitName,omitempty" description:"Omit for the name of the GitLab account."`
	GitEmail              string `json:"gitEmail,omitempty" description:"Omit for the email of the GitLab account."`
	NpmRegistry           string `json:"npmRegistry,omitempty"`
	NpmToken              string `json:"npmToken,omitempty" description:"Omit to keep the saved one, which only works for the same address."`
	SkipCertificateChecks bool   `json:"skipCertificateChecks,omitempty"`
}

// ServerConnectionsCheckResponse is what GitLab and the AI answered.
type ServerConnectionsCheckResponse struct {
	GitLabProblem serverconnections.Problem `json:"gitlabProblem,omitempty"`
	AIProblem     serverconnections.Problem `json:"aiProblem,omitempty"`
	NpmProblem    serverconnections.Problem `json:"npmProblem,omitempty"`
	GitName       string                    `json:"gitName,omitempty"`
	GitEmail      string                    `json:"gitEmail,omitempty"`
	Models        []string                  `json:"models"`
	Saved         bool                      `json:"saved" description:"True when the server saved them and starts again."`
}

// OpenCodeConfigResponse is OpenCode's config file.
type OpenCodeConfigResponse struct {
	Path     string   `json:"path"`
	Content  string   `json:"content"`
	Revision string   `json:"revision"`
	Ignored  []string `json:"ignored,omitempty" description:"Settings that OpenCode does not use, after a save."`
}

// SaveOpenCodeConfigRequest replaces OpenCode's config file.
type SaveOpenCodeConfigRequest struct {
	Content  string `json:"content"`
	Revision string `json:"revision" description:"The revision that was read."`
}

func (r ServerConnectionsRequest) input() serverconnections.Input {
	return serverconnections.Input(r)
}

func serverConnectionsCheck(check serverconnections.Check, saved bool) ServerConnectionsCheckResponse {
	if check.Models == nil {
		check.Models = []string{}
	}
	return ServerConnectionsCheckResponse{
		GitLabProblem: check.GitLabProblem, AIProblem: check.AIProblem, NpmProblem: check.NpmProblem,
		GitName: check.GitName, GitEmail: check.GitEmail, Models: check.Models, Saved: saved,
	}
}

// mayConnect keeps the server's connections to paired computers, so no agent can change them.
func (c *ConnectionsController) mayConnect(w http.ResponseWriter, r *http.Request) bool {
	if c.Server == nil {
		apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
		return false
	}
	if !requestscope.IsLAN(r.Context()) {
		envelope.WriteError(w, r, apierr.Forbidden("PAIRED_COMPUTER_ONLY", "Only a paired computer can change these"))
		return false
	}
	return true
}

func readJSON(w http.ResponseWriter, r *http.Request, in any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigBytes)
	if err := decodeJSON(r, in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return false
	}
	return true
}

func (c *ConnectionsController) get(w http.ResponseWriter, r *http.Request) {
	if c.mayConnect(w, r) {
		envelope.WriteJSON(w, http.StatusOK, ServerConnectionsResponse(c.Server.Get()))
	}
}

func (c *ConnectionsController) check(w http.ResponseWriter, r *http.Request) {
	var in ServerConnectionsRequest
	if c.mayConnect(w, r) && readJSON(w, r, &in) {
		envelope.WriteJSON(w, http.StatusOK, serverConnectionsCheck(c.Server.Check(r.Context(), in.input()), false))
	}
}

func (c *ConnectionsController) save(w http.ResponseWriter, r *http.Request) {
	var in ServerConnectionsRequest
	if !c.mayConnect(w, r) || !readJSON(w, r, &in) {
		return
	}
	check, err := c.Server.Save(r.Context(), in.input())
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, serverConnectionsCheck(check, check.OK()))
}

// mayConfigure refuses containers: the file can name programs that run outside them.
func (c *ConnectionsController) mayConfigure(w http.ResponseWriter, r *http.Request) bool {
	if c.OpenCode == nil {
		apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
		return false
	}
	if containerlink.FromContainer(r.RemoteAddr) {
		envelope.WriteError(w, r, apierr.Forbidden("CONTAINER_FORBIDDEN", "A container cannot read or change this computer's OpenCode config"))
		return false
	}
	return true
}

func (c *ConnectionsController) readConfig(w http.ResponseWriter, r *http.Request) {
	if !c.mayConfigure(w, r) {
		return
	}
	file, err := c.OpenCode.Read()
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, OpenCodeConfigResponse{Path: file.Path, Content: file.Content, Revision: file.Revision})
}

func (c *ConnectionsController) saveConfig(w http.ResponseWriter, r *http.Request) {
	var in SaveOpenCodeConfigRequest
	if !c.mayConfigure(w, r) || !readJSON(w, r, &in) {
		return
	}
	saved, err := c.OpenCode.Save(r.Context(), in.Content, in.Revision)
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, http.StatusOK, OpenCodeConfigResponse{Path: saved.Path, Content: saved.Content, Revision: saved.Revision, Ignored: saved.Ignored})
}
