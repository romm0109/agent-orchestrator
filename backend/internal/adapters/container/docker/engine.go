// Package docker runs Docker mode sessions: each worker's agent, terminals and
// setup commands run in one container that shares only that worker's files.
package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/attribution"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/skillassets"
)

//go:embed Dockerfile
var dockerfile []byte

const (
	ghVersion = "2.88.0"

	dataLabel  = "ao.docker.data"
	loginLabel = "ao.docker.login"

	probeTimeout = 15 * time.Second
)

var agentPackages = map[domain.AgentHarness]string{
	domain.HarnessClaudeCode: "@anthropic-ai/claude-code",
	domain.HarnessCodex:      "@openai/codex",
}

// Options is what the engine needs from the daemon.
type Options struct {
	DataDir string
	// Port is the daemon's loopback port.
	Port int
	// Executable is the ao that sessions run on this computer.
	Executable func() (string, error)
	// AgentBinary finds the user's own agent, whose version the image gets.
	AgentBinary func(context.Context, domain.AgentHarness) (string, error)
	// GitHubToken is the user's GitHub login.
	GitHubToken func(context.Context) (string, error)
	// ACPRuntime is the folder of the packaged Claude chat runtime.
	ACPRuntime func(context.Context) (string, error)
	Log        *slog.Logger
}

// Engine starts and enters the containers of Docker mode sessions.
type Engine struct {
	opts     Options
	ctx      context.Context
	locks    sync.Map
	assetsMu sync.Mutex
	loginsMu sync.Mutex
	bridgeMu sync.Mutex
	bridges  map[string]*bridge
}

// New returns an engine whose connections to containers end with ctx.
func New(ctx context.Context, opts Options) *Engine {
	return &Engine{opts: opts, ctx: ctx, bridges: map[string]*bridge{}}
}

func (e *Engine) root() string { return filepath.Join(e.opts.DataDir, "docker") }

