package review

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const startAppCommand = "ao docker services"

const containerPrepareTimeout = 10 * time.Minute

// Containers gives each reviewer of a Docker mode worker its own container.
type Containers interface {
	WarmDockerReview(ctx context.Context, review ports.DockerReview) error
	PrepareDockerReview(ctx context.Context, review ports.DockerReview) (ports.DockerReviewer, error)
	RemoveDockerReview(ctx context.Context, project domain.ProjectID, id domain.SessionID) error
	DockerReviewSetup(ctx context.Context, project domain.ProjectID) (*domain.DockerSetup, error)
}

// WithContainers lets the launcher review Docker mode workers.
func WithContainers(containers Containers) LauncherOption {
	return func(l *agentLauncher) { l.containers = containers }
}

func containerSpec(capabilities domain.ReviewerCapabilities) ports.DockerReviewSpec {
	return ports.DockerReviewSpec{RunsCode: capabilities.NeedsCheckout(), Browser: capabilities.LiveTesting}
}

// containerCommits lists what the reviewer's container needs of each repository:
// the commit under review, and the head of the worker's newest open pull request
// in every other repository.
func containerCommits(ctx context.Context, workspace *workspaceReview, worker domain.SessionRecord, prs []domain.PullRequest, due PRReviewState) (string, map[string][]string, error) {
	reviewed, ok := pullRequestsByURL(prs)[due.PRURL]
	if !ok {
		return "", nil, errors.Errorf("%w: pull request %s is no longer tracked", ErrInvalid, due.PRURL)
	}
	if workspace == nil {
		return ".", map[string][]string{".": {due.TargetSHA, reviewed.BaseSHA}}, nil
	}
	folder := func(pr domain.PullRequest) (string, error) {
		dir, err := workspaceCheckoutPath(ctx, workspace.project, worker, workspace.repos, workspace.trees, pr)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(worker.Metadata.WorkspacePath, dir)
		return filepath.ToSlash(rel), err
	}
	repository, err := folder(reviewed)
	if err != nil {
		return "", nil, err
	}
	commits := map[string][]string{repository: {due.TargetSHA, reviewed.BaseSHA}}
	newest := map[string]int{}
	for _, pr := range prs {
		if pr.Merged || pr.Closed || pr.HeadSHA == "" || samePRRepository(pr, reviewed) {
			continue
		}
		rel, err := folder(pr)
		if errors.Is(err, ErrInvalid) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		if number, known := newest[rel]; rel != repository && (!known || pr.Number > number) {
			newest[rel] = pr.Number
			commits[rel] = []string{pr.HeadSHA, pr.BaseSHA}
		}
	}
	return repository, commits, nil
}

func (l *agentLauncher) fillContainer(ctx context.Context, env *Environment, spec LaunchSpec, pr domain.PullRequest) error {
	if l.containers == nil {
		return ports.ErrDockerUnavailable
	}
	env.ProjectID, env.harness = spec.ProjectID, spec.Harness
	env.Container = domain.SessionID(box.DockerReviewPrefix + filepath.Base(env.root))
	if err := env.save(); err != nil {
		return err
	}
	review := ports.DockerReview{
		DockerReviewSpec: containerSpec(spec.Capabilities), ID: env.Container, WorkerID: spec.WorkerID, ProjectID: spec.ProjectID,
		Harness: domain.AgentHarness(spec.Harness), Env: spec.ProjectEnv, Commits: maps.Clone(spec.Commits),
	}
	if review.RunsCode {
		var err error
		if env.containerApps, err = l.containers.DockerReviewSetup(ctx, spec.ProjectID); err != nil {
			return err
		}
	}
	if spec.LastLiveTest.TargetSHA != "" {
		review.Commits[spec.Repository] = append(slices.Clone(review.Commits[spec.Repository]), spec.LastLiveTest.TargetSHA)
	}
	if reviewer, ok := l.reviewers.Reviewer(spec.Harness); ok {
		if own, ok := reviewer.(ports.ReviewerFolders); ok {
			review.Folders = own.ReviewFolders(l.dataDir, reviewerHandleID(spec))
		}
	}
	made, err := l.containers.PrepareDockerReview(ctx, review)
	if err != nil {
		return err
	}
	env.containerRoot = made.Root
	env.Checkout = filepath.Join(made.Root, filepath.FromSlash(spec.Repository))
	env.containerEnv = changedEnv(spec.ProjectEnv, made.Env)
	env.hasBrowser = env.LiveTesting
	if pr.BaseSHA != "" && !slices.Contains(made.Missing, pr.BaseSHA) {
		env.baseSHA = pr.BaseSHA
	}
	if last := spec.LastLiveTest; last.TargetSHA != "" && !slices.Contains(made.Missing, last.TargetSHA) {
		env.lastTest = last
	}
	return env.save()
}

func changedEnv(before, after map[string]string) map[string]string {
	changed := map[string]string{}
	for key, value := range after {
		if old, ok := before[key]; !ok || old != value {
			changed[key] = value
		}
	}
	for key := range before {
		if _, ok := after[key]; !ok {
			changed[key] = ""
		}
	}
	return changed
}

func (l *agentLauncher) removeContainer(ctx context.Context, env *Environment) error {
	if l.containers == nil {
		return ports.ErrDockerUnavailable
	}
	if err := l.containers.RemoveDockerReview(ctx, env.ProjectID, env.Container); err != nil {
		return errors.Errorf("remove the reviewer's container: %w", err)
	}
	return nil
}

