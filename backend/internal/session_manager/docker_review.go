package sessionmanager

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

type dockerReviewStart struct {
	done chan struct{}
	err  error
}

type dockerReviews struct {
	mu     sync.Mutex
	starts map[domain.SessionID]*dockerReviewStart
}

func (r *dockerReviews) forget(id domain.SessionID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.starts, id)
}

// WarmDockerReview makes sure that a reviewer's container can start soon.
func (m *Manager) WarmDockerReview(ctx context.Context, review ports.DockerReview) error {
	if m.docker == nil {
		return ports.ErrDockerUnavailable
	}
	if err := m.docker.Check(ctx); err != nil {
		return err
	}
	if err := m.docker.CheckAgent(ctx, review.Harness, review.Env); err != nil {
		return err
	}
	return m.docker.WarmReview(ctx, review.ProjectID, review.Harness, review.DockerReviewSpec)
}

// PrepareDockerReview starts the container of one review, with every repository
// of the project in it. On failure RemoveDockerReview removes what it made.
func (m *Manager) PrepareDockerReview(ctx context.Context, review ports.DockerReview) (ports.DockerReviewer, error) {
	project, err := m.loadProject(ctx, review.ProjectID)
	if err != nil {
		return ports.DockerReviewer{}, err
	}
	if m.docker == nil || project.ID == "" || !box.DockerReview(string(review.ID)) {
		return ports.DockerReviewer{}, ports.ErrDockerUnsupported
	}
	if err := m.RemoveDockerReview(ctx, review.ProjectID, review.ID); err != nil {
		return ports.DockerReviewer{}, err
	}
	if err := m.docker.BeginReview(review.ID, review.Harness, review.DockerReviewSpec); err != nil {
		return ports.DockerReviewer{}, err
	}
	ws, _, err := m.createSessionWorkspace(ctx, project, ports.SpawnConfig{ProjectID: review.ProjectID, Kind: domain.KindWorker}, review.ID, string(review.ID), nil)
	if err != nil {
		return ports.DockerReviewer{}, err
	}
	reviewer := ports.DockerReviewer{Root: box.DockerRoot(ws.Path), Env: maps.Clone(review.Env)}
	if reviewer.Env == nil {
		reviewer.Env = map[string]string{}
	}
	worker := box.DockerClone(m.dataDir, string(review.WorkerID))
	for _, repo := range slices.Sorted(maps.Keys(review.Commits)) {
		source := ""
		if worker != "" {
			source = filepath.Join(worker, filepath.FromSlash(repo))
		}
		missing, err := checkoutReviewed(ctx, filepath.Join(ws.Path, filepath.FromSlash(repo)), source, review.Commits[repo])
		if err != nil {
			return ports.DockerReviewer{}, err
		}
		reviewer.Missing = append(reviewer.Missing, missing...)
	}
	if err := m.docker.UseLogin(review.ID, review.Harness, reviewer.Env); err != nil {
		return ports.DockerReviewer{}, err
	}
	if err := m.docker.Prepare(ctx, reviewer.Root); err != nil {
		return ports.DockerReviewer{}, err
	}
	if !review.RunsCode {
		return reviewer, nil
	}
	if err := applySymlinks(project.Path, ws.Path, project.Config.Symlinks); err != nil {
		return ports.DockerReviewer{}, err
	}
	return reviewer, copyWorktreeInclude(ctx, project, ws.Path, m.workspace)
}

// checkoutReviewed puts a new clone at the first commit. Commits that were never
// pushed come from worker, the worker's clone, and others from origin with this
// computer's login, because the container has none.
func checkoutReviewed(ctx context.Context, dir, worker string, commits []string) (missing []string, err error) {
	git := func(args ...string) error {
		cmd := aoprocess.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.hooksPath=" + os.DevNull}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			return errors.Errorf("prepare the reviewer's clone: git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	for i, commit := range commits {
		if commit == "" || git("cat-file", "-e", commit+"^{commit}") == nil {
			continue
		}
		if worker != "" && git("fetch", "--quiet", "--no-tags", "--upload-pack", "git -c uploadpack.allowAnySHA1InWant=true upload-pack", worker, commit) == nil {
			continue
		}
		if err := git("fetch", "--quiet", "--no-tags", "origin", commit); err != nil {
			if i == 0 {
				return nil, err
			}
			missing = append(missing, commit)
		}
	}
	return missing, git("-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", commits[0])
}

