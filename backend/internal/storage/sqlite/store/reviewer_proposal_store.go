package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// InsertReviewerProposal saves a change that waits for the user.
func (s *Store) InsertReviewerProposal(ctx context.Context, p domain.ReviewerProposal) error {
	change, err := json.Marshal(p.Change)
	if err != nil {
		return errors.Errorf("encode reviewer proposal: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.InsertReviewerProposal(ctx, gen.InsertReviewerProposalParams{
		ID: p.ID, SessionID: p.SessionID, ProjectID: p.ProjectID, Change: string(change), CreatedAt: p.CreatedAt,
	})
}

// GetReviewerProposal returns one proposal, ok=false if none.
func (s *Store) GetReviewerProposal(ctx context.Context, id string) (domain.ReviewerProposal, bool, error) {
	row, err := s.qr.GetReviewerProposal(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ReviewerProposal{}, false, nil
	}
	if err != nil {
		return domain.ReviewerProposal{}, false, errors.Errorf("get reviewer proposal %s: %w", id, err)
	}
	p, err := reviewerProposalFromRow(row)
	return p, err == nil, err
}

// ListPendingReviewerProposals returns the proposals the user has not answered, oldest first.
func (s *Store) ListPendingReviewerProposals(ctx context.Context) ([]domain.ReviewerProposal, error) {
	rows, err := s.qr.ListPendingReviewerProposals(ctx)
	if err != nil {
		return nil, errors.Errorf("list reviewer proposals: %w", err)
	}
	out := make([]domain.ReviewerProposal, 0, len(rows))
	for _, row := range rows {
		p, err := reviewerProposalFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// AnswerReviewerProposal moves a proposal from one state to another, reporting
// false when it was no longer in the first.
func (s *Store) AnswerReviewerProposal(ctx context.Context, id string, from, to domain.ReviewerProposalState, reviewerID string, at time.Time) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.AnswerReviewerProposal(ctx, gen.AnswerReviewerProposalParams{
		State: to, ReviewerID: reviewerID, AnsweredAt: sql.NullTime{Time: at, Valid: to != domain.ReviewerProposalPending}, ID: id, Was: from,
	})
	return n > 0, err
}

func reviewerProposalFromRow(r gen.ReviewerProposal) (domain.ReviewerProposal, error) {
	p := domain.ReviewerProposal{
		ID: r.ID, SessionID: r.SessionID, ProjectID: r.ProjectID, State: r.State, ReviewerID: r.ReviewerID, CreatedAt: r.CreatedAt,
	}
	if err := json.Unmarshal([]byte(r.Change), &p.Change); err != nil {
		return domain.ReviewerProposal{}, errors.Errorf("decode reviewer proposal %s: %w", r.ID, err)
	}
	return p, nil
}
