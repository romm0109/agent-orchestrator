package box

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// DockerDir is the folder in the managed worktree root that holds the clones of
// Docker mode sessions as <project>/<session>. Every program the daemon starts
// in such a folder runs in that session's container.
const DockerDir = ".orchestrator-docker"

const dockerStateDir = DockerDir + "-state"

// EnterContainer returns the host command that runs argv in the container of
// the Docker session whose clone is root. env is argv's whole environment.
type EnterContainer func(ctx context.Context, root, dir string, argv, env []string) ([]string, error)

var enterContainer atomic.Pointer[EnterContainer]

// UseDocker installs the daemon's container engine. Until then Enter fails.
func UseDocker(enter EnterContainer) { enterContainer.Store(&enter) }

// DockerRoot returns the Docker session's clone that contains path, or "".
func DockerRoot(path string) string {
	marker := string(filepath.Separator) + DockerDir + string(filepath.Separator)
	before, after, found := strings.Cut(filepath.Clean(path), marker)
	if !found {
		return ""
	}
	parts := strings.Split(after, string(filepath.Separator))
	if len(parts) < 2 {
		return ""
	}
	return before + marker + filepath.Join(parts[0], parts[1])
}

func inDocker(path string) bool {
	sep := string(filepath.Separator)
	return DockerRoot(path) != "" || strings.Contains(filepath.Clean(path)+sep, sep+dockerStateDir+sep)
}

// DockerState returns the folder beside the clones that keeps root's
// repositories and settings.
func DockerState(root string) string {
	return dockerState(filepath.Dir(filepath.Dir(filepath.Dir(root))), filepath.Base(root))
}

func dockerState(managedRoot, session string) string {
	return filepath.Join(managedRoot, dockerStateDir, session)
}

// DockerRepos returns the folder that holds the session's own repositories.
func DockerRepos(root string) string { return filepath.Join(DockerState(root), "repos") }

// PrivateRepo returns the session's own repository behind the checkout at path:
// a walled session's, or one of a Docker session's, which has one for each
// repository of its project. It returns "" for an ordinary worktree.
func PrivateRepo(path string) string {
	if root := Root(path); root != "" {
		return Repo(root)
	}
	root := DockerRoot(path)
	if root == "" {
		return ""
	}
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil || rel == "." {
		return filepath.Join(DockerRepos(root), "root")
	}
	return filepath.Join(DockerRepos(root), "children", rel, "repo")
}

func dockerAgentFile(dataDir, session string) string {
	return filepath.Join(dockerState(filepath.Join(dataDir, "worktrees"), session), "agent")
}

// MarkDocker records that session runs agent in a container. The container
// cannot write the record.
func MarkDocker(dataDir, session, agent string) error {
	path := dockerAgentFile(dataDir, session)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Errorf("create Docker session state: %w", err)
	}
	if err := os.WriteFile(path, []byte(agent), 0o600); err != nil {
		return errors.Errorf("record Docker session: %w", err)
	}
	return nil
}

// UnmarkDocker removes the record of a session that never started.
func UnmarkDocker(dataDir, session string) { _ = os.Remove(dockerAgentFile(dataDir, session)) }

// DockerAgent returns the agent a Docker session runs, or "" for any other.
func DockerAgent(dataDir, session string) string {
	if dataDir == "" || session == "" || session != filepath.Base(session) {
		return ""
	}
	agent, err := os.ReadFile(dockerAgentFile(dataDir, session))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(agent))
}

// Enter returns argv changed to run in the container that dir belongs to. An
// argv for a folder outside every Docker session is returned as it is.
func Enter(ctx context.Context, dir string, argv, env []string) ([]string, error) {
	root := DockerRoot(dir)
	if root == "" {
		return argv, nil
	}
	enter := enterContainer.Load()
	if enter == nil {
		return nil, errors.New("Docker mode is not set up")
	}
	return (*enter)(ctx, root, dir, argv, env)
}
