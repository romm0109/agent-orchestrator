package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	syncWorkers      = 3
	imageTimeout     = 30 * time.Minute
	agentTestTimeout = 3 * time.Minute
)

type agentSync struct {
	mu      sync.Mutex
	file    sync.Mutex
	finding int
	pending map[domain.AgentHarness]bool
	err     string
}

func (e *Engine) reportFile() string { return filepath.Join(e.root(), "agents.json") }

// AgentReport returns the last known state of each agent.
func (e *Engine) AgentReport() (ports.DockerAgentReport, error) {
	saved, err := e.readAgents()
	if err != nil {
		return ports.DockerAgentReport{}, err
	}
	e.sync.mu.Lock()
	defer e.sync.mu.Unlock()
	agents := slices.SortedFunc(maps.Values(saved), func(a, b ports.DockerAgent) int { return cmp.Compare(a.Agent, b.Agent) })
	for i := range agents {
		agents[i].CanSignIn = len(recipes[agents[i].Agent].login) > 0
	}
	return ports.DockerAgentReport{
		Running: e.sync.finding > 0 || len(e.sync.pending) > 0, Pending: slices.Sorted(maps.Keys(e.sync.pending)), Error: e.sync.err, Agents: agents,
	}, nil
}

func (e *Engine) readAgents() (map[domain.AgentHarness]ports.DockerAgent, error) {
	agents := map[domain.AgentHarness]ports.DockerAgent{}
	data, err := os.ReadFile(e.reportFile())
	if errors.Is(err, os.ErrNotExist) {
		return agents, nil
	}
	if err != nil {
		return nil, errors.Errorf("read the Docker mode agents: %w", err)
	}
	if err := json.Unmarshal(data, &agents); err != nil {
		return nil, errors.Errorf("read the Docker mode agents: %w", err)
	}
	return agents, nil
}

func (e *Engine) changeAgents(change func(map[domain.AgentHarness]ports.DockerAgent)) error {
	e.sync.file.Lock()
	defer e.sync.file.Unlock()
	agents, err := e.readAgents()
	if err != nil {
		return err
	}
	change(agents)
	data, err := json.Marshal(agents)
	if err != nil {
		return errors.Errorf("save the Docker mode agents: %w", err)
	}
	return writePrivate(e.reportFile(), data)
}

func (e *Engine) addFinding(delta int) {
	e.sync.mu.Lock()
	defer e.sync.mu.Unlock()
	e.sync.finding += delta
}

func (e *Engine) installedAgents(ctx context.Context) []domain.AgentHarness {
	var mu sync.Mutex
	var found []domain.AgentHarness
	var probes sync.WaitGroup
	for harness, kind := range recipes {
		probes.Go(func() {
			if kind.command != "ao" {
				if _, err := e.opts.AgentBinary(ctx, harness); err != nil {
					return
				}
			}
			mu.Lock()
			defer mu.Unlock()
			found = append(found, harness)
		})
	}
	probes.Wait()
	return found
}

// SyncAgents starts a sync of the installed agents, or of only the named ones,
// and returns before it ends.
func (e *Engine) SyncAgents(ctx context.Context, only []domain.AgentHarness) (ports.DockerAgentReport, error) {
	for _, harness := range only {
		if _, ok := recipes[harness]; !ok {
			return ports.DockerAgentReport{}, errors.Errorf("%w: PullCrew has no agent named %q", ports.ErrDockerAgentNotReady, harness)
		}
	}
	if err := e.Check(ctx); err != nil {
		return ports.DockerAgentReport{}, err
	}
	e.addFinding(1)
	agents := e.installedAgents(ctx)
	e.addFinding(-1)
	if len(only) == 0 {
		if err := e.changeAgents(func(saved map[domain.AgentHarness]ports.DockerAgent) {
			maps.DeleteFunc(saved, func(harness domain.AgentHarness, _ ports.DockerAgent) bool { return !slices.Contains(agents, harness) })
		}); err != nil {
			return ports.DockerAgentReport{}, err
		}
	} else {
		for _, harness := range only {
			if !slices.Contains(agents, harness) {
				return ports.DockerAgentReport{}, errors.Errorf("%w: %s is not installed on this computer", ports.ErrDockerAgentNotReady, harness)
			}
		}
		agents = only
	}
	e.sync.mu.Lock()
	if e.sync.pending == nil {
		e.sync.pending = map[domain.AgentHarness]bool{}
	}
	var started []domain.AgentHarness
	for _, harness := range agents {
		if !e.sync.pending[harness] {
			e.sync.pending[harness] = true
			started = append(started, harness)
		}
	}
	e.sync.err = ""
	e.sync.mu.Unlock()
	go e.syncAll(started)
	return e.AgentReport()
}

