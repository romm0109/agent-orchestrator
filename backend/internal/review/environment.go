package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/harnessendpoint"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

const (
	environmentManifest       = "environment.json"
	environmentPrepareTimeout = 100 * time.Second
	// environmentEndGrace lets the reviewer's own submit command return before
	// everything it started is stopped.
	environmentEndGrace = 10 * time.Second
	// noLoginToken outranks a login gh keeps in the system keyring, and is not
	// valid anywhere.
	noLoginToken = "orchestrator-live-tester-has-no-login"
)

// Environment is what one reviewer that runs project code gets for itself: a
// checkout of the commit under review and, for live testing, a port and a
// browser. Its manifest outlives a daemon restart, so cleanup always finds it.
type Environment struct {
	root string
	// moved means the reviewer's usual path was still taken, so its previous
	// conversation cannot be reopened here.
	moved bool

	LaunchID    string           `json:"launchId"`
	ReviewID    string           `json:"reviewId"`
	WorkerID    domain.SessionID `json:"workerId"`
	RunID       string           `json:"runId"`
	LiveTesting bool             `json:"liveTesting"`
	Port        int              `json:"port,omitempty"`
	CreatedAt   time.Time        `json:"createdAt"`
	// Container is the session name of a Docker mode reviewer's own container.
	Container domain.SessionID `json:"container,omitempty"`
	ProjectID domain.ProjectID `json:"projectId,omitempty"`
	// Checkout is the reviewed repository in that container's clone.
	Checkout string `json:"checkout,omitempty"`

	harness         domain.ReviewerHarness
	containerRoot   string
	containerEnv    map[string]string
	containerApps   *domain.DockerSetup
	targetBranch    string
	baseSHA         string
	lastTest        domain.ReviewRun
	browserDir      string
	hasBrowser      bool
	prTitle         string
	appInstructions string
}

func (e *Environment) checkout() string {
	if e.Checkout != "" {
		return e.Checkout
	}
	return filepath.Join(e.root, "checkout")
}

func (e *Environment) composeProject() string {
	return "ao-review-" + strings.ToLower(filepath.Base(e.root))
}

// environmentLauncher is the optional launcher side of reviewers with their
// own checkout.
type environmentLauncher interface {
	PrepareEnvironment(ctx context.Context, spec LaunchSpec, pr domain.PullRequest, appInstructions string) (*Environment, error)
	Environments() ([]*Environment, error)
	RemoveEnvironment(ctx context.Context, env *Environment) error
}

func (l *agentLauncher) environmentsRoot() string {
	return filepath.Join(l.dataDir, "reviewer-runtime", "live")
}

