package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/agentlaunch"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	serviceReadyTimeout = 2 * time.Minute
	setupLogBytes       = 6000
	minSecretLength     = 6

	roleLabel = "ao.docker.role"
	roleData  = "data"
	// The services that a session's data belongs to.
	generationLabel = "ao.docker.generation"

	preparedFile = "/var/lib/ao-prepared"
)

type tailWriter struct {
	limit int
	data  []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.data = append(w.data, p...)
	if extra := len(w.data) - w.limit; extra > 0 {
		w.data = slices.Clone(w.data[extra:])
	}
	return len(p), nil
}

// runCommands runs a part of the setup in the session's container, ending with ctx.
func (e *Engine) runCommands(ctx context.Context, name, session, step string, commands []string) error {
	if len(commands) == 0 {
		return nil
	}
	clone, err := e.clone(ctx, name)
	if err != nil {
		return err
	}
	env, err := e.setupEnv(ctx, name, session, clone)
	if err != nil {
		return err
	}
	secrets, err := e.secrets(ctx, clone)
	if err != nil {
		return err
	}
	executable, err := e.opts.Executable()
	if err != nil {
		return errors.Errorf("find ao: %w", err)
	}
	binary, err := dockerBinary()
	if err != nil {
		return err
	}
	for _, command := range commands {
		e.reportStep(session, step+": "+command)
		args := []string{"container-exec", "--docker", binary, "--container", name, "--dir", clone}
		cmd := aoprocess.CommandContext(ctx, executable)
		cmd.Env = os.Environ()
		for key, value := range env {
			args = append(args, "--env", key)
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		cmd.Args = append(append(cmd.Args, args...), "--", "bash", "-c", command)
		output := &tailWriter{limit: setupLogBytes}
		cmd.Stdout, cmd.Stderr = output, output
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return &ports.DockerSetupError{Step: step + ": " + command, Log: agentlaunch.RedactValues(strings.TrimSpace(string(output.data)), secrets), Err: err}
		}
	}
	return nil
}

func (e *Engine) clone(ctx context.Context, name string) (string, error) {
	return e.docker(ctx, "inspect", "-f", "{{.Config.WorkingDir}}", name)
}

func (e *Engine) projectEnv(ctx context.Context, clone string) (map[string]string, error) {
	env := map[string]string{}
	if e.opts.ProjectEnv == nil {
		return env, nil
	}
	project, err := e.opts.ProjectEnv(ctx, projectOf(clone))
	if err != nil {
		return nil, errors.Errorf("read the project's variables: %w", err)
	}
	for key, value := range project {
		if !slices.Contains(hostEnv, key) && (!box.DockerReview(sessionOf(clone)) || !slices.Contains(ports.GitLoginEnv, key)) {
			env[key] = value
		}
	}
	return env, nil
}

// secrets are the project's variables to hide in logs. Hiding a value like 1 would garble them.
func (e *Engine) secrets(ctx context.Context, clone string) (map[string]string, error) {
	env, err := e.projectEnv(ctx, clone)
	maps.DeleteFunc(env, func(_, value string) bool { return len(value) < minSecretLength })
	return env, err
}

// setupEnv is the project's variables and the address of each app.
func (e *Engine) setupEnv(ctx context.Context, name, session, clone string) (map[string]string, error) {
	env, err := e.projectEnv(ctx, clone)
	if err != nil {
		return nil, err
	}
	urls, err := e.appURLs(ctx, name, session)
	maps.Copy(env, urls)
	return env, err
}

func (e *Engine) appURLs(ctx context.Context, name, session string) (map[string]string, error) {
	setup, err := e.pinnedSetup(session)
	if err != nil || setup == nil || len(setup.Apps) == 0 {
		return nil, err
	}
	addresses, err := e.addresses(ctx, name, setup)
	if err != nil {
		return nil, err
	}
	urls := map[string]string{}
	for i, app := range setup.Apps {
		urls["AO_APP_URL_"+strings.ToUpper(strings.ReplaceAll(app.Name, "-", "_"))] = fmt.Sprintf("http://%s:%d", appHost(session), addresses[i])
	}
	return urls, nil
}

