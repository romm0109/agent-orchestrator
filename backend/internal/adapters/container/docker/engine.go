// Package docker runs each Docker mode worker in its own container.
package docker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/attribution"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/skillassets"
)

//go:embed Dockerfile
var dockerfile []byte

const (
	ghVersion   = "2.88.0"
	glabVersion = "1.141.0"

	dataLabel  = "ao.docker.data"
	loginLabel = "ao.docker.login"

	probeTimeout = 15 * time.Second
)

// Options is what the engine needs from the daemon.
type Options struct {
	DataDir    string
	Port       int
	Executable func() (string, error)
	// The image gets the version of the user's own agent.
	AgentBinary func(context.Context, domain.AgentHarness) (string, error)
	// AgentAuth is whether the user's own agent is signed in.
	AgentAuth   func(context.Context, domain.AgentHarness) ports.AgentAuthStatus
	GitHubToken func(context.Context) (string, error)
	// GitLabLogins returns a token for each GitLab host the daemon may use.
	GitLabLogins func(context.Context) []GitLabLogin
	ACPRuntime   func(context.Context) (string, error)
	// Setup returns the project's approved setup, or nil.
	Setup func(context.Context, domain.ProjectID) (*domain.DockerSetup, error)
	// ProjectEnv returns the project's variables.
	ProjectEnv func(context.Context, domain.ProjectID) (map[string]string, error)
	// Limits returns what each container of the project may use.
	Limits func(context.Context, domain.ProjectID) (domain.DockerLimits, error)
	Log    *slog.Logger
}

// GitLabLogin is a token for one GitLab host, which may include a port.
type GitLabLogin struct{ Host, Token string }

// Engine runs the containers of Docker mode sessions.
type Engine struct {
	opts     Options
	ctx      context.Context
	locks    sync.Map
	assetsMu sync.Mutex
	loginsMu sync.Mutex
	bridgeMu sync.Mutex
	bridges  map[string]*bridge
	tries    sync.Map
	appsMu   sync.Mutex
	starts   map[string]*appStart
	used     sync.Map
	sync     agentSync
}

// New returns an engine whose connections to containers end with ctx.
func New(ctx context.Context, opts Options) *Engine {
	return &Engine{opts: opts, ctx: ctx, bridges: map[string]*bridge{}, starts: map[string]*appStart{}}
}

func (*Engine) goos() string { return runtime.GOOS }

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
	return "", ports.ErrDockerNotInstalled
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
		detail := tail(stderr.String(), 800)
		if args[0] == "build" {
			detail = buildFailure(stderr.String())
		}
		err = errors.Errorf("docker %s: %w: %s", args[0], err, detail)
		switch output := strings.ToLower(stderr.String()); {
		case strings.Contains(output, "cannot connect to the docker daemon"), strings.Contains(output, "failed to connect to the docker api"), strings.Contains(output, "error during connect"):
			return "", errors.Errorf("%w: %w", ports.ErrDockerUnavailable, err)
		case strings.Contains(output, "no space left on device"):
			return "", errors.Errorf("%w: %w", ports.ErrDockerDiskFull, err)
		}
		return "", err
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
	mu, _ := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (e *Engine) dataKey() string { return digest(e.opts.DataDir) }

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:12]
}

func (e *Engine) containerName(session string) string { return "ao-" + e.dataKey() + "-" + session }

// Prepare starts the container of the session whose clone is root.
func (e *Engine) Prepare(ctx context.Context, root string) error {
	_, _, err := e.ensure(ctx, root)
	return err
}