// PrepareEnvironment creates the reviewer's own checkout without touching the
// worker's. On failure it removes what it made.
func (l *agentLauncher) PrepareEnvironment(ctx context.Context, spec LaunchSpec, pr domain.PullRequest, appInstructions string) (*Environment, error) {
	if strings.TrimSpace(l.dataDir) == "" {
		return nil, errors.New("reviewer checkout data directory is required")
	}
	timeout := environmentPrepareTimeout
	if spec.Commits != nil {
		timeout = containerPrepareTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := os.MkdirAll(l.environmentsRoot(), 0o700); err != nil {
		return nil, errors.Errorf("create reviewer checkout directory: %w", err)
	}
	// The same path every time, because agents file a conversation under it.
	// Short, because the browser's socket path below it has a 103-byte limit.
	digest := sha256.Sum256([]byte(spec.ReviewSessionID))
	root := filepath.Join(l.environmentsRoot(), "r"+hex.EncodeToString(digest[:5]))
	moved := false
	err := os.Mkdir(root, 0o700)
	if errors.Is(err, fs.ErrExist) {
		moved = true
		root, err = os.MkdirTemp(l.environmentsRoot(), "r")
	}
	if err != nil {
		return nil, errors.Errorf("create reviewer checkout directory: %w", err)
	}
	env := &Environment{
		root: root, moved: moved, LaunchID: spec.LaunchID, ReviewID: spec.ReviewSessionID, WorkerID: spec.WorkerID, RunID: spec.RunID,
		LiveTesting: spec.Capabilities.LiveTesting, CreatedAt: time.Now().UTC(),
		prTitle: pr.Title, appInstructions: strings.TrimSpace(appInstructions), targetBranch: pr.TargetBranch,
	}
	fill := l.fillEnvironment
	if spec.Commits != nil {
		fill = l.fillContainer
	}
	if err := fill(ctx, env, spec, pr); err != nil {
		if env.Container != "" {
			if removeErr := l.removeContainer(context.WithoutCancel(ctx), env); removeErr != nil {
				return nil, errors.Join(err, removeErr)
			}
		}
		if removeErr := removeTree(root); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
		return nil, err
	}
	return env, nil
}

func (l *agentLauncher) fillEnvironment(ctx context.Context, env *Environment, spec LaunchSpec, pr domain.PullRequest) error {
	if env.LiveTesting {
		for _, dir := range []string{"browser", "gh", "glab"} {
			if err := os.Mkdir(filepath.Join(env.root, dir), 0o700); err != nil {
				return errors.Errorf("create live test directory: %w", err)
			}
		}
		for name, content := range map[string]string{"gitconfig": "", filepath.Join("browser", "config.json"): "{}\n"} {
			if err := os.WriteFile(filepath.Join(env.root, name), []byte(content), 0o600); err != nil {
				return errors.Errorf("create live test configuration: %w", err)
			}
		}
		port, err := freeLoopbackPort(ctx)
		if err != nil {
			return err
		}
		env.Port = port
		env.browserDir, env.hasBrowser = l.browser()
	}
	if err := env.save(); err != nil {
		return err
	}
	if err := env.cloneCheckout(ctx, spec.WorkspacePath, spec.TargetSHA, pr.BaseSHA); err != nil {
		return err
	}
	if last := spec.LastLiveTest; last.TargetSHA != "" && env.ensureCommit(ctx, last.TargetSHA) == nil {
		env.lastTest = last
	}
	return nil
}

func (e *Environment) save() error {
	raw, err := json.Marshal(e)
	if err != nil {
		return errors.Errorf("encode reviewer checkout manifest: %w", err)
	}
	if err := harnessendpoint.WriteFileAtomic(filepath.Join(e.root, environmentManifest), raw); err != nil {
		return errors.Errorf("write reviewer checkout manifest: %w", err)
	}
	return nil
}

func (e *Environment) cloneCheckout(ctx context.Context, source, targetSHA, baseSHA string) error {
	if _, err := runGit(ctx, "clone", "--quiet", "--shared", "--no-checkout", "--template=", "--", source, e.checkout()); err != nil {
		return errors.Errorf("create reviewer checkout: %w", err)
	}
	origin, err := runGit(ctx, "-C", source, "remote", "get-url", "origin")
	if err != nil {
		return errors.Errorf("read repository address for reviewer checkout: %w", err)
	}
	if err := e.git(ctx, "remote", "set-url", "origin", withoutUserInfo(origin)); err != nil {
		return err
	}
	if err := e.git(ctx, "remote", "set-url", "--push", "origin", "disabled-for-reviewers"); err != nil {
		return err
	}
	if err := e.ensureCommit(ctx, targetSHA); err != nil {
		return err
	}
	if baseSHA != "" && e.ensureCommit(ctx, baseSHA) == nil {
		e.baseSHA = baseSHA
	}
	return e.git(ctx, "-c", "core.hooksPath="+os.DevNull, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", targetSHA)
}

func (e *Environment) ensureCommit(ctx context.Context, sha string) error {
	if e.git(ctx, "cat-file", "-e", sha+"^{commit}") == nil {
		return nil
	}
	return e.git(ctx, "fetch", "--quiet", "--no-tags", "origin", sha)
}

func (e *Environment) git(ctx context.Context, args ...string) error {
	if _, err := runGit(ctx, append([]string{"-C", e.checkout()}, args...)...); err != nil {
		return errors.Errorf("prepare reviewer checkout: %w", err)
	}
	return nil
}

func runGit(ctx context.Context, args ...string) (string, error) {
	cmd := aoprocess.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", errors.Errorf("git: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", errors.Errorf("git: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func withoutUserInfo(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return raw
	}
	parsed.User = nil
	return parsed.String()
}

func freeLoopbackPort(ctx context.Context) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, errors.Errorf("find a free port for the live test: %w", err)
	}
	defer func() { _ = listener.Close() }()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("find a free port for the live test: not a TCP address")
	}
	return addr.Port, nil
}

// browser finds the agent-browser the app ships next to the daemon, or one on
// PATH, which needs no directory added.
func (l *agentLauncher) browser() (dir string, found bool) {
	name := "agent-browser"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if executable, err := l.executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		bundled := filepath.Join(filepath.Dir(filepath.Dir(executable)), "agent-browser", name)
		if info, err := os.Stat(bundled); err == nil && info.Mode().IsRegular() {
			return filepath.Dir(bundled), true
		}
	}
	_, err := exec.LookPath("agent-browser")
	return "", err == nil
}