// addresses returns the port on this computer of each of the setup's apps.
func (e *Engine) addresses(ctx context.Context, name string, setup *domain.DockerSetup) ([]int, error) {
	out, err := e.docker(ctx, "inspect", "-f", "{{json .NetworkSettings.Ports}}", name)
	if err != nil {
		return nil, err
	}
	var published map[string][]struct{ HostPort string }
	if err := json.Unmarshal([]byte(out), &published); err != nil {
		return nil, errors.Errorf("read the container's ports: %w", err)
	}
	addresses := make([]int, len(setup.Apps))
	for i := range setup.Apps {
		bindings := published[fmt.Sprintf("%d/tcp", firstForwardPort+i)]
		if len(bindings) > 0 {
			_, _ = fmt.Sscan(bindings[0].HostPort, &addresses[i])
		}
	}
	return addresses, nil
}

// InstallPackages runs the setup's prepare commands once in each new container.
func (e *Engine) InstallPackages(ctx context.Context, root string) error {
	name, _, err := e.ensure(ctx, root)
	if err != nil {
		return err
	}
	session := sessionOf(root)
	defer e.lock("setup " + session)()
	return e.explainMemory(ctx, name, func() error { return e.prepare(ctx, name, session) })
}

func (e *Engine) prepare(ctx context.Context, name, session string) error {
	setup, err := e.pinnedSetup(session)
	if err != nil || setup == nil || len(setup.Prepare) == 0 {
		return err
	}
	if _, err := e.docker(ctx, "exec", name, "test", "-e", preparedFile); err == nil {
		return nil
	}
	if err := e.runCommands(ctx, name, session, "installing packages", setup.Prepare); err != nil {
		return err
	}
	_, err = e.docker(ctx, "exec", "-u", "0", name, "touch", preparedFile)
	return err
}

func dataKeyOf(setup *domain.DockerSetup) string {
	data, _ := json.Marshal(setup.Services)
	return digest(string(data))
}

const serviceInfix = "-svc-"

func serviceContainer(name, service string) string { return name + serviceInfix + service }

// startServices starts the setup's services and loads the sample data once.
func (e *Engine) startServices(ctx context.Context, name, session string, setup *domain.DockerSetup) error {
	worker, err := e.docker(ctx, "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", name)
	if err != nil {
		return err
	}
	workerID, workerStarted, _ := strings.Cut(worker, " ")
	clone, err := e.clone(ctx, name)
	if err != nil {
		return err
	}
	generation := name + "-data-" + dataKeyOf(setup)
	if err := e.dropOldData(ctx, session, generation); err != nil {
		return err
	}
	for _, service := range setup.Services {
		e.reportStep(session, "starting "+service.Name)
		if err := e.startService(ctx, service, projectOf(clone), name, session, generation, workerID, workerStarted); err != nil {
			return &ports.DockerSetupError{Step: "starting " + service.Name, Err: err}
		}
	}
	for _, service := range setup.Services {
		e.reportStep(session, "waiting for "+service.Name)
		if err := e.waitForService(ctx, name, service); err != nil {
			return err
		}
	}
	if len(setup.Data) == 0 {
		return nil
	}
	loaded := generation + "-loaded"
	if found, err := e.docker(ctx, "volume", "ls", "-q", "--filter", "name=^"+loaded+"$"); err != nil || found != "" {
		return err
	}
	if err := e.runCommands(ctx, name, session, "loading the sample data", setup.Data); err != nil {
		// A second attempt on half-loaded data would fail for another reason.
		if resetErr := e.dropData(context.WithoutCancel(ctx), session); resetErr != nil {
			e.opts.Log.Warn("cannot remove half-loaded sample data", "session", session, "error", resetErr)
		}
		return err
	}
	return e.dataVolume(ctx, loaded, session, generation)
}

func (e *Engine) dataVolume(ctx context.Context, name, session, generation string) error {
	args := append([]string{"volume", "create", "--label", dockerreap.SessionLabel + "=" + session, "--label", roleLabel + "=" + roleData, "--label", generationLabel + "=" + generation}, e.ownLabels(session)...)
	_, err := e.docker(ctx, append(args, name)...)
	return err
}