// StartDockerReview prepares the project in a reviewer's container, then starts
// its services and apps with fresh sample data. It goes on after ctx ends, and a
// second call joins it.
func (m *Manager) StartDockerReview(ctx context.Context, id domain.SessionID) (ports.ContainerApps, error) {
	root := box.DockerClone(m.dataDir, string(id))
	if m.docker == nil || !box.DockerReview(string(id)) || root == "" || box.NoSetup(m.dataDir, string(id)) {
		return ports.ContainerApps{}, ports.ErrDockerNoSetup
	}
	projectID := domain.ProjectID(filepath.Base(filepath.Dir(root)))
	m.dockerReviews.mu.Lock()
	start := m.dockerReviews.starts[id]
	if start == nil {
		start = &dockerReviewStart{done: make(chan struct{})}
		if m.dockerReviews.starts == nil {
			m.dockerReviews.starts = map[domain.SessionID]*dockerReviewStart{}
		}
		m.dockerReviews.starts[id] = start
		m.runInBackground(func() {
			defer close(start.done)
			if start.err = m.prepareReviewedProject(m.backgroundContext, projectID, root); start.err != nil {
				m.dockerReviews.forget(id)
			}
		})
	}
	m.dockerReviews.mu.Unlock()
	select {
	case <-start.done:
		if start.err != nil {
			return ports.ContainerApps{}, start.err
		}
	case <-ctx.Done():
		return ports.ContainerApps{State: ports.ContainerAppStarting, Step: "preparing the project"}, nil
	}
	setup, err := m.docker.Setup(ctx, projectID)
	if err != nil || setup == nil {
		return ports.ContainerApps{}, err
	}
	if len(setup.Apps) == 0 {
		return m.docker.StartServices(ctx, root, false)
	}
	return m.docker.StartApps(ctx, root, nil)
}

func (m *Manager) prepareReviewedProject(ctx context.Context, id domain.ProjectID, root string) error {
	project, err := m.loadProject(ctx, id)
	if err != nil {
		return err
	}
	if err := m.docker.InstallPackages(ctx, root); err != nil {
		return err
	}
	project.Config.Env = maps.Clone(project.Config.Env)
	maps.DeleteFunc(project.Config.Env, func(key, _ string) bool { return slices.Contains(ports.GitLoginEnv, key) })
	failed := func(err error) error {
		var step *SetupStepError
		if errors.As(err, &step) {
			return &ports.DockerSetupError{Step: "running the project's setup commands", Log: step.Output, Err: step.Err}
		}
		return err
	}
	if err := runPostCreate(ctx, root, project.Path, project.Config.PostCreate, project.Config.Env, nil); err != nil {
		return failed(err)
	}
	return failed(m.provisionWorkspaceRepos(ctx, project, root, nil))
}

// RemoveDockerReview removes the container of a review with its clone and data.
// The agent's conversation stays with its login.
func (m *Manager) RemoveDockerReview(ctx context.Context, projectID domain.ProjectID, id domain.SessionID) error {
	if !box.DockerReview(string(id)) {
		return errors.Errorf("%s is not a reviewer's container", id)
	}
	if !m.usesDocker(id) {
		return nil
	}
	if m.docker == nil {
		return ports.ErrDockerUnavailable
	}
	if err := m.docker.Remove(ctx, id); err != nil {
		return err
	}
	m.dockerReviews.forget(id)
	project, err := m.loadProject(ctx, projectID)
	if err != nil {
		return err
	}
	if err := m.discardDockerClones(ctx, project, string(id)); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(m.dataDir, "prompts", string(id))); err != nil {
		return errors.Errorf("remove the reviewer's prompts: %w", err)
	}
	return os.RemoveAll(box.DockerState(filepath.Join(m.dataDir, "worktrees", box.DockerDir, string(projectID), string(id))))
}

func (m *Manager) stopReviewContainers(ctx context.Context) error {
	if m.docker == nil || m.docker.Installed() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	running, err := m.docker.RunningSessions(ctx)
	if errors.Is(err, ports.ErrDockerUnavailable) {
		return nil
	}
	errs := []error{err}
	for _, id := range running {
		if box.DockerReview(string(id)) {
			errs = append(errs, m.docker.Stop(ctx, id))
		}
	}
	return errors.Join(errs...)
}

// DockerReviewSetup returns the project's approved setup, or nil.
func (m *Manager) DockerReviewSetup(ctx context.Context, project domain.ProjectID) (*domain.DockerSetup, error) {
	if m.docker == nil {
		return nil, ports.ErrDockerUnavailable
	}
	return m.docker.Setup(ctx, project)
}
