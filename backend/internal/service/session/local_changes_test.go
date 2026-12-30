package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func TestCaptureLocalRepoKeepsTheWorktreeAsItIs(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, root, "init", "-q", "-b", "main")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test")
	write(".gitignore", "secret\nchild\n")
	write("kept.txt", "one\ntwo\nthree\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-qm", "base")
	base := runGit(t, root, "rev-parse", "HEAD")
	write("staged.txt", "staged\n")
	runGit(t, root, "add", "staged.txt")
	write("kept.txt", "zero\none\ntwo changed\nthree\n")
	write("new.txt", "new\n")
	write("secret", "token\n")
	if err := os.Mkdir(filepath.Join(root, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(root, "unreadable")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, unreadable, "init", "-q")
	status := runGit(t, root, "status", "--porcelain")

	repo := localRepo{unpublishedRepo: unpublishedRepo{name: "app", root: root, baseSHA: strings.TrimSpace(base), exclude: []string{"child"}}}
	change, changed, err := captureLocalRepo(context.Background(), repo, "main", domain.LocalChange{}, nil)
	if err != nil || !changed {
		t.Fatalf("capture = %v, %v", changed, err)
	}
	if got := runGit(t, root, "show", "--format=", "--name-only", change.HeadSHA); strings.TrimSpace(got) != "kept.txt\nnew.txt\nstaged.txt" {
		t.Fatalf("captured files = %q", got)
	}
	if got := runGit(t, root, "status", "--porcelain"); got != status {
		t.Fatalf("status changed from %q to %q", status, got)
	}
	if got := runGit(t, root, "rev-parse", "HEAD"); got != base {
		t.Fatalf("HEAD moved from %s to %s", base, got)
	}
	again, _, err := captureLocalRepo(context.Background(), repo, "main", change, nil)
	if err != nil || again.HeadSHA != change.HeadSHA {
		t.Fatalf("unchanged files got a new capture %s, want %s (%v)", again.HeadSHA, change.HeadSHA, err)
	}

	follow := followLines(runGit(t, root, "diff", "--unified=0", strings.TrimSpace(base), change.HeadSHA, "--", "kept.txt"))
	for from, want := range map[int]int{1: 2, 2: 3, 3: 4} {
		if got := follow(from); got != want {
			t.Fatalf("line %d is now %d, want %d", from, got, want)
		}
	}
}

func TestCloneBaseLeavesOutOlderAndPublishedCommits(t *testing.T) {
	root := t.TempDir()
	commit := func(name string) string {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, root, "add", ".")
		runGit(t, root, "commit", "-qm", name)
		return strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	}
	runGit(t, root, "init", "-q", "-b", "main")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T10:00:00Z")
	published := commit("published")
	runGit(t, root, "update-ref", "refs/remotes/origin/main", published)
	mine := commit("mine")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T12:00:00Z")
	worker := commit("worker")
	started := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)

	if got := cloneBase(context.Background(), root, "main", started); got != mine {
		t.Fatalf("base = %s, want the user's own commit %s", got, mine)
	}
	runGit(t, root, "update-ref", "refs/remotes/origin/main", worker)
	if got := cloneBase(context.Background(), root, "main", started); got != worker {
		t.Fatalf("base = %s, want the published commit %s", got, worker)
	}
}
