package reviewer

import (
	"context"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

const maxPendingProposals = 8

// Request is a change to the custom reviewers as an agent asks for it.
type Request struct {
	Action     domain.ReviewerChangeAction
	ProjectID  domain.ProjectID
	ReviewerID string
	Settings   Settings
	Enabled    bool
	Mode       domain.ReviewerMode
}

// Propose saves the change for the user to answer when it touches a reviewer
// that is global, automatic, or can do more than read code. It returns nil for
// any other change, which the agent may make itself.
func (s *Service) Propose(ctx context.Context, asker domain.SessionID, in Request) (*domain.ReviewerProposal, error) {
	change, broad, err := s.change(ctx, in)
	if err != nil || !broad {
		return nil, err
	}
	session, ok, err := s.store.GetSession(ctx, asker)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apierr.Forbidden("REVIEWER_PROPOSAL_SESSION", "Only the user can make this change, and the asking session is unknown")
	}
	pending, err := s.store.ListPendingReviewerProposals(ctx)
	if err != nil {
		return nil, err
	}
	waiting := 0
	for i := range pending {
		if pending[i].SessionID != asker {
			continue
		}
		if sameChange(pending[i].Change, change) {
			return &pending[i], nil
		}
		waiting++
	}
	if waiting >= maxPendingProposals {
		return nil, apierr.Conflict("REVIEWER_PROPOSAL_LIMIT", "Too many reviewer changes from this session wait for the user's answer", nil)
	}
	proposal := domain.ReviewerProposal{
		ID: uuid.NewString(), SessionID: asker, ProjectID: session.ProjectID, Change: change,
		State: domain.ReviewerProposalPending, CreatedAt: s.clock(),
	}
	if err := s.store.InsertReviewerProposal(ctx, proposal); err != nil {
		return nil, err
	}
	return &proposal, nil
}

func (s *Service) change(ctx context.Context, in Request) (domain.ReviewerChange, bool, error) {
	change := domain.ReviewerChange{Action: in.Action, ProjectID: in.ProjectID, Enabled: in.Enabled}
	if in.Action == domain.ReviewerChangeCreate {
		profile, mode, err := s.draft(ctx, in.ProjectID, in.Mode, in.Settings)
		if err != nil {
			return change, false, err
		}
		if err := s.nameFree(ctx, profile); err != nil {
			return change, false, err
		}
		change.After, change.Mode = &profile, mode
		return change, broad(profile, mode), nil
	}
	before, err := s.profile(ctx, in.ReviewerID)
	if err != nil {
		return change, false, err
	}
	change.Before = &before
	scope := before.ProjectID
	if in.Action == domain.ReviewerChangeProject {
		if _, err := s.project(ctx, in.ProjectID); err != nil {
			return change, false, err
		}
		if before.ProjectID != "" && before.ProjectID != in.ProjectID {
			return change, false, notFound(in.ReviewerID)
		}
		scope = in.ProjectID
		if in.Enabled {
			if change.Mode, err = reviewerMode(in.Mode); err != nil {
				return change, false, err
			}
		}
	}
	mode := domain.ReviewerModeOnDemand
	if scope != "" {
		modes, err := s.store.ListProjectReviewers(ctx, scope)
		if err != nil {
			return change, false, err
		}
		if saved, ok := modes[before.ID]; ok {
			mode = saved
		}
	}
	needsAnswer := broad(before, mode) || broad(before, change.Mode)
	if in.Action == domain.ReviewerChangeUpdate {
		after := before
		if err := s.apply(&after, in.Settings); err != nil {
			return change, false, err
		}
		if err := s.nameFree(ctx, after); err != nil {
			return change, false, err
		}
		change.After = &after
		needsAnswer = needsAnswer || broad(after, mode)
	}
	return change, needsAnswer, nil
}

func broad(profile domain.ReviewerProfile, mode domain.ReviewerMode) bool {
	return profile.ProjectID == "" || mode == domain.ReviewerModeAutomatic || !profile.Capabilities.IsZero()
}

func (s *Service) nameFree(ctx context.Context, profile domain.ReviewerProfile) error {
	profiles, err := s.store.ListReviewerProfiles(ctx)
	if err != nil {
		return err
	}
	for _, other := range profiles {
		if other.ID != profile.ID && other.ProjectID == profile.ProjectID && strings.EqualFold(other.Name, profile.Name) {
			return nameError(domain.ErrDuplicateReviewerName, profile.Name)
		}
	}
	return nil
}