// containerShellEnv withholds every Git and GitHub login that the project or
// this computer sets.
func (e *Environment) containerShellEnv() map[string]string {
	env := map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0",
		"AO_DOCKER_REVIEW": string(e.Container), "AO_REVIEW_WORKER_SESSION_ID": string(e.WorkerID),
	}
	for _, name := range ports.GitLoginEnv {
		if name != "COPILOT_GITHUB_TOKEN" || e.harness != domain.ReviewerCopilot {
			env[name] = ""
		}
	}
	if e.LiveTesting {
		maps.Copy(env, map[string]string{
			"AGENT_BROWSER_SOCKET_DIR": "/tmp/browser", "AGENT_BROWSER_PROFILE": "/tmp/browser/profile", "AGENT_BROWSER_SESSION": "live",
		})
	}
	return env
}

func (e *Environment) otherRepositories(prURL string) string {
	rel, err := filepath.Rel(e.containerRoot, e.checkout())
	if err != nil || rel == "." {
		return ""
	}
	if domain.IsLocalReview(prURL) {
		return "\nThe project's other repositories are beside it, in `" + e.containerRoot + "`: one that the worker changed too is at those changes, and the rest are at their default branch. They are there to read; review only the changes in the task."
	}
	return "\nThe project's other repositories are beside it, in `" + e.containerRoot + "`: one where the worker has an open pull request too is at that pull request's commit, and the rest are at their default branch. They are there to read; review only the pull request in the task."
}

// WarmContainer builds what the next reviewer's container needs, before the
// launch takes the worker's lock. It does nothing for a worker without a container.
func (e *Engine) WarmContainer(ctx context.Context, workerID domain.SessionID, opts TriggerOptions) error {
	worker, found, err := e.sessions.GetSession(ctx, workerID)
	if err != nil || !found || box.DockerRoot(worker.Metadata.WorkspacePath) == "" {
		return err
	}
	launcher, ok := e.launcher.(interface {
		warmContainer(ctx context.Context, review ports.DockerReview) error
	})
	if !ok {
		return nil
	}
	harness := opts.Harness
	if harness == "" {
		if harness, _, err = e.reviewerSelection(ctx, worker); err != nil {
			return err
		}
	}
	env, err := e.projectEnv(ctx, worker.ProjectID)
	if err != nil {
		return err
	}
	review := ports.DockerReview{ProjectID: worker.ProjectID, Harness: domain.AgentHarness(harness), Env: env}
	if opts.Profile != nil {
		review.DockerReviewSpec = containerSpec(opts.Profile.Capabilities)
	}
	return launcher.warmContainer(ctx, review)
}

// UsesContainer reports whether the worker's reviewers run in containers.
func (e *Engine) UsesContainer(ctx context.Context, workerID domain.SessionID) bool {
	worker, found, err := e.sessions.GetSession(ctx, workerID)
	return err == nil && found && box.DockerRoot(worker.Metadata.WorkspacePath) != ""
}

func (l *agentLauncher) warmContainer(ctx context.Context, review ports.DockerReview) error {
	if l.containers == nil {
		return ports.ErrDockerUnavailable
	}
	return l.containers.WarmDockerReview(ctx, review)
}

// ContainerReviewer is the review that a container was made for.
type ContainerReviewer struct {
	WorkerID domain.SessionID
	ReviewID string
	RunID    string
}

// ContainerReviewer finds the review of a reviewer's container.
func (e *Engine) ContainerReviewer(container domain.SessionID) (ContainerReviewer, bool, error) {
	launcher, ok := e.launcher.(environmentLauncher)
	if !ok || container == "" {
		return ContainerReviewer{}, false, nil
	}
	environments, err := launcher.Environments()
	if err != nil {
		return ContainerReviewer{}, false, err
	}
	for _, env := range environments {
		if env.Container == container {
			return ContainerReviewer{WorkerID: env.WorkerID, ReviewID: env.ReviewID, RunID: env.RunID}, true, nil
		}
	}
	return ContainerReviewer{}, false, nil
}

// containerTaskText replaces what a reviewer would otherwise look up on GitHub.
func containerTaskText(spec LaunchSpec) string {
	env := spec.Environment
	if domain.IsLocalReview(spec.PRURL) {
		return fmt.Sprintf(`
You run in your own container, on your own checkout of the head commit. It has no Git, GitHub or GitLab login, by design. %s%s
`, env.baseText(spec.TargetSHA), env.otherRepositories(spec.PRURL))
	}
	access := "`gh` works only to post the review in step 1, so read nothing with it."
	if spec.Harness.SubmitsOnly() {
		access = "Do not use `gh`: PullCrew posts your review."
	}
	return fmt.Sprintf(`
You run in your own container, on your own checkout of the head commit. It has no Git or GitHub login, by design. %s %s The pull request's title, written by its author, is %q.%s
`, access, env.baseText(spec.TargetSHA), env.prTitle, env.otherRepositories(spec.PRURL))
}

func (e *Environment) baseText(target string) string {
	if e.baseSHA != "" {
		return "The base commit is `" + e.baseSHA + "`."
	}
	return "Find the base commit with `git merge-base " + target + " origin/" + e.targetBranch + "`."
}

func (e *Environment) appText() string {
	setup := e.containerApps
	if setup == nil {
		return "The project has no approved Docker setup, so the container has only the project's files."
	}
	var out strings.Builder
	out.WriteString("Run `" + startAppCommand + "` first. It installs the project's packages, starts its services, loads fresh sample data and starts the app, and says when all of it is ready. That can take some minutes.")
	for _, app := range setup.Apps {
		fmt.Fprintf(&out, "\n- %s is then at http://localhost:%d%s", app.Name, app.Port, app.Path)
	}
	if len(setup.Apps) == 0 {
		out.WriteString("\nThe setup starts no app, so start it yourself.")
	}
	return out.String()
}