func (e *Engine) ensure(ctx context.Context, root string) (name string, created bool, err error) {
	session := filepath.Base(root)
	harness := domain.AgentHarness(box.DockerAgent(e.opts.DataDir, session))
	if !e.Supports(harness) {
		return "", false, errors.Errorf("session %s has no Docker mode agent", session)
	}
	name = e.containerName(session)
	defer e.lock(name)()
	e.used.Store(session, time.Now())
	try := e.tryOf(session)
	review := box.DockerReview(session)

	assets, err := e.syncAssets(ctx)
	if err != nil {
		return "", false, err
	}
	login := ""
	if try == nil {
		syncLogin := e.syncCodeHosts
		if review {
			syncLogin = func(context.Context) error { return e.writeReviewGitConfig(root) }
		}
		if err := syncLogin(ctx); err != nil {
			return "", false, err
		}
		if login, err = e.syncLogin(ctx, session, harness); err != nil {
			return "", false, err
		}
	}
	setup, err := e.setupFor(ctx, root)
	if err != nil {
		return "", false, err
	}
	state, err := e.docker(ctx, "ps", "-a", "--no-trunc", "--filter", "name=^/"+name+"$",
		"--format", `{{.State}}|{{.Label "`+loginLabel+`"}}|{{.Label "`+setupLabel+`"}}`)
	if err != nil {
		return "", false, errors.Errorf("%w: open Docker and try again (%w)", ports.ErrDockerUnavailable, err)
	}
	status, labels, _ := strings.Cut(state, "|")
	current, applied, _ := strings.Cut(labels, "|")
	// A running worker keeps its setup until its container stops.
	outdated := status != "running" && applied != setupDigest(setup)
	if status != "" && (current != loginName(login) || outdated) {
		if _, err := e.docker(ctx, "rm", "-f", name); err != nil {
			return "", false, err
		}
		status = ""
	}
	switch status {
	case "running":
	case "":
		if err := e.checkDisk(ctx); err != nil {
			return "", false, err
		}
		image, err := e.ensureImage(ctx, harness)
		if err != nil {
			return "", false, err
		}
		if image, err = e.ensureSetupImage(ctx, root, image, setup); err != nil {
			return "", false, err
		}
		if e.wantsBrowser(session) {
			if image, err = e.ensureBrowserImage(ctx, image); err != nil {
				return "", false, err
			}
		}
		if err := e.ensureNetwork(ctx); err != nil {
			return "", false, err
		}
		args, err := e.runArgs(name, root, session, image, login, harness)
		if err != nil {
			return "", false, err
		}
		args, err = e.withSetup(ctx, args, name, root, session, setup)
		if err != nil {
			return "", false, err
		}
		limits, err := e.limitArgs(ctx, projectOf(root))
		if err != nil {
			return "", false, err
		}
		args = slices.Insert(args, len(args)-3, limits...)
		if _, err := e.docker(ctx, args...); err != nil {
			_, _ = e.docker(context.WithoutCancel(ctx), "rm", "-f", name)
			return "", false, err
		}
		if err := e.ownFolders(ctx, name, root, setup); err != nil {
			_, _ = e.docker(context.WithoutCancel(ctx), "rm", "-f", name)
			return "", false, err
		}
		created = true
	case "paused":
		if _, err := e.docker(ctx, "unpause", name); err != nil {
			return "", false, err
		}
	default:
		if err := e.applyLimits(ctx, name, projectOf(root)); err != nil {
			return "", false, err
		}
		if _, err := e.docker(ctx, "start", name); err != nil {
			return "", false, err
		}
	}
	if err := e.linkAssets(ctx, name, assets); err != nil {
		return "", false, err
	}
	if review {
		if err := e.blockGitHub(ctx, name); err != nil {
			return "", false, err
		}
	}
	if try != nil {
		return name, created, nil
	}
	if err := e.connect(ctx, name, session); err != nil {
		return "", false, err
	}
	return name, created, nil
}

// Remove removes the session's containers and their data.
func (e *Engine) Remove(ctx context.Context, session domain.SessionID) error {
	if e.tryOf(string(session)) == nil {
		e.cancelStart(string(session))
	}
	return e.removeLabeled(ctx, dockerreap.SessionLabel+"="+string(session))
}

// Supports reports whether harness can run in a container.
func (*Engine) Supports(harness domain.AgentHarness) bool { return recipes[harness].supported() }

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
	target   string
	readOnly bool
}