func sameChange(a, b domain.ReviewerChange) bool {
	for _, change := range []*domain.ReviewerChange{&a, &b} {
		if change.After == nil {
			continue
		}
		after := *change.After
		if change.Action == domain.ReviewerChangeCreate {
			after.ID = ""
		}
		after.CreatedAt, after.UpdatedAt = time.Time{}, time.Time{}
		if len(after.Capabilities.Commands) == 0 {
			after.Capabilities.Commands = nil
		}
		change.After = &after
	}
	if (a.Before == nil) != (b.Before == nil) || a.Before != nil && (a.Before.ID != b.Before.ID || !a.Before.UpdatedAt.Equal(b.Before.UpdatedAt)) {
		return false
	}
	a.Before, b.Before = nil, nil
	return reflect.DeepEqual(a, b)
}

// Proposals returns the changes that wait for the user's answer, oldest first.
func (s *Service) Proposals(ctx context.Context) ([]domain.ReviewerProposal, error) {
	return s.store.ListPendingReviewerProposals(ctx)
}

// Proposal returns one proposed change and its state.
func (s *Service) Proposal(ctx context.Context, id string) (domain.ReviewerProposal, error) {
	proposal, ok, err := s.store.GetReviewerProposal(ctx, id)
	if err != nil {
		return domain.ReviewerProposal{}, err
	}
	if !ok {
		return domain.ReviewerProposal{}, apierr.NotFound("REVIEWER_PROPOSAL_NOT_FOUND", "Unknown reviewer proposal")
	}
	return proposal, nil
}

// Approve makes a proposed change for the user.
func (s *Service) Approve(ctx context.Context, id string) (domain.ReviewerProposal, error) {
	proposal, err := s.Proposal(ctx, id)
	if err != nil {
		return domain.ReviewerProposal{}, err
	}
	reviewerID := ""
	if proposal.Change.After != nil {
		reviewerID = proposal.Change.After.ID
	} else if proposal.Change.Before != nil {
		reviewerID = proposal.Change.Before.ID
	}
	if err := s.answer(ctx, id, domain.ReviewerProposalPending, domain.ReviewerProposalApproved, reviewerID); err != nil {
		return domain.ReviewerProposal{}, err
	}
	if err := s.make(ctx, proposal.Change); err != nil {
		if undoErr := s.answer(context.WithoutCancel(ctx), id, domain.ReviewerProposalApproved, domain.ReviewerProposalPending, ""); undoErr != nil {
			return domain.ReviewerProposal{}, undoErr
		}
		return domain.ReviewerProposal{}, err
	}
	return s.Proposal(ctx, id)
}

// Decline records that the user does not want a proposed change.
func (s *Service) Decline(ctx context.Context, id string) (domain.ReviewerProposal, error) {
	if _, err := s.Proposal(ctx, id); err != nil {
		return domain.ReviewerProposal{}, err
	}
	if err := s.answer(ctx, id, domain.ReviewerProposalPending, domain.ReviewerProposalDeclined, ""); err != nil {
		return domain.ReviewerProposal{}, err
	}
	return s.Proposal(ctx, id)
}

func (s *Service) answer(ctx context.Context, id string, from, to domain.ReviewerProposalState, reviewerID string) error {
	moved, err := s.store.AnswerReviewerProposal(ctx, id, from, to, reviewerID, s.clock())
	if err != nil {
		return err
	}
	if !moved {
		return apierr.Conflict("REVIEWER_PROPOSAL_ANSWERED", "This request was already answered", nil)
	}
	return nil
}

func (s *Service) make(ctx context.Context, change domain.ReviewerChange) error {
	if change.Before != nil {
		current, err := s.profile(ctx, change.Before.ID)
		if err != nil {
			return err
		}
		if !current.UpdatedAt.Equal(change.Before.UpdatedAt) {
			return apierr.Conflict("REVIEWER_PROPOSAL_OUTDATED", "This reviewer changed after the request was made. Decline it and ask again.", nil)
		}
	}
	switch change.Action {
	case domain.ReviewerChangeCreate:
		mode := change.Mode
		if change.ProjectID == "" {
			mode = ""
		}
		profile, mode, err := s.draft(ctx, change.ProjectID, mode, settingsOf(*change.After))
		if err != nil {
			return err
		}
		profile.ID = change.After.ID
		_, err = s.insert(ctx, profile, mode)
		return err
	case domain.ReviewerChangeUpdate:
		_, err := s.Update(ctx, change.Before.ID, settingsOf(*change.After))
		return err
	case domain.ReviewerChangeDelete:
		return s.Delete(ctx, change.Before.ID)
	case domain.ReviewerChangeProject:
		_, err := s.SetForProject(ctx, change.ProjectID, change.Before.ID, change.Enabled, change.Mode)
		return err
	default:
		return apierr.Invalid("REVIEWER_PROPOSAL_INVALID", "Unknown reviewer change", nil)
	}
}

func settingsOf(p domain.ReviewerProfile) Settings {
	return Settings{
		Name: p.Name, Instructions: p.Instructions, Harness: p.Harness, Model: p.AgentConfig.Model, Effort: p.AgentConfig.Effort,
		Capabilities: p.Capabilities, TimeLimitMinutes: p.TimeLimitMinutes,
	}
}
