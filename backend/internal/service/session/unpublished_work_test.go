package session

import (
	"slices"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func requireUnpublished(t *testing.T, svc *Service, want ...string) domain.UnpublishedWork {
	t.Helper()
	work, err := svc.UnpublishedWork(t.Context(), "ao-1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(work.Repos, want) {
		t.Fatalf("repos = %q, want %q", work.Repos, want)
	}
	return work
}

func sessionRepo(t *testing.T, remote string) string {
	t.Helper()
	repo := newWorkspaceRepo(t)
	runGit(t, repo, "branch", "-M", "main")
	runGit(t, repo, "remote", "add", "origin", remote)
	runGit(t, repo, "switch", "-c", "session")
	return repo
}

func TestUnpublishedWorkOfOneRepository(t *testing.T) {
	repo := sessionRepo(t, "git@github.com:acme/app.git")
	svc := branchViewService(repo)
	st := svc.store.(*fakeStore)
	requireUnpublished(t, svc)

	writeWorkspaceFile(t, repo, "new.txt", "one\n")
	uncommitted := requireUnpublished(t, svc, "")
	head := commitWorkspaceFile(t, repo, "new.txt", "one\n", "add new")
	if committed := requireUnpublished(t, svc, ""); committed.Changes == uncommitted.Changes {
		t.Fatal("a commit did not change the fingerprint")
	}

	pr := domain.PullRequest{URL: "https://github.com/acme/app/pull/1", SessionID: "ao-1", Number: 1}
	st.prs["ao-1"] = []domain.PullRequest{pr}
	requireUnpublished(t, svc)

	pr.Merged, pr.HeadSHA = true, head
	st.prs["ao-1"] = []domain.PullRequest{pr}
	requireUnpublished(t, svc)
	commitWorkspaceFile(t, repo, "more.txt", "two\n", "add more")
	requireUnpublished(t, svc, "")

	st.prs = map[domain.SessionID][]domain.PullRequest{}
	runGit(t, repo, "remote", "set-url", "origin", t.TempDir())
	requireUnpublished(t, svc)
}

func TestUnpublishedWorkOfAWorkspace(t *testing.T) {
	root := sessionRepo(t, "https://gitlab.com/acme/root.git")
	writeWorkspaceFile(t, root, ".git/info/exclude", "/api/\n/web/\n/docs/\n")
	svc := branchViewService(root)
	st := svc.store.(*fakeStore)
	project := st.projects["proj"]
	project.Kind = domain.ProjectKindWorkspace
	st.projects["proj"] = project
	rows := []domain.SessionWorktreeRecord{{SessionID: "ao-1", RepoName: domain.RootWorkspaceRepoName, WorktreePath: root}}
	for _, name := range []string{"api", "web", "docs"} {
		dir := root + "/" + name
		runGit(t, root, "clone", "-q", sessionRepo(t, "unused"), dir)
		runGit(t, dir, "config", "user.email", "ao@example.com")
		runGit(t, dir, "config", "user.name", "AO Tests")
		runGit(t, dir, "remote", "set-url", "origin", "https://gitlab.com/acme/"+name+".git")
		rows = append(rows, domain.SessionWorktreeRecord{SessionID: "ao-1", RepoName: name, WorktreePath: dir, BaseSHA: gitHead(t, dir)})
	}
	st.worktrees["ao-1"] = rows
	requireUnpublished(t, svc)

	commitWorkspaceFile(t, root+"/api", "a.txt", "a\n", "change api")
	commitWorkspaceFile(t, root+"/web", "w.txt", "w\n", "change web")
	requireUnpublished(t, svc, "api", "web")
	st.prs["ao-1"] = []domain.PullRequest{{URL: "https://gitlab.com/acme/api/-/merge_requests/4", SessionID: "ao-1", Number: 4, Provider: "gitlab", Host: "gitlab.com", Repo: "acme/api"}}
	requireUnpublished(t, svc, "web")
	writeWorkspaceFile(t, root, "root.txt", "r\n")
	requireUnpublished(t, svc, "the workspace root", "web")
}
