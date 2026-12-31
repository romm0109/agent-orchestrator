package store

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListMissions returns a project's missions with their workers, in board order.
func (s *Store) ListMissions(ctx context.Context, project domain.ProjectID) ([]domain.Mission, error) {
	rows, err := s.qr.ListMissions(ctx, string(project))
	if err != nil {
		return nil, errors.Errorf("list missions: %w", err)
	}
	links, err := s.qr.ListMissionWorkers(ctx, string(project))
	if err != nil {
		return nil, errors.Errorf("list mission workers: %w", err)
	}
	workers := map[string][]domain.SessionID{}
	for _, link := range links {
		workers[link.MissionID] = append(workers[link.MissionID], domain.SessionID(link.SessionID))
	}
	out := make([]domain.Mission, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.Mission{
			ID: row.ID, ProjectID: domain.ProjectID(row.ProjectID), Title: row.Title, Details: row.Details,
			Assignee: domain.MissionAssignee(row.Assignee), CreatedBy: domain.MissionCreator(row.CreatedBy), Reason: row.Reason,
			State: domain.MissionState(row.State), Position: row.Position,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, DoneAt: nullTimeToTime(row.DoneAt), Workers: workers[row.ID],
		})
	}
	return out, nil
}

// AddMission saves a new mission.
func (s *Store) AddMission(ctx context.Context, m domain.Mission) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.InsertMission(ctx, gen.InsertMissionParams{
		ID: m.ID, ProjectID: string(m.ProjectID), Title: m.Title, Details: m.Details, Assignee: string(m.Assignee), CreatedBy: string(m.CreatedBy),
		Reason: m.Reason, State: string(m.State), Position: m.Position, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	})
}

// UpdateMission replaces what the user can change about a mission.
func (s *Store) UpdateMission(ctx context.Context, m domain.Mission) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.UpdateMission(ctx, gen.UpdateMissionParams{
		Title: m.Title, Details: m.Details, Assignee: string(m.Assignee), State: string(m.State), Position: m.Position,
		UpdatedAt: m.UpdatedAt, DoneAt: timeToNullTime(m.DoneAt), ID: m.ID,
	})
}

// OrderMissions puts missions in the given order.
func (s *Store) OrderMissions(ctx context.Context, ids []string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "order missions", func(q *gen.Queries) error {
		for i, id := range ids {
			if err := q.SetMissionPosition(ctx, gen.SetMissionPositionParams{Position: int64(i), ID: id}); err != nil {
				return err
			}
		}
		return nil
	})
}

// FinishMission marks a mission done if it is still in progress.
func (s *Store) FinishMission(ctx context.Context, id string, at time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.FinishMission(ctx, gen.FinishMissionParams{DoneAt: timeToNullTime(at), UpdatedAt: at, ID: id})
}

// AddMissionWorker links a worker to a mission.
func (s *Store) AddMissionWorker(ctx context.Context, id string, session domain.SessionID, at time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.AddMissionWorker(ctx, gen.AddMissionWorkerParams{MissionID: id, SessionID: string(session), AddedAt: at})
}
