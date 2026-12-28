package gitdefault

import (
	"context"
	"os"
	"path/filepath"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// GitRunner runs one git command in dir and returns its output.
type GitRunner func(ctx context.Context, dir string, args ...string) (string, error)

// InitRepository makes dir a repository whose first branch is branch. It avoids
// `git init -b`, which needs Git 2.28. A repository already there keeps its HEAD.
func InitRepository(ctx context.Context, git GitRunner, dir, branch string) error {
	_, statErr := os.Lstat(filepath.Join(dir, ".git"))
	if _, err := git(ctx, dir, "init", "--quiet"); err != nil {
		return err
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	_, err := git(ctx, dir, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	return err
}