func (e *Engine) syncAll(agents []domain.AgentHarness) {
	slots := make(chan struct{}, syncWorkers)
	var work sync.WaitGroup
	for _, harness := range agents {
		work.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			_, err := e.syncAgent(e.ctx, harness, true)
			e.sync.mu.Lock()
			defer e.sync.mu.Unlock()
			delete(e.sync.pending, harness)
			if err != nil {
				e.sync.err = err.Error()
			}
		})
	}
	work.Wait()
}

func (e *Engine) syncAgent(ctx context.Context, harness domain.AgentHarness, interactive bool) (ports.DockerAgent, error) {
	defer e.lock("sync-" + string(harness))()
	result := e.tryAgent(ctx, harness, interactive)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	result.Agent, result.CheckedAt = harness, time.Now().UTC()
	return result, e.changeAgents(func(saved map[domain.AgentHarness]ports.DockerAgent) { saved[harness] = result })
}

func (e *Engine) tryAgent(ctx context.Context, harness domain.AgentHarness, interactive bool) ports.DockerAgent {
	kind := recipes[harness]
	if !kind.supported() {
		return ports.DockerAgent{State: ports.DockerAgentImpossible, Reason: kind.why}
	}
	failed := func(step string, err error) ports.DockerAgent {
		return ports.DockerAgent{State: ports.DockerAgentFailed, Reason: step + ": " + lastLines(err.Error())}
	}
	if _, err := e.syncAssets(ctx); err != nil {
		return failed("PullCrew could not prepare its own files", err)
	}
	if err := e.syncCodeHosts(ctx); err != nil {
		return failed("Your GitHub or GitLab login could not be copied", err)
	}
	built, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	image, err := e.ensureImage(built, harness)
	if err != nil {
		return failed("Its Linux version could not be installed", err)
	}
	login, texts, err := e.copyDefault(ctx, harness, kind, interactive)
	if err != nil {
		return failed("Its settings and login could not be copied", err)
	}
	check, err := e.testAgent(ctx, harness, image, login)
	if err != nil {
		return failed("It did not start in a container", err)
	}
	result := ports.DockerAgent{Version: check.Version, HostPrograms: hostPrograms(texts)}
	switch check.Auth {
	case ports.AgentAuthStatusAuthorized, ports.AgentAuthStatusConfigured:
		result.State = ports.DockerAgentReady
		return result
	}
	signIn := ""
	if len(kind.login) == 0 {
		signIn = " Add its API key on this computer, then sync again."
	}
	own := e.opts.AgentAuth(ctx, harness)
	switch {
	case own == ports.AgentAuthStatusUnauthorized:
		result.State, result.Reason = ports.DockerAgentNeedsSignIn, "It is not signed in on this computer either."+signIn
	case check.Auth == ports.AgentAuthStatusUnauthorized, own == ports.AgentAuthStatusAuthorized, own == ports.AgentAuthStatusConfigured:
		result.State, result.Reason = ports.DockerAgentNeedsSignIn, "Its login could not be copied from this computer."+signIn
	case e.copiedLogin(harness, kind, login):
		result.State, result.Reason = ports.DockerAgentUnconfirmed, "It starts in a container and its login was copied, but only its first task shows whether the login works."
	default:
		result.State, result.Reason = ports.DockerAgentUnconfirmed, "It starts in a container, but no login was found and it cannot tell whether it is signed in."
	}
	return result
}

