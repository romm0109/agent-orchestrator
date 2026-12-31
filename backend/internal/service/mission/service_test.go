package mission

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

type fakeSessions struct {
	store    *sqlite.Store
	sessions []domain.Session
	spawns   []ports.SpawnConfig
	refuse   error
}

func (f *fakeSessions) List(context.Context, sessionsvc.ListFilter) ([]domain.Session, error) {
	return f.sessions, nil
}

func (f *fakeSessions) Get(_ context.Context, id domain.SessionID) (domain.Session, error) {
	for _, session := range f.sessions {
		if session.ID == id {
			return session, nil
		}
	}
	return domain.Session{}, apierr.NotFound("SESSION_NOT_FOUND", "Unknown session")
}

func (f *fakeSessions) Spawn(ctx context.Context, cfg ports.SpawnConfig) (domain.Session, int, int, error) {
	if f.refuse != nil {
		return domain.Session{}, 0, 0, f.refuse
	}
	f.spawns = append(f.spawns, cfg)
	return f.add(ctx, cfg.Kind), 0, 0, nil
}

func (f *fakeSessions) add(ctx context.Context, kind domain.SessionKind) domain.Session {
	now := time.Now().UTC()
	rec, err := f.store.CreateSession(ctx, domain.SessionRecord{ProjectID: "shop", Kind: kind, CreatedAt: now, UpdatedAt: now, Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: now}})
	if err != nil {
		panic(fmt.Sprint("create session: ", err))
	}
	session := domain.Session{SessionRecord: rec, KanbanColumn: domain.KanbanBuilding, DisplayStatus: contract.DisplayWorking}
	f.sessions = append(f.sessions, session)
	return session
}

