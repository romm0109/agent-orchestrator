package sessionmanager

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

func newWorkerLimitManager(t *testing.T, st *sqlite.Store, dataDir, workspace string) (*Manager, *fakeRuntime) {
	t.Helper()
	rt := &fakeRuntime{}
	m := New(Deps{
		Runtime: rt, Agents: fakeAgents{}, Workspace: &fakeWorkspace{path: workspace}, Store: st,
		Messenger: &fakeMessenger{}, Lifecycle: lifecycle.New(st, nil), DataDir: dataDir,
		LookPath: func(string) (string, error) { return "/bin/true", nil },
		Logger:   slog.New(slog.DiscardHandler),
	})
	m.runBackground = func(work func()) { work() }
	return m, rt
}

func TestWorkerLimitHoldsConcurrentTerminalWorkers(t *testing.T) {
	ctx := context.Background()
	dataDir, workspace := t.TempDir(), t.TempDir()
	st := sqlitetest.MustOpenAt(t, dataDir)
	config := testRoleAgents()
	config.MaxWorkers = 1
	if err := st.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: dataDir, Config: config, RegisteredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	m, rt := newWorkerLimitManager(t, st, dataDir, workspace)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{
				ProjectID: "mer", Kind: domain.KindWorker, RequestedMode: domain.SessionModeTUI, Prompt: fmt.Sprintf("task %d", i),
				Attachments: []ports.SpawnAttachment{{Ext: ".txt", Data: []byte("notes")}},
			}); err != nil {
				t.Errorf("spawn %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	queue, err := st.ListWorkerQueue(ctx)
	if err != nil || len(queue) != 5 || rt.created != 1 {
		t.Fatalf("queued=%d launched=%d err=%v, want 5 and 1", len(queue), rt.created, err)
	}
	if _, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindOrchestrator, RequestedMode: domain.SessionModeTUI}); err != nil || rt.created != 2 {
		t.Fatalf("orchestrator launched=%d err=%v, want it to start past the limit", rt.created, err)
	}

	last := queue[4].SessionID
	if err := m.Send(ctx, last, "also update the docs", nil); err != nil {
		t.Fatal(err)
	}
	started, _, err := st.GetSession(ctx, last)
	if err != nil || rt.created != 3 || started.ProvisionState.IsProvisioning() || !strings.Contains(started.Metadata.Prompt, "also update the docs") {
		t.Fatalf("a person's message did not start the worker: launched=%d session=%+v err=%v", rt.created, started, err)
	}
	if files, err := filepath.Glob(filepath.Join(workspace, ".ao", "attachments", "*.txt")); err != nil || len(files) == 0 {
		t.Fatalf("attachments were not restored: %v %v", files, err)
	}

	if _, err := m.Kill(ctx, queue[1].SessionID); err != nil {
		t.Fatalf("archive a waiting worker: %v", err)
	}

	again, rt := newWorkerLimitManager(t, st, dataDir, workspace)
	if err := again.FailInterruptedProvisioning(ctx); err != nil {
		t.Fatal(err)
	}
	busy := queue[0].SessionID
	if waiting, err := again.dispatchWorkerQueue(ctx); err != nil || !waiting || rt.created != 1 {
		t.Fatalf("after restart: waiting=%v launched=%d err=%v, want one launch", waiting, rt.created, err)
	}
	if _, held, err := st.GetWorkerQueueItem(ctx, busy); err != nil || held {
		t.Fatalf("the oldest waiting worker did not start first: held=%v err=%v", held, err)
	}
	if _, err := again.dispatchWorkerQueue(ctx); err != nil || rt.created != 1 {
		t.Fatalf("launched=%d err=%v past the limit", rt.created, err)
	}

	// A worker the last quit stopped mid-task goes before the queue; one that
	// stopped over a day ago does not hold a place.
	stopped := started
	stopped.Activity = domain.Activity{State: domain.ActivityExited, LastActivityAt: time.Now()}
	if err := st.UpdateSession(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	if err := again.noteResumeAfterQuit(stopped.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Kill(ctx, busy); err != nil {
		t.Fatal(err)
	}
	if _, err := again.dispatchWorkerQueue(ctx); err != nil || rt.created != 1 {
		t.Fatalf("launched=%d err=%v, want the place kept for the stopped worker", rt.created, err)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(again.resumeAfterQuitPath(stopped.ID), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := again.dispatchWorkerQueue(ctx); err != nil || rt.created != 2 {
		t.Fatalf("launched=%d err=%v, want the next waiting worker", rt.created, err)
	}
}

type placeFreeingStore struct {
	*sqlite.Store
	free func()
}

func (s *placeFreeingStore) ListBusyWorkers(ctx context.Context, project domain.ProjectID) ([]domain.SessionID, error) {
	busy, err := s.Store.ListBusyWorkers(ctx, project)
	if s.free != nil {
		free := s.free
		s.free = nil
		free()
	}
	return busy, err
}

func TestWorkerQueueKeepsOrderWhenAPlaceFreesDuringAPass(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st := sqlitetest.MustOpenAt(t, dataDir)
	config := testRoleAgents()
	config.MaxWorkers = 1
	if err := st.UpsertProject(ctx, domain.ProjectRecord{ID: "mer", Path: dataDir, Config: config, RegisteredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	m, _ := newWorkerLimitManager(t, st, dataDir, t.TempDir())
	var ids []domain.SessionID
	for i := range 3 {
		rec, _, _, err := m.Spawn(ctx, ports.SpawnConfig{ProjectID: "mer", Kind: domain.KindWorker, RequestedMode: domain.SessionModeTUI, Prompt: fmt.Sprintf("task %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rec.ID)
	}
	setActivity := func(state domain.ActivityState) {
		rec, _, err := st.GetSession(ctx, ids[0])
		if err != nil {
			t.Fatal(err)
		}
		rec.Activity = domain.Activity{State: state, LastActivityAt: time.Now()}
		if err := st.UpdateSession(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	setActivity(domain.ActivityActive)
	again, rt := newWorkerLimitManager(t, st, dataDir, t.TempDir())
	again.store = &placeFreeingStore{Store: st, free: func() { setActivity(domain.ActivityIdle) }}
	for range 2 {
		if _, err := again.dispatchWorkerQueue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	_, secondWaits, err := st.GetWorkerQueueItem(ctx, ids[1])
	if err != nil {
		t.Fatal(err)
	}
	_, thirdWaits, err := st.GetWorkerQueueItem(ctx, ids[2])
	if err != nil || secondWaits || !thirdWaits || rt.created != 1 {
		t.Fatalf("second waits=%v third waits=%v launched=%d err=%v, want only the second to start", secondWaits, thirdWaits, rt.created, err)
	}
}