func (e *Engine) copiedLogin(harness domain.AgentHarness, kind recipe, login string) bool {
	if own, ok := logins[harness]; ok {
		_, err := os.Stat(filepath.Join(login, own.file))
		return err == nil
	}
	return slices.ContainsFunc(kind.logins, func(rel string) bool {
		_, err := os.Stat(filepath.Join(login, copiedPath(rel)))
		return err == nil
	})
}

func lastLines(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(strings.Join(lines[max(0, len(lines)-4):], " "))
}

func (e *Engine) copyDefault(ctx context.Context, harness domain.AgentHarness, kind recipe, interactive bool) (string, map[string]string, error) {
	if own, ok := logins[harness]; ok {
		env := map[string]string{}
		name, record, err := own.locate(harness, env)
		if err != nil {
			return "", nil, err
		}
		e.loginsMu.Lock()
		defer e.loginsMu.Unlock()
		if saved, err := e.readLoginRecord(name); err == nil {
			record.Copied, record.Files = saved.Copied, saved.Files
		}
		texts, err := e.syncOwnFolder(own, &record, filepath.Join(e.loginsDir(), name))
		if err != nil {
			return "", nil, err
		}
		if err := e.writeLoginRecord(name, record); err != nil {
			return "", nil, err
		}
		dir, err := e.copyLogin(ctx, name, harness)
		return dir, texts, err
	}
	name, homes := e.homeName(harness, kind, nil)
	e.loginsMu.Lock()
	defer e.loginsMu.Unlock()
	record, _ := e.readLoginRecord(name)
	record.Homes = homes
	if err := e.writeLoginRecord(name, record); err != nil {
		return "", nil, err
	}
	return e.copyHome(ctx, name, kind, interactive)
}

func (e *Engine) testAgent(ctx context.Context, harness domain.AgentHarness, image, login string) (containerlink.AgentCheck, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTestTimeout)
	defer cancel()
	name := "ao-" + e.dataKey() + "-check-" + string(harness)
	_, _ = e.docker(ctx, "rm", "-f", name)
	defer func() { _, _ = e.docker(context.WithoutCancel(ctx), "rm", "-f", name) }()
	args, err := e.oneOffArgs(ctx, name, harness, login)
	if err != nil {
		return containerlink.AgentCheck{}, err
	}
	out, err := e.docker(ctx, append(args, image, filepath.Join(e.currentAssets(), "ao"), "container-check", string(harness))...)
	if err != nil {
		return containerlink.AgentCheck{}, err
	}
	var check containerlink.AgentCheck
	if err := json.Unmarshal([]byte(out[strings.LastIndex(out, "\n")+1:]), &check); err != nil {
		return containerlink.AgentCheck{}, errors.Errorf("read the test's result: %w", err)
	}
	if check.Error != "" {
		return containerlink.AgentCheck{}, errors.New(check.Error)
	}
	return check, nil
}

func (e *Engine) oneOffArgs(ctx context.Context, name string, harness domain.AgentHarness, login string, extra ...string) ([]string, error) {
	shared, err := e.agentArgs(harness, login, nil)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if slices.Contains(recipes[harness].keys, key) {
			values[key] = value
		}
	}
	args := append([]string{"run", "--rm", "--init", "--name", name, "--label", dataLabel + "=" + e.dataKey(), "--workdir", "/tmp"}, extra...)
	args = append(args, shared...)
	args = append(args, "--mount", "type=bind,source="+e.gitHubDir()+",target="+e.gitHubDir()+",readonly")
	for _, key := range containerEnv(values, os.Environ(), recipes[harness]) {
		if key != "TERM" && key != "COLORTERM" || len(extra) > 0 {
			args = append(args, "-e", key)
		}
	}
	return args, ctx.Err()
}