func (e *Engine) runArgs(name, root, session, image, login string, harness domain.AgentHarness) ([]string, error) {
	data := e.opts.DataDir
	mounts := []mount{
		{path: root}, {path: box.DockerRepos(root)},
		{path: filepath.Join(data, "artifacts", session)}, {path: filepath.Join(data, "canvas", session)},
		{path: runDir(root), readOnly: true},
		{path: filepath.Join(data, "prompts", session), readOnly: true},
		{path: filepath.Join(data, "attachments", session), readOnly: true},
		{path: skillassets.Dir(data), readOnly: true}, {path: skillassets.BugTriageDir(data), readOnly: true},
		{path: attribution.HooksDir(data), readOnly: true},
	}
	gitHub := login != ""
	if box.DockerReview(session) {
		mounts, gitHub = e.reviewMounts(root, session, harness), false
	}
	if gitHub {
		mounts = append(mounts, mount{path: e.gitHubDir(), readOnly: true})
	}
	private := make([]mount, 0, len(recipes[harness].sessionDirs))
	for _, dir := range recipes[harness].sessionDirs {
		own := strings.NewReplacer("<session>", session, "<session-hex>", hex.EncodeToString([]byte(session))).Replace(strings.TrimPrefix(dir, dataPrefix))
		private = append(private, mount{path: filepath.Join(data, filepath.FromSlash(own))})
	}
	args := []string{
		"run", "-d", "--init", "--name", name, "--hostname", session, "--add-host", appHost(session) + ":127.0.0.1",
		"--label", dockerreap.SessionLabel + "=" + session,
		"--label", dataLabel + "=" + e.dataKey(), "--label", loginLabel + "=" + loginName(login),
		// A connection must not take a port that container-forward listens on.
		"--network", e.networkName(), "--sysctl", "net.ipv4.ip_local_port_range=20000 32767",
		"--workdir", root,
		"-e", "AO_RUN_FILE=" + runFile(root),
	}
	if box.DockerReview(session) {
		args = append(args, "-e", "GIT_CONFIG_SYSTEM="+reviewGitConfig(root))
	} else {
		args = append(args, "-e", "AO_SESSION_ID="+session, "-e", "AO_GH_TOKEN_FILE="+e.ghTokenFile(), "-e", "GLAB_CONFIG_DIR="+e.glabDir(), "-e", "GIT_CONFIG_SYSTEM="+e.gitConfigFile())
	}
	shared, err := e.agentArgs(harness, login, slices.Concat(mounts, private))
	if err != nil {
		return nil, err
	}
	return slices.Concat(args, shared, []string{image, "sleep", "infinity"}), nil
}

// agentArgs are what every container of an agent needs, with or without a session.
func (e *Engine) agentArgs(harness domain.AgentHarness, login string, mounts []mount) ([]string, error) {
	data, kind := e.opts.DataDir, recipes[harness]
	args := []string{
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--security-opt", "no-new-privileges",
		"--tmpfs", fmt.Sprintf("%s:uid=%d,gid=%d,mode=0700", data, os.Getuid(), os.Getgid()),
		"-e", "AO_DATA_DIR=" + data,
	}
	if os.Getuid() == 0 {
		args = append(args, "-e", "IS_SANDBOX=1")
	}
	for _, entry := range kind.env {
		args = append(args, "-e", entry)
	}
	network, err := e.networkArgs()
	if err != nil {
		return nil, err
	}
	args = append(args, network...)
	mounts = append(mounts, mount{path: e.assetsDir(), readOnly: true})
	if login != "" {
		mounts = append(mounts, mount{path: login})
	}
	switch own, ok := logins[harness]; {
	case login == "":
		// A try-out has no login.
	case ok:
		if record, err := e.readLoginRecord(filepath.Base(login)); err == nil {
			mounts = append(mounts, mount{path: login, target: record.Home})
		}
		args = append(args, "-e", own.homeEnv+"="+login)
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, errors.Errorf("find the home folder: %w", err)
		}
		args = append(args, "-e", "HOME="+home, "-e", "XDG_CACHE_HOME=/home/agent/.cache")
		mounts = append(mounts, mount{path: login, target: home})
		for _, rel := range slices.Concat(kind.settings, kind.logins, []string{dataPrefix + "chat-bridge/" + string(harness)}) {
			if own, ok := strings.CutPrefix(rel, dataPrefix); ok && !slices.ContainsFunc(kind.settings, func(parent string) bool {
				rest, inside := within(rel, parent)
				return inside && rest != ""
			}) {
				mounts = append(mounts, mount{path: filepath.Join(login, copiedPath(rel)), target: filepath.Join(data, own)})
			}
		}
	}
	for _, m := range mounts {
		if m.target == "" {
			m.target = m.path
		}
		if strings.Contains(m.path+m.target, ",") {
			return nil, errors.Errorf("Docker cannot share a folder with a comma in its name: %s", m.path)
		}
		if err := os.MkdirAll(m.path, 0o700); err != nil {
			return nil, errors.Errorf("create shared folder: %w", err)
		}
		value := "type=bind,source=" + m.path + ",target=" + m.target
		if m.readOnly {
			value += ",readonly"
		}
		args = append(args, "--mount", value)
	}
	return args, nil
}

