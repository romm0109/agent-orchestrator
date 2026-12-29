package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestRecordChangedPlacesNotesOnlyTheUsersClone(t *testing.T) {
	f := newKeptFixture(t)
	ctx := context.Background()
	f.svc.runBackground = func(work func()) { work() }
	clone, own := t.TempDir(), filepath.Join(f.dataDir, "worktrees", "a")
	other := filepath.Join(clone, ".trees", "b")
	for path, text := range map[string]string{
		filepath.Join(clone, ".git", "HEAD"):                        "ref: refs/heads/main\n",
		filepath.Join(clone, ".git", "worktrees", "b", "HEAD"):      "ref: refs/heads/b\n",
		filepath.Join(clone, ".git", "worktrees", "b", "commondir"): "../..\n",
		filepath.Join(other, ".git"):                                "gitdir: " + filepath.Join(clone, ".git", "worktrees", "b") + "\n",
		filepath.Join(own, "a.txt"):                                 "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.UpsertProject(ctx, domain.ProjectRecord{ID: "app", Path: clone, RegisteredAt: f.now}); err != nil {
		t.Fatal(err)
	}
	worker := func(kind domain.SessionKind) domain.SessionID {
		rec, err := f.store.CreateSession(ctx, domain.SessionRecord{
			ProjectID: "app", Kind: kind, Harness: domain.HarnessClaudeCode, Metadata: domain.SessionMetadata{WorkspacePath: own},
			Activity: domain.Activity{State: domain.ActivityIdle, LastActivityAt: f.now}, CreatedAt: f.now, UpdatedAt: f.now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec.ID
	}
	inside, outside, orchestrator := worker(domain.KindWorker), worker(domain.KindWorker), worker(domain.KindOrchestrator)
	f.svc.RecordChangedPlaces(inside, []string{filepath.Join(own, "a.txt"), other, t.TempDir()})
	f.svc.RecordChangedPlaces(outside, []string{clone, filepath.Join(clone, "src", "new.go")})
	f.svc.RecordChangedPlaces(orchestrator, []string{clone})

	for id, want := range map[domain.SessionID]int{inside: 0, outside: 1, orchestrator: 0} {
		got, err := f.svc.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.LocalClones) != want {
			t.Fatalf("%s local clones = %+v, want %d", id, got.LocalClones, want)
		}
		if want == 1 && (got.LocalClones[0].Path != clone || got.LocalClones[0].Branch != "main") {
			t.Fatalf("local clone = %+v, want %s on main", got.LocalClones[0], clone)
		}
	}
}
