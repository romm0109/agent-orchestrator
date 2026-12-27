package chat

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// SetStoppedContainerCheck reports the chats whose container is stopped. Opening one does not start it; a message does.
func (s *Service) SetStoppedContainerCheck(check func(context.Context, domain.SessionID) bool) {
	s.stoppedContainer = check
}

// HibernateChatForContainer stops a provider that was idle for minIdle, even while the user views it, so its container can stop.
func (s *Service) HibernateChatForContainer(ctx context.Context, id domain.SessionID, minIdle time.Duration) (bool, error) {
	return s.hibernateChat(ctx, id, hibernateOptions{container: true, minIdle: minIdle, ignoreViews: true})
}

// SettleStoppedChat ends the turn that a stopped container interrupted and keeps the queued messages.
func (s *Service) SettleStoppedChat(ctx context.Context, id domain.SessionID) error {
	store, ok := s.store.(interface {
		SettleStoppedTurns(ctx context.Context, session domain.SessionID, conversationID string, now time.Time) error
	})
	if !ok || s.HasLiveChatController(id) {
		return nil
	}
	conversation, err := s.store.ConversationForSession(ctx, id)
	if err != nil {
		return err
	}
	return store.SettleStoppedTurns(ctx, id, conversation.ID, s.now())
}

// WakeChat starts a stopped provider in the background and sends its queued messages.
func (s *Service) WakeChat(id domain.SessionID) { s.startBackgroundWake(id) }

// HasQueuedTurn reports a message that waits for the provider.
func (s *Service) HasQueuedTurn(ctx context.Context, id domain.SessionID) bool {
	conversation, err := s.store.ConversationForSession(ctx, id)
	if err != nil {
		return false
	}
	_, err = s.store.NextQueuedTurn(ctx, conversation.ID)
	return err == nil
}

// ParkSides stops the session's side chats until they are next opened. It reports false when one is working.
func (s *Service) ParkSides(ctx context.Context, id domain.SessionID) bool {
	if s.sides == nil {
		return true
	}
	m := s.sides
	m.mu.Lock()
	var parked []*sideRuntime
	for _, runtime := range m.runtimes {
		if runtime.side.SessionID != id {
			continue
		}
		runtime.mu.Lock()
		busy := runtime.activeTurnID != "" || runtime.compacting || runtime.endpointRefreshing
		runtime.mu.Unlock()
		if busy || m.hasQueuedTurn(runtime.side.ID) {
			m.mu.Unlock()
			return false
		}
		parked = append(parked, runtime)
	}
	for _, runtime := range parked {
		delete(m.runtimes, runtime.side.ID)
	}
	m.mu.Unlock()
	for _, runtime := range parked {
		runtime.cancel()
		if err := runtime.conv.Close(); err != nil {
			s.log.Warn("side detach failed", "side", runtime.side.ID, "error", err)
		}
		if s.stopProviderHost == nil {
			continue
		}
		if err := s.stopProviderHost(ctx, domain.SessionID(runtime.side.ProviderHostID)); err != nil {
			s.log.Warn("stop a side chat with its container", "side", runtime.side.ID, "error", err)
		}
	}
	return true
}
