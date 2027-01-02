package controllers

import (
	"context"
	"net/http"

	"github.com/aoagents/agent-orchestrator/backend/internal/access"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
)

// PageRequests shows a chat what the user sent workers from the pages beside it.
type PageRequests interface {
	Record(ctx context.Context, viewer domain.SessionID, request domain.PageRequest) error
}

// RecordPageRequestRequest is what the user marked and sent in one go.
type RecordPageRequestRequest struct {
	ID      string                    `json:"id" minLength:"1" maxLength:"100" description:"Names the request, so a retry does not show it twice."`
	Workers []RecordPageRequestWorker `json:"workers" minItems:"1" maxItems:"4"`
}

// RecordPageRequestWorker is one worker's part of it.
type RecordPageRequestWorker struct {
	SessionID domain.SessionID           `json:"sessionId"`
	Changes   []domain.PageRequestChange `json:"changes" minItems:"1" maxItems:"100"`
}

func (c *SessionsController) recordPageRequest(w http.ResponseWriter, r *http.Request) {
	if c.PageRequests == nil {
		apispec.NotImplemented(w, r, r.Method, "/api/v1/sessions/{sessionId}/page-requests")
		return
	}
	kind := access.CallerFrom(r.Context()).Kind
	if containerlink.FromContainer(r.RemoteAddr) || fromAgent(r) || kind == access.CallerSession || kind == access.CallerToken {
		envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "PAGE_REQUEST_USER_ONLY", "Only the user sends requests from a page", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSendBodyBytes)
	var in RecordPageRequestRequest
	if err := decodeJSON(r, &in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return
	}
	request := domain.PageRequest{ID: in.ID}
	for _, worker := range in.Workers {
		request.Workers = append(request.Workers, domain.PageRequestWorker{SessionID: worker.SessionID, Changes: worker.Changes})
	}
	if err := c.PageRequests.Record(r.Context(), sessionID(r), request); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
