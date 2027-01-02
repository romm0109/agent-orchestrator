package specgen

import (
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// connectionsOperations declares how a server is connected to GitLab and the AI.
func connectionsOperations() []operation {
	resps := func(body any) []respUnit {
		return []respUnit{
			{http.StatusOK, body},
			{http.StatusBadRequest, envelope.APIError{}},
			{http.StatusForbidden, envelope.APIError{}},
			{http.StatusConflict, envelope.APIError{}},
			{http.StatusInternalServerError, envelope.APIError{}},
			{http.StatusNotImplemented, envelope.APIError{}},
		}
	}
	return []operation{{
		method: http.MethodGet, path: "/api/v1/server-connections", id: "getServerConnections", tag: "system",
		summary: "Show how a PullCrew server is connected to GitLab and the AI; paired computers only",
		resps:   resps(controllers.ServerConnectionsResponse{}),
	}, {
		method: http.MethodPost, path: "/api/v1/server-connections/check", id: "checkServerConnections", tag: "system",
		summary: "Ask GitLab and the AI whether they accept a token and a key",
		reqBody: controllers.ServerConnectionsRequest{},
		resps:   resps(controllers.ServerConnectionsCheckResponse{}),
	}, {
		method: http.MethodPut, path: "/api/v1/server-connections", id: "saveServerConnections", tag: "system",
		summary: "Check and save a server's connections, then start PullCrew again with them",
		reqBody: controllers.ServerConnectionsRequest{},
		resps:   resps(controllers.ServerConnectionsCheckResponse{}),
	}, {
		method: http.MethodGet, path: "/api/v1/opencode-config", id: "getOpenCodeConfig", tag: "system",
		summary: "Read this computer's OpenCode config file; refused for containers",
		resps:   resps(controllers.OpenCodeConfigResponse{}),
	}, {
		method: http.MethodPut, path: "/api/v1/opencode-config", id: "saveOpenCodeConfig", tag: "system",
		summary: "Check and save this computer's OpenCode config file; refused for containers",
		reqBody: controllers.SaveOpenCodeConfigRequest{},
		resps:   resps(controllers.OpenCodeConfigResponse{}),
	}}
}