func (e *Engine) startService(ctx context.Context, service domain.DockerService, project domain.ProjectID, name, session, generation, workerID, workerStarted string) error {
	container := serviceContainer(name, service.Name)
	network := "container:" + workerID
	state, err := e.docker(ctx, "ps", "-a", "--no-trunc", "--filter", "name=^/"+container+"$", "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	if state != "" {
		out, err := e.docker(ctx, "inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Running}} {{.State.StartedAt}}", container)
		if err != nil {
			return err
		}
		fields := strings.Fields(out)
		if len(fields) == 3 && fields[0] == network {
			started, _ := time.Parse(time.RFC3339Nano, fields[2])
			since, _ := time.Parse(time.RFC3339Nano, workerStarted)
			switch {
			case fields[1] != "true":
				if err := e.applyLimits(ctx, container, project); err != nil {
					return err
				}
				_, err = e.docker(ctx, "start", container)
			case started.Before(since):
				// It is still on the network of the worker's last run.
				_, err = e.docker(ctx, "restart", container)
			}
			return err
		}
		if _, err := e.docker(ctx, "rm", "-f", container); err != nil {
			return err
		}
	}
	if found, err := e.docker(ctx, "images", "-q", service.Image); err != nil {
		return err
	} else if found == "" {
		e.reportStep(session, "downloading "+service.Image)
		if _, err := e.docker(ctx, "pull", "-q", service.Image); err != nil {
			return err
		}
	}
	declared, err := e.docker(ctx, "image", "inspect", "-f", "{{json .Config.Volumes}}", service.Image)
	if err != nil {
		return err
	}
	var volumes map[string]struct{}
	if err := json.Unmarshal([]byte(declared), &volumes); err != nil {
		return errors.Errorf("read the image's data folders: %w", err)
	}
	folders := slices.Clone(service.Data)
	for folder := range volumes {
		if !slices.Contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	args := append([]string{
		"run", "-d", "--name", container, "--network", network, "--security-opt", "no-new-privileges",
		"--label", dockerreap.SessionLabel + "=" + session, "--label", roleLabel + "=" + roleData,
		"--label", generationLabel + "=" + generation,
	}, e.ownLabels(session)...)
	limits, err := e.limitArgs(ctx, project)
	if err != nil {
		return err
	}
	args = append(args, limits...)
	for _, folder := range folders {
		volume := generation + "-" + digest(service.Name, folder)
		if err := e.dataVolume(ctx, volume, session, generation); err != nil {
			return err
		}
		args = append(args, "--mount", "type=volume,source="+volume+",target="+folder)
	}
	for key, value := range service.Env {
		args = append(args, "-e", key+"="+value)
	}
	_, err = e.docker(ctx, append(append(args, service.Image), service.Command...)...)
	return err
}

func (e *Engine) waitForService(ctx context.Context, name string, service domain.DockerService) error {
	container := serviceContainer(name, service.Name)
	ctx, cancel := context.WithTimeout(ctx, serviceReadyTimeout)
	defer cancel()
	for {
		err := error(nil)
		if service.Ready != "" {
			_, err = e.docker(ctx, "exec", container, "sh", "-c", service.Ready)
		}
		if err == nil && service.Port != 0 {
			_, err = e.docker(ctx, "exec", name, "bash", "-c", fmt.Sprintf("</dev/tcp/127.0.0.1/%d", service.Port))
		}
		if err == nil {
			return nil
		}
		running, probeErr := e.docker(ctx, "inspect", "-f", "{{.State.Running}}", container)
		stopped := probeErr == nil && running != "true"
		if !stopped {
			select {
			case <-time.After(500 * time.Millisecond):
				continue
			case <-ctx.Done():
			}
		}
		if stopped {
			err = errors.New("it stopped")
		}
		return &ports.DockerSetupError{Step: "waiting for " + service.Name, Log: e.containerLog(context.WithoutCancel(ctx), container), Err: err}
	}
}

func (e *Engine) containerLog(ctx context.Context, container string) string {
	binary, err := dockerBinary()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := aoprocess.CommandContext(ctx, binary, "logs", "--tail", "60", container)
	output := &tailWriter{limit: setupLogBytes}
	cmd.Stdout, cmd.Stderr = output, output
	_ = cmd.Run()
	return strings.TrimSpace(string(output.data))
}

// dropOldData removes services and data that a newer setup no longer has.
func (e *Engine) dropOldData(ctx context.Context, session, generation string) error {
	for _, list := range [][]string{{"ps", "-a"}, {"volume", "ls"}} {
		args := append(slices.Concat(list, e.dataFilters(session)), "--format", `{{.Label "`+generationLabel+`"}}`)
		found, err := e.docker(ctx, args...)
		if err != nil {
			return err
		}
		for _, other := range strings.Fields(found) {
			if other != generation {
				return e.dropData(ctx, session)
			}
		}
	}
	return nil
}

func (e *Engine) dataFilters(session string) []string {
	return []string{
		"--filter", "label=" + dockerreap.SessionLabel + "=" + session,
		"--filter", "label=" + roleLabel + "=" + roleData, "--filter", "label=" + dataLabel + "=" + e.dataKey(),
	}
}

func (e *Engine) dropData(ctx context.Context, session string) error {
	return e.removeFound(ctx, e.dataFilters(session))
}
