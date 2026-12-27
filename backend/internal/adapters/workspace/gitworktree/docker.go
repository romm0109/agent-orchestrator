package gitworktree

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// openDockerRepos points every repository of a workspace project at the Docker
// session's own clone of it.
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