// SignInCommand returns the command that signs an agent in for containers only.
func (e *Engine) SignInCommand(ctx context.Context, harness domain.AgentHarness) ([]string, error) {
	kind := recipes[harness]
	if !kind.supported() || len(kind.login) == 0 {
		reason := cmp.Or(kind.why, "it has no sign-in command; add its API key on this computer instead")
		return nil, errors.Errorf("%w: %s", ports.ErrDockerAgentNotReady, reason)
	}
	if err := e.Check(ctx); err != nil {
		return nil, err
	}
	binary, err := dockerBinary()
	if err != nil {
		return nil, err
	}
	if _, err := e.syncAssets(ctx); err != nil {
		return nil, err
	}
	if err := e.syncCodeHosts(ctx); err != nil {
		return nil, err
	}
	image, err := e.ensureImage(ctx, harness)
	if err != nil {
		return nil, err
	}
	login, _, err := e.copyDefault(ctx, harness, kind, false)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("ao-%s-login-%s-%d", e.dataKey(), harness, time.Now().UnixNano())
	args, err := e.oneOffArgs(ctx, name, harness, login, "-it")
	if err != nil {
		return nil, err
	}
	return append(append([]string{binary}, args...), append([]string{image}, kind.login...)...), nil
}

// CheckAgent refuses an agent that is known not to work in a container, after
// looking again, because the user may have signed in since.
func (e *Engine) CheckAgent(ctx context.Context, harness domain.AgentHarness, env map[string]string) error {
	kind := recipes[harness]
	if !kind.supported() {
		return errors.Errorf("%w: %s", ports.ErrDockerAgentNotReady, cmp.Or(kind.why, "it is not known to Docker mode"))
	}
	if slices.ContainsFunc(kind.keys, func(key string) bool { return env[key] != "" }) || env["ANTHROPIC_API_KEY"] != "" || env["OPENAI_API_KEY"] != "" {
		return nil
	}
	saved, err := e.readAgents()
	if err != nil {
		return err
	}
	agent, known := saved[harness]
	if known && (agent.State == ports.DockerAgentReady || agent.State == ports.DockerAgentUnconfirmed) {
		return nil
	}
	if agent, err = e.syncAgent(ctx, harness, false); err != nil {
		return err
	}
	if agent.State == ports.DockerAgentReady || agent.State == ports.DockerAgentUnconfirmed {
		return nil
	}
	if agent.State == ports.DockerAgentNeedsSignIn && len(kind.login) > 0 {
		return errors.Errorf("%w: %s Sign it in under Settings > Docker, or run `ao docker agents login %s`", ports.ErrDockerAgentNotReady, agent.Reason, harness)
	}
	return errors.Errorf("%w: %s", ports.ErrDockerAgentNotReady, agent.Reason)
}

var (
	settingPath = regexp.MustCompile(`"(/[^"\n]+)"|(/[^\s"'\\,:;$<>|()\[\]{}]+)`)
	macPrograms = regexp.MustCompile(`\b(osascript|afplay|pbcopy|pbpaste|terminal-notifier|/usr/bin/say|/usr/bin/open|brew)\b`)
	linuxHas    = []string{"env", "sh", "bash", "git", "curl", "cat", "node", "npm", "npx", "jq", "python3", "gh", "rg"}
)

// hostPrograms lists the programs of this computer that settings name.
func hostPrograms(texts map[string]string) []string {
	found := map[string]bool{}
	for file, text := range texts {
		var names []string
		for _, match := range settingPath.FindAllStringSubmatch(text, -1) {
			for _, candidate := range append(strings.Fields(match[1]), match[1], match[2]) {
				info, err := os.Stat(candidate)
				if err == nil && filepath.IsAbs(candidate) && info.Mode().IsRegular() && info.Mode()&0o111 != 0 && !slices.Contains(linuxHas, path.Base(candidate)) {
					names = append(names, candidate)
				}
			}
		}
		for _, name := range append(names, macPrograms.FindAllString(text, -1)...) {
			found[name+" ("+strings.TrimPrefix(file, copiedData+"/")+")"] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}
