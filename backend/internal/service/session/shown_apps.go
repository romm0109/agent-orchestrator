package session

import (
	"context"
	"fmt"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

type shownAppsStore interface {
	SetSessionShownApps(ctx context.Context, id domain.SessionID, shown []domain.SessionID) error
	ListSessionShownApps(ctx context.Context) (map[domain.SessionID]domain.ShownApps, error)
}

// ShowApps opens the apps of Docker mode workers beside a session's chat, in
// place of those shown before. None closes them.
func (s *Service) ShowApps(ctx context.Context, viewer domain.SessionID, workers []domain.SessionID) (domain.Session, error) {
	store, ok := s.store.(shownAppsStore)
	if !ok {
		return domain.Session{}, errors.New("this store keeps no shown apps")
	}
	session, err := s.Get(ctx, viewer)
	if err != nil {
		return domain.Session{}, err
	}
	shown := make([]domain.SessionID, 0, len(workers))
	for _, id := range workers {
		if slices.Contains(shown, id) {
			continue
		}
		worker, err := s.Get(ctx, id)
		switch {
		case err != nil:
			return domain.Session{}, err
		case id == viewer || worker.Kind != domain.KindWorker || worker.ProjectID != session.ProjectID:
			return domain.Session{}, apierr.Invalid("SHOWN_APP_NOT_A_WORKER", fmt.Sprintf("%s is not a worker of this session's project", id), nil)
		case worker.IsTerminated:
			return domain.Session{}, apierr.Conflict("SESSION_TERMINATED", fmt.Sprintf("%s has ended", id), nil)
		case !worker.RunsInDocker:
			return domain.Session{}, apierr.Conflict("SESSION_NOT_IN_DOCKER", fmt.Sprintf("%s does not run in a container, so only it can open its app, with `ao preview`", id), nil)
		}
		shown = append(shown, id)
	}
	if len(shown) > domain.MaxShownApps {
		return domain.Session{}, apierr.Invalid("TOO_MANY_SHOWN_APPS", fmt.Sprintf("At most %d apps fit side by side", domain.MaxShownApps), nil)
	}
	if len(shown) == 0 && session.ShownApps == nil {
		return session, nil
	}
	if err := store.SetSessionShownApps(ctx, viewer, shown); err != nil {
		return domain.Session{}, err
	}
	return s.Get(ctx, viewer)
}

func (s *Service) shownApps(ctx context.Context) map[domain.SessionID]domain.ShownApps {
	store, ok := s.store.(shownAppsStore)
	if !ok {
		return nil
	}
	shown, err := store.ListSessionShownApps(ctx)
	if err != nil && s.logger != nil {
		s.logger.Warn("list the apps shown in sessions", "err", err)
	}
	return shown
}

func presentShownApps(shown domain.ShownApps) *domain.ShownApps {
	if len(shown.Sessions) == 0 {
		return nil
	}
	return &shown
}
