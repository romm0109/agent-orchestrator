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

// DiscardDockerTries removes every clone that a try-out of the project's Docker
// setup made, and its refs in the project's repositories.
func (w *Workspace) DiscardDockerTries(ctx context.Context, project domain.ProjectID, sources []string) {
	clones, _ := filepath.Glob(filepath.Join(w.managedRoot, box.DockerDir, string(project), box.DockerTryPrefix+"*"))
	for _, clone := range clones {
		_ = os.RemoveAll(clone)
		_ = os.RemoveAll(box.DockerState(clone))
	}
	for _, source := range sources {
		refs, err := w.run(ctx, w.binary, "-C", source, "for-each-ref", "--format=%(refname)",
			walledPinPrefix+box.DockerTryPrefix+"*/*", walledBranchPrefix+box.DockerTryPrefix+"*")
		if err != nil {
			continue
		}
		for _, ref := range strings.Fields(string(refs)) {
			_, _ = w.run(ctx, w.binary, "-C", source, "update-ref", "-d", ref)
		}
	}
}
