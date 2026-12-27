package plugin

import (
	"cmp"

	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
)

// Observe turns the daemon's change events into plugin events.
func (s *Service) Observe(change cdc.Event) {
	if change.Type != cdc.EventSessionCreated || change.SessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.running) == 0 {
		return
	}
	s.done.Go(func() {
		session, ok, err := s.deps.Store.GetSession(s.ctx, domain.SessionID(change.SessionID))
		if err != nil {
			s.deps.Log.Warn("read worker for plugins", "session", change.SessionID, "err", err)
			return
		}
		if !ok || session.Kind != domain.KindWorker {
			return
		}
		s.Emit(pluginhost.EventWorkerStarted, session.ProjectID, pluginhost.WorkerEvent{
			WorkerID: session.ID, WorkerName: cmp.Or(session.DisplayName, string(session.ID)), ProjectID: session.ProjectID,
		})
	})
}
