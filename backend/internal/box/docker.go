package box

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// DockerDir holds <project>/<session> clones, whose programs all run in containers.
const DockerDir = ".orchestrator-docker"

// DockerTryPrefix starts the session name of a setup's try-out.
const DockerTryPrefix = "docker-try-"

// DockerReviewPrefix starts the session name of a reviewer's own container.
const DockerReviewPrefix = "docker-review-"

const dockerStateDir = DockerDir + "-state"

// EnterContainer returns the host command that runs argv in root's container.
type EnterContainer func(ctx context.Context, root, dir string, argv, env []string) ([]string, error)

var enterContainer atomic.Pointer[EnterContainer]

// UseDocker installs the daemon's container engine.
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

// DockerState returns the folder beside the clones that keeps root's repositories.
func DockerState(root string) string {
	return dockerState(filepath.Dir(filepath.Dir(filepath.Dir(root))), filepath.Base(root))
}

func dockerState(managedRoot, session string) string {
	return filepath.Join(managedRoot, dockerStateDir, session)
}

// DockerRepos returns the folder that holds the session's own repositories.
func DockerRepos(root string) string { return filepath.Join(DockerState(root), "repos") }

// PrivateRepo returns the walled or Docker session's repository behind path, or "".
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

// MarkDocker records the agent where the container cannot change it.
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

func noSetupFile(dataDir, session string) string {
	return filepath.Join(filepath.Dir(dockerAgentFile(dataDir, session)), "no-setup")
}

// MarkNoSetup records that the session's container runs without the project's setup.
func MarkNoSetup(dataDir, session string) error {
	if err := os.WriteFile(noSetupFile(dataDir, session), nil, 0o600); err != nil {
		return errors.Errorf("record a container without setup: %w", err)
	}
	return nil
}

// NoSetup reports a session of MarkNoSetup.
func NoSetup(dataDir, session string) bool {
	_, err := os.Stat(noSetupFile(dataDir, session))
	return err == nil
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

// DockerReview reports the session name of a reviewer's container.
func DockerReview(session string) bool { return strings.HasPrefix(session, DockerReviewPrefix) }

// DockerClone returns the clone of the session in dataDir, or "".
func DockerClone(dataDir, session string) string {
	if DockerAgent(dataDir, session) == "" {
		return ""
	}
	clones, _ := filepath.Glob(filepath.Join(dataDir, "worktrees", DockerDir, "*", session))
	if len(clones) != 1 {
		return ""
	}
	return clones[0]
}

// DockerSessions returns the sessions that run in containers, with the archived ones that kept their clone.
func DockerSessions(dataDir string) []string {
	files, _ := filepath.Glob(dockerAgentFile(dataDir, "*"))
	sessions := make([]string, 0, len(files))
	for _, file := range files {
		if session := filepath.Base(filepath.Dir(file)); !strings.HasPrefix(session, DockerTryPrefix) && !DockerReview(session) {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// Enter returns an argv outside every Docker session as it is.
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
