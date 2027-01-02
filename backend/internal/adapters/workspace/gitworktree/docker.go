package gitworktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func (w *Workspace) openDockerRepos(ctx context.Context, session domain.SessionID, repos []workspaceProjectRepo, branch string) error {
	errs := make([]error, len(repos))
	inParallel(len(repos), func(i int) {
		if errs[i] = w.resolveWorkspaceProjectBase(ctx, ctx, &repos[i], i == 0, branch); errs[i] != nil {
			return
		}
		cfg := ports.WorkspaceConfig{SessionID: session, Branch: branch, BaseBranch: repos[i].baseRef, BaseRef: repos[i].baseRef}
		private, err := w.openPrivateRepo(ctx, repos[i].repoPath, repos[i].outputPath, &cfg)
		if err == nil {
			err = w.enableWorktreeConfig(ctx, private)
		}
		if err != nil {
			errs[i] = errors.Errorf("gitworktree: clone %q: %w", repos[i].name, err)
			return
		}
		repos[i].repoPath, repos[i].baseBranch, repos[i].baseRef = private, cfg.BaseBranch, cfg.BaseRef
	})
	return errors.Join(errs...)
}

// dockerBranch avoids a generated name that another computer already pushed:
// every new installation numbers its sessions from 1.
func (w *Workspace) dockerBranch(ctx context.Context, repos []workspaceProjectRepo, session domain.SessionID, branch string) (string, error) {
	if generated := defaultSessionBranchName(session); branch != generated && branch != generated+"/root" {
		return branch, nil
	}
	for _, repo := range repos {
		if _, err := os.Stat(box.PrivateRepo(repo.outputPath)); err == nil {
			return branch, nil
		}
	}
	inParallel(len(repos), func(i int) { w.fetchBranchNames(ctx, repos[i].repoPath, branch) })
	return w.workspaceProjectBranch(ctx, repos, branch, true, false)
}

// fetchBranchNames learns which names that start with prefix the remote has
// already. Without an answer, only the names fetched before count as taken.
func (w *Workspace) fetchBranchNames(ctx context.Context, repo, prefix string) {
	ctx, cancel := context.WithTimeout(ctx, defaultBranchResolutionBudget)
	defer cancel()
	refs := prefix + "*:refs/remotes/origin/" + prefix + "*"
	_, _ = w.run(ctx, w.binary, "-C", repo, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+refs)
}

// DiscardDockerClones removes every throwaway clone of the project whose
// session name matches pattern, and its refs in the project's repositories.
func (w *Workspace) DiscardDockerClones(ctx context.Context, project domain.ProjectID, pattern string, sources []string) {
	clones, _ := filepath.Glob(filepath.Join(w.managedRoot, box.DockerDir, string(project), pattern))
	for _, clone := range clones {
		_ = os.RemoveAll(clone)
		_ = os.RemoveAll(box.DockerState(clone))
	}
	for _, source := range sources {
		refs, err := w.run(ctx, w.binary, "-C", source, "for-each-ref", "--format=%(refname)",
			walledPinPrefix+pattern+"/*", walledBranchPrefix+pattern)
		if err != nil {
			continue
		}
		for _, ref := range strings.Fields(string(refs)) {
			_, _ = w.run(ctx, w.binary, "-C", source, "update-ref", "-d", ref)
		}
	}
}
