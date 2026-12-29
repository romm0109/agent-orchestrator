package store

import (
	"context"
	"database/sql"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListLocalChanges returns a worker's local changes as they were last captured.
func (s *Store) ListLocalChanges(ctx context.Context, id domain.SessionID) ([]domain.LocalChange, error) {
	rows, err := s.qr.ListLocalChanges(ctx, string(id))
	if err != nil {
		return nil, errors.Errorf("list local changes of %s: %w", id, err)
	}
	out := make([]domain.LocalChange, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.LocalChange{
			SessionID: id, Repo: row.Repo, Folder: row.Folder, HeadSHA: row.HeadSha, TreeSHA: row.TreeSha, BaseSHA: row.BaseSha,
			CommitSHA: row.CommitSha, Committed: row.Committed, Branch: row.Branch, CapturedAt: row.CapturedAt,
		})
	}
	return out, nil
}

// ReplaceLocalChanges stores a worker's newly captured local changes.
func (s *Store) ReplaceLocalChanges(ctx context.Context, id domain.SessionID, changes []domain.LocalChange) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "replace local changes", func(q *gen.Queries) error {
		if err := q.DeleteLocalChanges(ctx, string(id)); err != nil {
			return err
		}
		for _, c := range changes {
			if err := q.InsertLocalChange(ctx, gen.InsertLocalChangeParams{
				SessionID: string(id), Repo: c.Repo, Folder: c.Folder, HeadSha: c.HeadSHA, TreeSha: c.TreeSHA, BaseSha: c.BaseSHA,
				CommitSha: c.CommitSHA, Committed: c.Committed, Branch: c.Branch, CapturedAt: c.CapturedAt.UTC(),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetLocalReviewProgress returns where a worker's local reviews stand; a worker without any has an empty one.
func (s *Store) GetLocalReviewProgress(ctx context.Context, id domain.SessionID) (domain.LocalReviewProgress, error) {
	row, err := s.qr.GetLocalReviewProgress(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LocalReviewProgress{SessionID: id}, nil
	}
	if err != nil {
		return domain.LocalReviewProgress{}, errors.Errorf("get local review progress of %s: %w", id, err)
	}
	return domain.LocalReviewProgress{
		SessionID: id, Fixes: int(row.Fixes), Granted: row.Granted, StuckAt: timeFromNull(row.StuckAt),
		StuckOn: row.StuckOn, ApprovedOn: row.ApprovedOn, PublishedOn: row.PublishedOn,
	}, nil
}

// PutLocalReviewProgress stores where a worker's local reviews stand.
func (s *Store) PutLocalReviewProgress(ctx context.Context, p domain.LocalReviewProgress) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.PutLocalReviewProgress(ctx, gen.PutLocalReviewProgressParams{
		SessionID: string(p.SessionID), Fixes: int64(p.Fixes), Granted: p.Granted, StuckAt: timeToNullTime(p.StuckAt.UTC()),
		StuckOn: p.StuckOn, ApprovedOn: p.ApprovedOn, PublishedOn: p.PublishedOn,
	}); err != nil {
		return errors.Errorf("record local review progress of %s: %w", p.SessionID, err)
	}
	return nil
}