// shellEnv is what a live tester's processes get on top of the usual reviewer
// environment. It withholds the user's Git and GitHub logins.
func (e *Environment) shellEnv() map[string]string {
	if e.Container != "" {
		return e.containerShellEnv()
	}
	if !e.LiveTesting {
		return nil
	}
	port := strconv.Itoa(e.Port)
	env := map[string]string{
		"PORT":                     port,
		"AO_REVIEW_APP_PORT":       port,
		"COMPOSE_PROJECT_NAME":     e.composeProject(),
		"GIT_CONFIG_GLOBAL":        filepath.Join(e.root, "gitconfig"),
		"GIT_CONFIG_NOSYSTEM":      "1",
		"GIT_TERMINAL_PROMPT":      "0",
		"GIT_SSH_COMMAND":          "ssh -F /dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityFile=/dev/null -o IdentityAgent=none",
		"GH_CONFIG_DIR":            filepath.Join(e.root, "gh"),
		"GLAB_CONFIG_DIR":          filepath.Join(e.root, "glab"),
		"GH_TOKEN":                 noLoginToken,
		"GH_ENTERPRISE_TOKEN":      noLoginToken,
		"AGENT_BROWSER_SOCKET_DIR": filepath.Join(e.root, "browser"),
		"AGENT_BROWSER_PROFILE":    filepath.Join(e.root, "browser", "profile"),
		"AGENT_BROWSER_SESSION":    "live",
		"AGENT_BROWSER_CONFIG":     filepath.Join(e.root, "browser", "config.json"),
	}
	for _, name := range ports.GitLoginEnv {
		if _, set := env[name]; !set {
			env[name] = ""
		}
	}
	return env
}

// Environments lists every reviewer environment still on disk. A directory
// without a readable manifest was abandoned before any reviewer started.
func (l *agentLauncher) Environments() ([]*Environment, error) {
	if strings.TrimSpace(l.dataDir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(l.environmentsRoot())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, errors.Errorf("list reviewer checkouts: %w", err)
	}
	var environments []*Environment
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		env := &Environment{root: filepath.Join(l.environmentsRoot(), entry.Name())}
		raw, err := os.ReadFile(filepath.Join(env.root, environmentManifest))
		if err != nil || json.Unmarshal(raw, env) != nil {
			info, infoErr := entry.Info()
			if infoErr != nil {
				continue
			}
			env = &Environment{root: env.root, CreatedAt: info.ModTime()}
		}
		environments = append(environments, env)
	}
	return environments, nil
}

// RemoveEnvironment stops everything still running from env, then deletes it.
// A process it cannot confirm gone keeps the directory for the next attempt.
func (l *agentLauncher) RemoveEnvironment(ctx context.Context, env *Environment) error {
	if env.LaunchID != "" {
		if err := l.stopStrays(ctx, env); err != nil {
			return err
		}
	}
	if env.Container != "" {
		if err := l.removeContainer(ctx, env); err != nil {
			return err
		}
	}
	if env.LiveTesting && l.reapCompose != nil {
		if err := l.reapCompose(ctx, env.composeProject()); err != nil {
			slog.Default().WarnContext(ctx, "remove live test containers", "project", env.composeProject(), "err", err)
			return err
		}
	}
	return removeTree(env.root)
}

// stopStrays kills processes that left the reviewer's process tree, such as a
// server started in the background or the browser.
func (l *agentLauncher) stopStrays(ctx context.Context, env *Environment) error {
	hooks := l.forceStopHooks()
	identities, err := hooks.identities(ctx)
	if err != nil {
		return errors.Errorf("read process identities: %w", err)
	}
	pids, err := aoprocess.TaggedPIDs(ctx, sessionmanager.EnvRuntimeLaunchID+"="+env.LaunchID, env.root)
	if err != nil {
		return err
	}
	var strays []capturedProcess
	for _, pid := range pids {
		if identity, ok := identities[pid]; ok && identity.Known() {
			strays = append(strays, capturedProcess{pid: pid, start: identity.Start, startedAt: identity.StartedAt})
		}
	}
	if extended, err := extendTree(strays, identities); err == nil {
		strays = extended
	}
	remaining, err := killTreeSurvivors(ctx, strays, hooks)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return errors.Errorf("%d live test processes are not confirmed gone", len(remaining))
	}
	return nil
}

// removeTree deletes root, first making read-only directories writable: Go's
// module cache and some package managers leave those behind.
func removeTree(root string) error {
	if err := os.RemoveAll(root); err == nil {
		return nil
	}
	if dir, err := os.OpenRoot(root); err == nil {
		_ = fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = dir.Chmod(path, 0o700)
			}
			return nil
		})
		_ = dir.Close()
	}
	if err := os.RemoveAll(root); err != nil {
		return errors.Errorf("remove reviewer checkout: %w", err)
	}
	return nil
}

var _ environmentLauncher = (*agentLauncher)(nil)
