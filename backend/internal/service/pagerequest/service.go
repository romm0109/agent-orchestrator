// Package pagerequest keeps a session's chat and its orchestrator aware of what the user asked workers from their pages.
package pagerequest

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

const (
	maxChanges     = 100
	maxCommentRune = 300
	maxTextRune    = 80
)

type sessions interface {
	Get(ctx context.Context, id domain.SessionID) (domain.Session, error)
}

// Deps configures Service.
type Deps struct {
	Sessions sessions
	// Record shows the request in the viewer's chat.
	Record func(ctx context.Context, viewer domain.SessionID, request domain.PageRequest) error
	// Tell gives the viewer's orchestrator a note with its next message or wake, without starting a turn.
	Tell   func(orchestrator domain.SessionID, note string)
	Logger *slog.Logger
}

// Service records page requests.
type Service struct{ d Deps }

// New constructs Service.
func New(d Deps) *Service { return &Service{d: d} }

// Record shows what the user sent workers from the pages beside a chat in that chat, and tells its orchestrator.
// The workers already have the requests.
func (s *Service) Record(ctx context.Context, viewer domain.SessionID, request domain.PageRequest) error {
	session, err := s.d.Sessions.Get(ctx, viewer)
	if err != nil {
		return err
	}
	if request.ID == "" || len(request.Workers) == 0 || len(request.Workers) > domain.MaxShownApps {
		return apierr.Invalid("PAGE_REQUEST_INVALID", "A page request needs an id and one to four workers", nil)
	}
	total := 0
	for i := range request.Workers {
		part := &request.Workers[i]
		worker, err := s.d.Sessions.Get(ctx, part.SessionID)
		if err != nil {
			return err
		}
		if part.SessionID == viewer || worker.Kind != domain.KindWorker || worker.ProjectID != session.ProjectID {
			return apierr.Invalid("SHOWN_APP_NOT_A_WORKER", fmt.Sprintf("%s is not a worker of this session's project", part.SessionID), nil)
		}
		part.Name = cmp.Or(strings.TrimSpace(worker.DisplayName), string(worker.ID))
		total += len(part.Changes)
		if len(part.Changes) == 0 || total > maxChanges {
			return apierr.Invalid("PAGE_REQUEST_INVALID", fmt.Sprintf("Each worker needs a change, and at most %d fit in one request", maxChanges), nil)
		}
	}
	err = s.d.Record(ctx, viewer, request)
	if errors.Is(err, domain.ErrNoConversation) || errors.Is(err, domain.ErrNoConversationTurn) {
		s.d.Logger.Info("page request without a chat to show it in", "sessionID", viewer)
		err = nil
	}
	if err == nil && session.Kind == domain.KindOrchestrator {
		s.d.Tell(viewer, note(request))
	}
	return err
}

func note(request domain.PageRequest) string {
	var b strings.Builder
	b.WriteString("The user pointed at things on workers' pages and sent the workers these requests directly. The workers already have them, so do not pass them on or start work for them. This chat shows the user what they sent.")
	for _, worker := range request.Workers {
		fmt.Fprintf(&b, "\n\n%s (%s):", worker.Name, worker.SessionID)
		for _, change := range worker.Changes {
			fmt.Fprintf(&b, "\n- %s", clip(change.Kind, maxTextRune))
			if text := clip(change.Text, maxTextRune); text != "" {
				fmt.Fprintf(&b, " %q", text)
			}
			fmt.Fprintf(&b, ": %s", clip(change.Comment, maxCommentRune))
		}
	}
	return b.String()
}

func clip(text string, limit int) string {
	text = strings.Join(strings.Fields(domain.SanitizeControlChars(text)), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