func loginName(login string) string {
	if login == "" {
		return ""
	}
	return filepath.Base(login)
}

func (e *Engine) ensureImage(ctx context.Context, harness domain.AgentHarness) (string, error) {
	label := []string{"--label", dataLabel + "=" + e.dataKey()}
	image, err := e.ensureAgentBase(ctx, harness, e.agentVersion(ctx, harness), label...)
	if err != nil {
		return "", errors.Errorf("build the agent's image: %w", err)
	}
	uid, gid := os.Getuid(), os.Getgid()
	account := fmt.Sprintf("useradd -o -M -d /home/agent -s /bin/bash -u %d -g %d agent && ", uid, gid)
	if uid == 0 {
		account = ""
	}
	file := fmt.Sprintf(`FROM %[1]s
RUN groupadd -o -g %[3]d agent && %[4]smkdir -p /home/agent/.cache /home/agent/.config && chown -R %[2]d:%[3]d /home/agent
ENV HOME=/home/agent
USER %[2]d:%[3]d
`, image, uid, gid, account)
	image = "ao-agent-" + string(harness) + ":" + digest(file)
	if err := e.ensureBuilt(ctx, image, file, label...); err != nil {
		return "", errors.Errorf("build the agent's image: %w", err)
	}
	return image, nil
}

// ensureAgentBase makes the parts of an agent's image that need the internet and
// are the same on every computer, so that a package can bring them.
func (e *Engine) ensureAgentBase(ctx context.Context, harness domain.AgentHarness, version string, extra ...string) (string, error) {
	node := cmp.Or(recipes[harness].node, defaultNode)
	system := systemImage(recipes[harness])
	if err := e.ensureBuilt(ctx, system, string(dockerfile), append([]string{
		"--build-arg", "NODE_VERSION=" + node, "--build-arg", "GH_VERSION=" + ghVersion, "--build-arg", "GLAB_VERSION=" + glabVersion,
	}, extra...)...); err != nil {
		return "", err
	}
	step, err := json.Marshal([]string{"sh", "-euc", useNetwork + recipes[harness].steps(version)})
	if err != nil {
		return "", errors.Errorf("describe the agent's image: %w", err)
	}
	file := fmt.Sprintf("FROM %s\nRUN %s %s\n", system, networkMounts, step)
	image := "ao-base-" + string(harness) + ":" + digest(file)
	return image, e.ensureBuilt(ctx, image, file, extra...)
}

// PackageImages builds what a computer with no internet needs of an agent's
// container: both bases, the agent's with the live tester's browser in it.
func (e *Engine) PackageImages(ctx context.Context, harness domain.AgentHarness, version string) ([]string, error) {
	image, err := e.ensureAgentBase(ctx, harness, version)
	if err != nil {
		return nil, err
	}
	return []string{systemImage(recipes[harness]), image}, e.build(ctx, image, "FROM "+image+"\n"+browserStep()+"\n")
}

func systemImage(kind recipe) string {
	return "ao-base:" + digest(string(dockerfile), cmp.Or(kind.node, defaultNode), ghVersion, glabVersion)
}

// buildFailure keeps the failed step's own output from what BuildKit prints.
func buildFailure(output string) string {
	_, step, found := strings.Cut(output, "\n > [")
	if !found {
		return tail(output, 800)
	}
	step, _, _ = strings.Cut(step, "\n------")
	if start := buildTime.FindStringIndex(step); start != nil {
		step = step[start[0]:]
	}
	return tail(buildTime.ReplaceAllString(step, ""), 800)
}

var buildTime = regexp.MustCompile(`(?m)^\d+\.\d+ `)