func newMissions(t *testing.T) (*Service, *fakeSessions, context.Context) {
	t.Helper()
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertProject(t.Context(), domain.ProjectRecord{ID: "shop", Path: t.TempDir(), RegisteredAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	sessions := &fakeSessions{store: store}
	orchestrator := sessions.add(t.Context(), domain.KindOrchestrator)
	return NewService(store, sessions), sessions, caller.With(t.Context(), string(orchestrator.ID))
}

func refused(t *testing.T, err error, kind apierr.Kind, what string) {
	t.Helper()
	var problem *apierr.Error
	if !errors.As(err, &problem) || problem.Kind != kind {
		t.Fatalf("%s: got %v, want a refusal of kind %v", what, err, kind)
	}
}

func TestOnlyTheUserDecidesWhatStarts(t *testing.T) {
	missions, sessions, asOrchestrator := newMissions(t)
	suggested, err := missions.Add(asOrchestrator, "shop", New{Title: "Add gift cards", Details: "One per order", Reason: "Customers ask"})
	if err != nil {
		t.Fatal(err)
	}
	if suggested.State != domain.MissionSuggested || suggested.CreatedBy != domain.MissionByOrchestrator || suggested.Reason != "Customers ask" {
		t.Fatalf("an orchestrator's mission must wait for the user: %+v", suggested.Mission)
	}
	todo := domain.MissionTodo
	_, err = missions.Update(asOrchestrator, "shop", suggested.ID, Change{State: &todo})
	refused(t, err, apierr.KindForbidden, "an agent adds a suggestion")
	_, err = missions.Start(asOrchestrator, "shop", suggested.ID)
	refused(t, err, apierr.KindForbidden, "an agent starts a mission")
	worker := sessions.add(t.Context(), domain.KindWorker)
	_, err = missions.Add(caller.With(t.Context(), string(worker.ID)), "shop", New{Title: "More work"})
	refused(t, err, apierr.KindForbidden, "a worker suggests a mission")
	_, err = missions.AddWorker(asOrchestrator, "shop", suggested.ID, worker.ID)
	refused(t, err, apierr.KindConflict, "an agent links a worker before the user starts the mission")
	if len(sessions.spawns) != 0 {
		t.Fatalf("a suggestion started work: %+v", sessions.spawns)
	}

	sessions.refuse = apierr.Conflict("NO_AGENT", "No agent", nil)
	if _, err = missions.Start(t.Context(), "shop", suggested.ID); err == nil {
		t.Fatal("a failed start must say so")
	}
	list, err := missions.List(t.Context(), "shop", false)
	if err != nil || list[0].State != domain.MissionSuggested {
		t.Fatalf("a failed start must leave the mission where it was: %+v, %v", list, err)
	}
	sessions.refuse = nil
	started, err := missions.Start(t.Context(), "shop", suggested.ID)
	if err != nil {
		t.Fatal(err)
	}
	if started.State != domain.MissionInProgress || len(started.Workers) != 1 || sessions.spawns[0].Prompt != "Add gift cards\n\nOne per order" {
		t.Fatalf("started %+v with %+v", started, sessions.spawns)
	}
	_, err = missions.Start(t.Context(), "shop", suggested.ID)
	refused(t, err, apierr.KindConflict, "a second start")
	if _, err = missions.AddWorker(asOrchestrator, "shop", suggested.ID, worker.ID); err != nil {
		t.Fatalf("the orchestrator may add a worker to a started mission: %v", err)
	}
}

func TestAMissionFollowsItsWorkers(t *testing.T) {
	missions, sessions, _ := newMissions(t)
	added, err := missions.Add(t.Context(), "shop", New{Title: "Faster search"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := missions.Start(t.Context(), "shop", added.ID); err != nil {
		t.Fatal(err)
	}
	worker := &sessions.sessions[1]
	now := func() View {
		t.Helper()
		list, err := missions.List(t.Context(), "shop", false)
		if err != nil {
			t.Fatal(err)
		}
		return list[0]
	}
	for _, step := range []struct {
		name string
		set  func()
		want Progress
	}{
		{"working", func() {}, ProgressWorking},
		{"idle before its first prompt", func() { worker.DisplayStatus = contract.DisplayIdle }, ProgressWorking},
		{"finished without a pull request", func() { worker.CreatedAt = worker.CreatedAt.Add(-time.Hour) }, ProgressReady},
		{"asks the user", func() { worker.DisplayStatus = contract.DisplayNeedsInput }, ProgressNeedsYou},
		{"no signal is not the end", func() { worker.DisplayStatus = contract.DisplayNoSignal }, ProgressWorking},
		{"mergeable", func() {
			worker.PRs = []domain.PRFacts{{Number: 1}}
			worker.KanbanColumn, worker.DisplayStatus = domain.KanbanReady, contract.DisplayMergeable
		}, ProgressReady},
		{"closed by the user", func() { worker.IsTerminated, worker.KanbanColumn = true, domain.KanbanArchive }, ProgressStopped},
	} {
		step.set()
		if got := now(); got.State != domain.MissionInProgress || got.Progress != step.want {
			t.Fatalf("%s: %s %s, want %s", step.name, got.State, got.Progress, step.want)
		}
	}
	if _, err := missions.Start(t.Context(), "shop", added.ID); err != nil {
		t.Fatalf("a stopped mission can start again: %v", err)
	}
	second := &sessions.sessions[2]
	second.PRs = []domain.PRFacts{{Number: 2, Merged: true}, {Number: 3}}
	second.KanbanColumn = domain.KanbanReady
	if got := now(); got.State != domain.MissionInProgress {
		t.Fatalf("done with a pull request still open: %+v", got)
	}
	second.PRs[1].Merged = true
	if got := now(); got.State != domain.MissionDone || got.DoneAt.IsZero() {
		t.Fatalf("not done after everything merged: %+v", got)
	}
	second.PRs = nil
	if got := now(); got.State != domain.MissionDone {
		t.Fatalf("a finished mission must stay done: %+v", got)
	}
}

func TestMissionsKeepTheUsersOrder(t *testing.T) {
	missions, _, _ := newMissions(t)
	ids := map[string]string{}
	for _, title := range []string{"c", "b", "a"} {
		added, err := missions.Add(t.Context(), "shop", New{Title: title, Assignee: domain.MissionForMe})
		if err != nil {
			t.Fatal(err)
		}
		ids[title] = added.ID
	}
	move := func(title string, change Change, want ...string) {
		t.Helper()
		if _, err := missions.Update(t.Context(), "shop", ids[title], change); err != nil {
			t.Fatal(err)
		}
		list, err := missions.List(t.Context(), "shop", false)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(list))
		for _, m := range list {
			got = append(got, m.Title)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("after moving %s: %v, want %v", title, got, want)
		}
	}
	above, last, dismissed, todo := ids["a"], "", domain.MissionDismissed, domain.MissionTodo
	move("c", Change{Before: &above}, "c", "a", "b")
	move("c", Change{Before: &last}, "a", "b", "c")
	move("b", Change{State: &dismissed}, "a", "c")
	move("b", Change{State: &todo}, "b", "a", "c")
}

