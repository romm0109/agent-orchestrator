package chat

import (
	"context"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// PageRequestEvent is the system activity discriminator of what the user sent workers from their pages.
const PageRequestEvent = "page_request"

// RecordPageRequest shows what the user sent workers from the pages beside this chat, without starting a turn.
func (s *Service) RecordPageRequest(ctx context.Context, id domain.SessionID, request domain.PageRequest) error {
	conversationID, providerTurnID, err := s.noticePlace(ctx, id, "")
	if err != nil {
		return err
	}
	detail, err := json.Marshal(struct {
		Event       string             `json:"event"`
		PageRequest domain.PageRequest `json:"pageRequest"`
	}{PageRequestEvent, request})
	if err != nil {
		return errors.Errorf("encode page request: %w", err)
	}
	return s.store.UpsertActivity(ctx, conversationID, providerTurnID, domain.ConversationActivity{
		ID:             s.newID(),
		Kind:           domain.ActivityKindSystem,
		Status:         domain.ActivityStatusCompleted,
		Summary:        "You asked for changes from the pages",
		Detail:         detail,
		ProviderItemID: "page-request:" + request.ID,
	}, s.now())
}