func dockerBinary() (string, error) {
	if runtime.GOOS == "windows" {
		return "", errors.Errorf("%w: it needs macOS or Linux", ports.ErrDockerUnavailable)
	}
	if path, err := exec.LookPath("docker"); err == nil {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	for _, path := range []string{
		"/usr/local/bin/docker", "/opt/homebrew/bin/docker",
		"/Applications/Docker.app/Contents/Resources/bin/docker",
		filepath.Join(home, ".docker", "bin", "docker"), filepath.Join(home, ".orbstack", "bin", "docker"),
	} {
		if info, err := os.Stat(path); err == nil && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return "", errors.Errorf("%w: Docker is not installed", ports.ErrDockerUnavailable)
}

func (e *Engine) docker(ctx context.Context, args ...string) (string, error) {
	return e.dockerInput(ctx, nil, args...)
}

func (e *Engine) dockerInput(ctx context.Context, stdin []byte, args ...string) (string, error) {
	binary, err := dockerBinary()
	if err != nil {
		return "", err
	}
	cmd := aoprocess.CommandContext(ctx, binary, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.Errorf("docker %s: %w: %s", args[0], err, tail(stderr.String(), 800))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func tail(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) > limit {
		text = text[len(text)-limit:]
	}
	return text
}

// Check reports why this computer cannot run a container now.
func (e *Engine) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := e.docker(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil && !errors.Is(err, ports.ErrDockerUnavailable) {
		return errors.Errorf("%w: open Docker and try again (%w)", ports.ErrDockerUnavailable, err)
	}
	return err
}

func (e *Engine) lock(name string) func() {
	value, _ := e.locks.LoadOrStore(name, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (e *Engine) dataKey() string { return digest(e.opts.DataDir) }

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:12]
}

func (e *Engine) containerName(session string) string { return "ao-" + e.dataKey() + "-" + session }

// Prepare starts the container of the session whose clone is root, building
// the agent's image the first time.
func (e *Engine) Prepare(ctx context.Context, root string) error {
	_, err := e.ensure(ctx, root)
	return err
}

func (e *Engine) ensure(ctx context.Context, root string) (string, error) {
	session := filepath.Base(root)
	harness := domain.AgentHarness(box.DockerAgent(e.opts.DataDir, session))
	if !e.Supports(harness) {
		return "", errors.Errorf("session %s has no Docker mode agent", session)
	}
	name := e.containerName(session)
	defer e.lock(name)()

	assets, err := e.syncAssets(ctx)
	if err != nil {
		return "", err
	}
	if err := e.syncGitHub(ctx); err != nil {
		return "", err
	}
	login, err := e.syncLogin(ctx, session, harness)
	if err != nil {
		return "", err
	}
	state, err := e.docker(ctx, "ps", "-a", "--no-trunc", "--filter", "name=^/"+name+"$",
		"--format", `{{.State}} {{.Label "`+loginLabel+`"}}`)
	if err != nil {
		return "", errors.Errorf("%w: open Docker and try again (%w)", ports.ErrDockerUnavailable, err)
	}
	status, current, _ := strings.Cut(state, " ")
	if status != "" && current != filepath.Base(login) {
		if _, err := e.docker(ctx, "rm", "-f", name); err != nil {
			return "", err
		}
		status = ""
	}
	switch status {
	case "running":
	case "":
		image, err := e.ensureImage(ctx, harness)
		if err != nil {
			return "", err
		}
		args, err := e.runArgs(name, root, session, image, login)
		if err != nil {
			return "", err
		}
		if _, err := e.docker(ctx, args...); err != nil {
			_, _ = e.docker(context.WithoutCancel(ctx), "rm", "-f", name)
			return "", err
		}
	case "paused":
		if _, err := e.docker(ctx, "unpause", name); err != nil {
			return "", err
		}
	default:
		if _, err := e.docker(ctx, "start", name); err != nil {
			return "", err
		}
	}
	if err := e.linkAssets(ctx, name, assets); err != nil {
		return "", err
	}
	if err := e.connect(ctx, name, session); err != nil {
		return "", err
	}
	return name, nil
}

// Remove removes the session's container.
func (e *Engine) Remove(ctx context.Context, session domain.SessionID) error {
	_, err := e.docker(ctx, "rm", "-f", e.containerName(string(session)))
	return err
}

// Supports reports whether harness can run in a container.
func (*Engine) Supports(harness domain.AgentHarness) bool { return agentPackages[harness] != "" }

// ContainerURL is how a container reaches one of the daemon's own URLs.
func (e *Engine) ContainerURL(url string) string {
	for _, host := range []string{"127.0.0.1", "localhost"} {
		prefix := fmt.Sprintf("http://%s:%d", host, e.opts.Port)
		if rest, ok := strings.CutPrefix(url, prefix); ok && (rest == "" || rest[0] == '/') {
			return fmt.Sprintf("http://127.0.0.1:%d%s", containerPort, rest)
		}
	}
	return url
}

type mount struct {
	path     string
	readOnly bool
}

func (e *Engine) runArgs(name, root, session, image, login string) ([]string, error) {
	data := e.opts.DataDir
	mounts := []mount{
		{path: root}, {path: box.DockerRepos(root)}, {path: login},
		{path: filepath.Join(data, "artifacts", session)}, {path: filepath.Join(data, "canvas", session)},
		{path: runDir(root), readOnly: true},
		{path: filepath.Join(data, "prompts", session), readOnly: true},
		{path: filepath.Join(data, "attachments", session), readOnly: true},
		{path: skillassets.Dir(data), readOnly: true}, {path: skillassets.BugTriageDir(data), readOnly: true},
		{path: attribution.HooksDir(data), readOnly: true},
		{path: e.assetsDir(), readOnly: true}, {path: e.gitHubDir(), readOnly: true},
	}
	owner := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	args := []string{
		"run", "-d", "--init", "--name", name, "--hostname", session,
		"--label", dockerreap.SessionLabel + "=" + session,
		"--label", dataLabel + "=" + e.dataKey(), "--label", loginLabel + "=" + filepath.Base(login),
		"--user", owner, "--security-opt", "no-new-privileges",
		"--tmpfs", fmt.Sprintf("%s:uid=%d,gid=%d,mode=0700", data, os.Getuid(), os.Getgid()),
		"--workdir", root,
		"-e", "AO_SESSION_ID=" + session, "-e", "AO_DATA_DIR=" + data, "-e", "AO_RUN_FILE=" + runFile(root),
		"-e", "AO_GH_TOKEN_FILE=" + e.ghTokenFile(), "-e", "GIT_CONFIG_SYSTEM=" + e.gitConfigFile(),
	}
	if os.Getuid() == 0 {
		args = append(args, "-e", "IS_SANDBOX=1")
	}
	for _, m := range mounts {
		if strings.Contains(m.path, ",") {
			return nil, errors.Errorf("Docker cannot share a folder with a comma in its name: %s", m.path)
		}
		if err := os.MkdirAll(m.path, 0o700); err != nil {
			return nil, errors.Errorf("create shared folder: %w", err)
		}
		value := "type=bind,source=" + m.path + ",target=" + m.path
		if m.readOnly {
			value += ",readonly"
		}
		args = append(args, "--mount", value)
	}
	return append(args, image, "sleep", "infinity"), nil
}

func (e *Engine) ensureImage(ctx context.Context, harness domain.AgentHarness) (string, error) {
	pkg := agentPackages[harness] + "@" + e.agentVersion(ctx, harness)
	uid, gid := strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
	image := "ao-agent-" + string(harness) + ":" + digest(string(dockerfile), pkg, uid, gid, ghVersion)
	defer e.lock(image)()
	if found, err := e.docker(ctx, "images", "-q", image); err != nil {
		return "", err
	} else if found != "" {
		return image, nil
	}
	e.opts.Log.Info("building Docker mode image", "image", image, "package", pkg)
	_, err := e.dockerInput(ctx, dockerfile, "build", "--tag", image,
		"--label", dataLabel+"="+e.dataKey(),
		"--build-arg", "AGENT_PACKAGE="+pkg, "--build-arg", "AGENT_UID="+uid, "--build-arg", "AGENT_GID="+gid,
		"--build-arg", "GH_VERSION="+ghVersion, "-")
	if err != nil {
		return "", errors.Errorf("build the agent's image: %w", err)
	}
	return image, nil
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?`)

func (e *Engine) agentVersion(ctx context.Context, harness domain.AgentHarness) string {
	binary, err := e.opts.AgentBinary(ctx, harness)
	if err != nil {
		return "latest"
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := aoprocess.CommandContext(ctx, binary, "--version").Output()
	if err != nil {
		return "latest"
	}
	if version := versionPattern.FindString(string(out)); version != "" {
		return version
	}
	return "latest"
}

// Enter is the box.EnterContainer of this engine.
func (e *Engine) Enter(ctx context.Context, root, dir string, argv, env []string) ([]string, error) {
	values := map[string]string{}
	for _, entry := range env {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}
	name, err := e.ensure(ctx, root)
	if err != nil {
		return nil, err
	}
	executable, err := e.opts.Executable()
	if err != nil {
		return nil, errors.Errorf("find ao: %w", err)
	}
	binary, err := dockerBinary()
	if err != nil {
		return nil, err
	}
	args := []string{executable, "container-exec", "--docker", binary, "--container", name, "--dir", dir}
	for _, key := range containerEnv(values, os.Environ()) {
		args = append(args, "--env", key)
	}
	return append(append(args, "--"), containerArgv(argv)...), nil
}

var hostEnv = []string{
	"PATH", "HOME", "SHELL", "TMPDIR", "USER", "LOGNAME", "PWD", "OLDPWD", "SHLVL", "_", "ZDOTDIR", "BASH_ENV", "ENV",
	"SSH_AUTH_SOCK", "SSH_AGENT_PID", "AO_PORT", "AO_ACP_RUNTIME_DIR", "AO_CLAUDE_ACP_COMMAND", "AO_CLOUDFLARED_PATH",
	"CLAUDE_CODE_EXECUTABLE", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "CODEX_SQLITE_HOME", "NODE_OPTIONS", "NODE_EXTRA_CA_CERTS",
}

var agentEnvPrefixes = []string{"AO_", "ANTHROPIC_", "OPENAI_", "CODEX_", "CLAUDE_CODE_USE_", "CLAUDE_CODE_OAUTH_TOKEN"}

// containerEnv picks the variables a container program gets: those the session
// sets, and the agent's own. The rest describe this computer. The values stay
// off the command line, which other users of the computer can read.
func containerEnv(values map[string]string, daemon []string) []string {
	inherited := map[string]string{}
	for _, entry := range daemon {
		key, value, _ := strings.Cut(entry, "=")
		inherited[key] = value
	}
	keys := []string{"TERM", "COLORTERM"}
	for key, value := range values {
		if slices.Contains(hostEnv, key) || slices.Contains(keys, key) || strings.HasPrefix(key, "DYLD_") || strings.HasPrefix(key, "LD_") {
			continue
		}
		own, ok := inherited[key]
		if !ok || own != value || slices.ContainsFunc(agentEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	if values["CLAUDE_CODE_EXECUTABLE"] != "" {
		keys = append(keys, "CLAUDE_CODE_EXECUTABLE=/usr/local/bin/claude")
	}
	return keys
}

var containerPrograms = []string{"node", "claude", "codex"}

// containerArgv names the image's own copy of each program that argv finds on
// this computer.
func containerArgv(argv []string) []string {
	mapped := slices.Clone(argv)
	for i, arg := range mapped {
		if !filepath.IsAbs(arg) {
			continue
		}
		switch base := filepath.Base(arg); {
		case slices.Contains(containerPrograms, base):
			mapped[i] = base
		case i == 0 && slices.Contains([]string{"zsh", "bash", "fish"}, base):
			mapped[i] = "bash"
		}
	}
	return mapped
}
