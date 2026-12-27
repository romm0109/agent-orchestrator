package github

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

var _ ports.SCMReviewPoster = (*Provider)(nil)

type reviewPostComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}

// PostReview posts a COMMENT review. GitHub refuses APPROVE and
// REQUEST_CHANGES on the signed-in account's own pull request.
func (p *Provider) PostReview(ctx context.Context, request ports.SCMReviewPostRequest) (string, error) {
	if p == nil || p.client == nil {
		return "", errors.Errorf("github scm: review poster is not configured")
	}
	if request.PR.Number <= 0 || strings.TrimSpace(request.PR.Repo.Owner) == "" || strings.TrimSpace(request.PR.Repo.Name) == "" {
		return "", errors.Errorf("github scm: invalid pull request reference")
	}
	if strings.TrimSpace(request.CommitSHA) == "" || strings.TrimSpace(request.Body) == "" {
		return "", errors.Errorf("github scm: a review needs a commit and a body")
	}
	payload := struct {
		Event    string              `json:"event"`
		CommitID string              `json:"commit_id"`
		Body     string              `json:"body"`
		Comments []reviewPostComment `json:"comments,omitempty"`
	}{Event: "COMMENT", CommitID: request.CommitSHA, Body: request.Body}
	for _, comment := range request.Comments {
		payload.Comments = append(payload.Comments, reviewPostComment(comment))
	}
	resp, err := p.client.doREST(ctx, http.MethodPost,
		repoPath(request.PR.Repo.Owner, request.PR.Repo.Name, "pulls", strconv.Itoa(request.PR.Number), "reviews"), nil, payload)
	if err != nil {
		return "", mapMutationStatus(resp.StatusCode, err)
	}
	var result struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		return "", errors.Errorf("github scm: decode review response: %w", err)
	}
	if result.ID <= 0 {
		return "", errors.Errorf("github scm: review response missing id")
	}
	return strconv.FormatInt(result.ID, 10), nil
}