func (e *Engine) agentVersion(ctx context.Context, harness domain.AgentHarness) string {
	if recipes[harness].command == "ao" {
		return ""
	}
	binary, err := e.opts.AgentBinary(ctx, harness)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	for _, argument := range []string{"--version", "version"} {
		if out, err := aoprocess.CommandContext(ctx, binary, argument).Output(); err == nil {
			if version := containerlink.Version(string(out)); version != "" {
				return version
			}
		}
	}
	return ""
}

// Enter is the box.EnterContainer of this engine.
func (e *Engine) Enter(ctx context.Context, root, dir string, argv, env []string) ([]string, error) {
	values := map[string]string{}
	for _, entry := range env {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}
	harness := domain.AgentHarness(box.DockerAgent(e.opts.DataDir, filepath.Base(root)))
	name, created, err := e.ensure(ctx, root)
	if err != nil {
		return nil, err
	}
	if created && e.tryOf(sessionOf(root)) == nil {
		go func() {
			if err := e.InstallPackages(e.ctx, root); err != nil {
				e.opts.Log.Warn("cannot install the packages of a new container", "container", name, "error", err)
			}
		}()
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
	for _, key := range containerEnv(values, os.Environ(), recipes[harness]) {
		args = append(args, "--env", key)
	}
	urls, err := e.appURLs(ctx, name, sessionOf(root))
	if err != nil {
		return nil, err
	}
	for key, value := range urls {
		args = append(args, "--env", key+"="+value)
	}
	own, _ := e.opts.AgentBinary(ctx, harness)
	return append(append(args, "--"), containerArgv(argv, executable, own, recipes[harness].command)...), nil
}

var hostEnv = []string{
	"PATH", "HOME", "SHELL", "TMPDIR", "USER", "LOGNAME", "PWD", "OLDPWD", "SHLVL", "_", "ZDOTDIR", "BASH_ENV", "ENV",
	"SSH_AUTH_SOCK", "SSH_AGENT_PID", "AO_PORT", "AO_ACP_RUNTIME_DIR", "AO_CLAUDE_ACP_COMMAND", "AO_CLOUDFLARED_PATH",
	"CLAUDE_CODE_EXECUTABLE", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "CODEX_SQLITE_HOME", "NODE_OPTIONS", "NODE_EXTRA_CA_CERTS",
}

var agentEnvPrefixes = []string{"AO_", "ANTHROPIC_", "OPENAI_", "CODEX_", "CLAUDE_CODE_USE_", "CLAUDE_CODE_OAUTH_TOKEN"}

// These would point an agent back at this computer's own folders.
var folderEnv = []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}

// Other users of the computer can read a command line, so only names go on it.
func containerEnv(values map[string]string, daemon []string, kind recipe) []string {
	inherited := map[string]string{}
	for _, entry := range daemon {
		key, value, _ := strings.Cut(entry, "=")
		inherited[key] = value
	}
	keys := []string{"TERM", "COLORTERM"}
	// Some agents get a home of their own for each worker.
	if kind.usesHome() && values["HOME"] != "" && values["HOME"] != inherited["HOME"] {
		keys = append(keys, "HOME")
	}
	for key, value := range values {
		if slices.Contains(hostEnv, key) || slices.Contains(folderEnv, key) || slices.Contains(keys, key) || strings.HasPrefix(key, "DYLD_") || strings.HasPrefix(key, "LD_") {
			continue
		}
		own, ok := inherited[key]
		if !ok || own != value || slices.Contains(kind.keys, key) || slices.ContainsFunc(agentEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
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

// The image has its own copy of each program.
func containerArgv(argv []string, executable, own, command string) []string {
	mapped := slices.Clone(argv)
	for i, arg := range mapped {
		if own != "" && i > 1 && mapped[i-1] == "-c" && mapped[i-2] == "sh" {
			mapped[i] = strings.ReplaceAll(arg, own, "/usr/local/bin/"+command)
			continue
		}
		if !filepath.IsAbs(arg) {
			continue
		}
		switch base := filepath.Base(arg); {
		case arg == executable:
		case arg == own:
			mapped[i] = "/usr/local/bin/" + command
		case slices.Contains(containerPrograms, base):
			mapped[i] = base
		case i == 0 && slices.Contains([]string{"zsh", "bash", "fish"}, base):
			mapped[i] = "bash"
		case i == 0:
			mapped[i] = base
		}
	}
	return mapped
}
