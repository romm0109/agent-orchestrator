package docker

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/agentlaunch"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	appStartTimeout = 45 * time.Minute
	appReadyTimeout = 2 * time.Minute
)

// appStart is a start in progress, or the last one when it failed.
type appStart struct {
	opts   startOptions
	step   string
	done   chan struct{}
	err    error
	cancel context.CancelFunc
}

type startOptions struct {
	apps         []string
	servicesOnly bool
	reset        bool
}

// covers reports whether a start with o also does what want asks for.
func (o startOptions) covers(want startOptions) bool {
	if want.reset && !o.reset {
		return false
	}
	return want.servicesOnly || !o.servicesOnly && (len(o.apps) == 0 || len(want.apps) > 0 && !slices.ContainsFunc(want.apps, func(app string) bool { return !slices.Contains(o.apps, app) }))
}

func sessionOf(root string) string { return filepath.Base(root) }

func projectOf(root string) domain.ProjectID {
	return domain.ProjectID(filepath.Base(filepath.Dir(root)))
}

func (e *Engine) reportStep(session, step string) {
	e.appsMu.Lock()
	start := e.starts[session]
	if start != nil && start.err == nil {
		start.step = step
	}
	e.appsMu.Unlock()
}

// Owns reports whether the session runs in a container.
func (e *Engine) Owns(session domain.SessionID) bool {
	return box.DockerAgent(e.opts.DataDir, string(session)) != ""
}

// StartApps starts the services and the named apps, or all of them, of the
// session whose clone is root.
func (e *Engine) StartApps(ctx context.Context, root string, apps []string) (ports.ContainerApps, error) {
	return e.start(ctx, root, startOptions{apps: apps})
}

// StartServices starts only the services. A reset deletes their data first, so
// the sample data is loaded again.
func (e *Engine) StartServices(ctx context.Context, root string, reset bool) (ports.ContainerApps, error) {
	return e.start(ctx, root, startOptions{servicesOnly: true, reset: reset})
}

// start returns once everything is ready or ctx ends. It goes on after that, and
// a second call joins it.
func (e *Engine) start(ctx context.Context, root string, opts startOptions) (ports.ContainerApps, error) {
	session := sessionOf(root)
	e.appsMu.Lock()
	start := e.starts[session]
	for start != nil && start.err == nil && !start.opts.covers(opts) {
		e.appsMu.Unlock()
		select {
		case <-start.done:
		case <-ctx.Done():
			return ports.ContainerApps{}, errors.New("another start is still going on; try again when it is done")
		}
		e.appsMu.Lock()
		start = e.starts[session]
	}
	if start == nil || start.err != nil {
		runCtx, cancel := context.WithTimeout(e.ctx, appStartTimeout)
		start = &appStart{opts: opts, step: "starting the container", done: make(chan struct{}), cancel: cancel}
		e.starts[session] = start
		go func() {
			defer cancel()
			err := e.startApps(runCtx, root, opts)
			e.appsMu.Lock()
			defer e.appsMu.Unlock()
			if start.err = err; (err == nil || errors.Is(err, ports.ErrDockerNoSetup)) && e.starts[session] == start {
				delete(e.starts, session)
			}
			close(start.done)
		}()
	}
	e.appsMu.Unlock()
	select {
	case <-start.done:
		if start.err != nil {
			return ports.ContainerApps{}, start.err
		}
	case <-ctx.Done():
		ctx = context.WithoutCancel(ctx)
	}
	return e.Apps(ctx, domain.SessionID(session))
}

func (e *Engine) startApps(ctx context.Context, root string, opts startOptions) error {
	name, _, err := e.ensure(ctx, root)
	if err != nil {
		return err
	}
	session := sessionOf(root)
	defer e.lock("setup " + session)()
	setup, err := e.pinnedSetup(session)
	if err != nil {
		return err
	}
	if setup == nil {
		return ports.ErrDockerNoSetup
	}
	apps, err := chooseApps(setup, opts)
	if err != nil {
		return err
	}
	return e.explainMemory(ctx, name, func() error {
		if err := e.prepare(ctx, name, session); err != nil {
			return err
		}
		if opts.reset {
			if err := e.dropData(ctx, session); err != nil {
				return err
			}
		}
		if err := e.startServices(ctx, name, session, setup); err != nil {
			return err
		}
		return e.launchApps(ctx, name, session, root, setup, apps)
	})
}

func chooseApps(setup *domain.DockerSetup, opts startOptions) ([]int, error) {
	if opts.servicesOnly {
		return nil, nil
	}
	var chosen []int
	for i, app := range setup.Apps {
		if len(opts.apps) == 0 || slices.Contains(opts.apps, app.Name) {
			chosen = append(chosen, i)
		}
	}
	if len(chosen) < len(opts.apps) || len(chosen) == 0 {
		names := make([]string, 0, len(setup.Apps))
		for _, app := range setup.Apps {
			names = append(names, app.Name)
		}
		return nil, errors.Errorf("%w: the setup's apps are: %s", ports.ErrDockerNoApp, strings.Join(names, ", "))
	}
	return chosen, nil
}

const appDir = "/tmp/ao-apps"

const launchScript = `mkdir -p "$0" && cd "$2" || exit 1
echo "$$ $(cut -d' ' -f22 /proc/$$/stat)" >"$0/pid"
bash -c "$1" >"$0/log" 2>&1 </dev/null
echo $? >"$0/exit"`

// A process number can be used again after a restart, so its start time has to match too.
const appScriptHead = `alive() { read -r pid since 2>/dev/null <"$1/pid" && [ "$(cut -d' ' -f22 "/proc/$pid/stat" 2>/dev/null)" = "$since" ]; }
`

const stopScript = appScriptHead + `for app in "$@"; do dir="$0/$app"
if alive "$dir"; then kill -TERM "-$pid"; for i in $(seq 50); do kill -0 "-$pid" 2>/dev/null || break; sleep 0.1; done; kill -KILL "-$pid" 2>/dev/null; fi
rm -rf "$dir"; done; true`

const statusScript = appScriptHead + `for app in "$@"; do dir="$0/$app"; state=stopped; code=-
if alive "$dir"; then state=running; elif [ -e "$dir/exit" ]; then state=exited; code=$(cat "$dir/exit"); fi
echo "$app $state $code =$(tail -c 4000 "$dir/log" 2>/dev/null | base64 -w0)"; done`

func (e *Engine) launchApps(ctx context.Context, name, session, root string, setup *domain.DockerSetup, chosen []int) error {
	if len(chosen) == 0 {
		return nil
	}
	env, err := e.setupEnv(ctx, name, session, root)
	if err != nil {
		return err
	}
	addresses, err := e.addresses(ctx, name, setup)
	if err != nil {
		return err
	}
	if err := e.forward(ctx, name, setup, addresses); err != nil {
		return err
	}
	names := make([]string, 0, len(chosen))
	for _, i := range chosen {
		names = append(names, setup.Apps[i].Name)
	}
	if err := e.stopApps(ctx, name, names); err != nil {
		return err
	}
	binary, err := dockerBinary()
	if err != nil {
		return err
	}
	for _, i := range chosen {
		app := setup.Apps[i]
		e.reportStep(session, "starting "+app.Name)
		args := []string{"exec", "-d", "-e", "PORT=" + strconv.Itoa(app.Port)}
		environ := os.Environ()
		for key, value := range env {
			if key != "PORT" {
				args = append(args, "-e", key)
				environ = append(environ, key+"="+value)
			}
		}
		args = append(args, name, "bash", "-c", launchScript, appDir+"/"+app.Name, app.Run, root)
		cmd := aoprocess.CommandContext(ctx, binary, args...)
		cmd.Env = environ
		if out, err := cmd.CombinedOutput(); err != nil {
			return &ports.DockerSetupError{Step: "starting " + app.Name, Log: tail(string(out), 800), Err: err}
		}
	}
	for _, i := range chosen {
		if err := e.waitForApp(ctx, name, session, setup.Apps[i], addresses[i]); err != nil {
			return err
		}
	}
	return nil
}

// forward joins each published port to its app, and makes the app's address on
// this computer work inside the container too.
func (e *Engine) forward(ctx context.Context, name string, setup *domain.DockerSetup, addresses []int) error {
	args := []string{"exec", "-d", name, "/usr/local/bin/ao", "container-forward"}
	for i, app := range setup.Apps {
		args = append(args, fmt.Sprintf("0.0.0.0:%d=%d", firstForwardPort+i, app.Port))
		if addresses[i] != 0 && addresses[i] != app.Port {
			args = append(args, fmt.Sprintf("127.0.0.1:%d=%d", addresses[i], app.Port))
		}
	}
	_, err := e.docker(ctx, args...)
	return err
}

func (e *Engine) waitForApp(ctx context.Context, name, session string, app domain.DockerApp, port int) error {
	e.reportStep(session, "waiting for "+app.Name)
	timeout := appReadyTimeout
	if app.ReadySeconds > 0 {
		timeout = time.Duration(app.ReadySeconds) * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if answers(ctx, appURL("127.0.0.1", app, port)) {
			return nil
		}
		states, err := e.appStates(ctx, name, []string{app.Name})
		if err != nil {
			return err
		}
		failure := ""
		switch {
		case states[0].state == "exited":
			failure = "it exited with code " + states[0].code
		case time.Now().After(deadline):
			failure = fmt.Sprintf("it did not answer on port %d within %s", app.Port, timeout)
		}
		if failure != "" {
			return &ports.DockerSetupError{Step: "starting " + app.Name, Log: states[0].log, Err: errors.New(failure)}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

// appHost is the name of a worker's apps on this computer. Each worker has its
// own, so a browser never mixes the logins of two workers.
func appHost(session string) string {
	return strings.Trim(notHostName.ReplaceAllString(strings.ToLower(session), "-"), "-") + ".localhost"
}

var notHostName = regexp.MustCompile(`[^a-z0-9]+`)

func appURL(host string, app domain.DockerApp, port int) string {
	if port == 0 {
		return ""
	}
	path := app.Path
	if path == "" {
		path = "/"
	}
	return fmt.Sprintf("http://%s:%d%s", host, port, path)
}

var appClient = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func answers(ctx context.Context, address string) bool {
	if address == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return false
	}
	resp, err := appClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
}

type appState struct{ state, code, log string }

func (e *Engine) appStates(ctx context.Context, name string, apps []string) ([]appState, error) {
	out, err := e.docker(ctx, append([]string{"exec", name, "bash", "-c", statusScript, appDir}, apps...)...)
	if err != nil {
		return nil, err
	}
	clone, err := e.clone(ctx, name)
	if err != nil {
		return nil, err
	}
	secrets, err := e.secrets(ctx, clone)
	if err != nil {
		return nil, err
	}
	states := make([]appState, len(apps))
	for i, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, " ")
		if i >= len(apps) || len(fields) != 4 || fields[3] == "" {
			return nil, errors.New("the container gave no state for its apps")
		}
		log, _ := base64.StdEncoding.DecodeString(fields[3][1:])
		states[i] = appState{state: fields[1], code: fields[2], log: agentlaunch.RedactValues(strings.TrimSpace(string(log)), secrets)}
	}
	return states, nil
}

func (e *Engine) stopApps(ctx context.Context, name string, apps []string) error {
	if len(apps) == 0 {
		return nil
	}
	_, err := e.docker(ctx, append([]string{"exec", name, "bash", "-c", stopScript, appDir}, apps...)...)
	return err
}

func (e *Engine) cancelStart(session string) {
	e.appsMu.Lock()
	start := e.starts[session]
	delete(e.starts, session)
	e.appsMu.Unlock()
	if start != nil {
		start.cancel()
		<-start.done
	}
}

// StopApps stops the session's apps. Its services and their data stay.
func (e *Engine) StopApps(ctx context.Context, session domain.SessionID) error {
	e.cancelStart(string(session))
	setup, err := e.pinnedSetup(string(session))
	if err != nil || setup == nil {
		return err
	}
	name := e.containerName(string(session))
	if !e.running(name) {
		return nil
	}
	names := make([]string, 0, len(setup.Apps))
	for _, app := range setup.Apps {
		names = append(names, app.Name)
	}
	return e.stopApps(ctx, name, names)
}

// Apps reports what runs of the session's setup. It never starts the container.
func (e *Engine) Apps(ctx context.Context, session domain.SessionID) (ports.ContainerApps, error) {
	status := ports.ContainerApps{State: ports.ContainerAppStopped}
	setup, err := e.pinnedSetup(string(session))
	if err != nil {
		return status, err
	}
	e.appsMu.Lock()
	start := e.starts[string(session)]
	if start != nil {
		status.State, status.Step = ports.ContainerAppStarting, start.step
		if start.err != nil {
			status.State, status.Step, status.Error = ports.ContainerAppFailed, "", start.err.Error()
			var failed *ports.DockerSetupError
			if errors.As(start.err, &failed) {
				status.Error, status.Log = failed.Step+": "+failed.Err.Error(), failed.Log
			}
		}
	}
	e.appsMu.Unlock()
	if setup == nil || len(setup.Apps) == 0 {
		return status, nil
	}
	name := e.containerName(string(session))
	state, err := e.docker(ctx, "ps", "-a", "--filter", "name=^/"+name+"$", "--format", "{{.State}}")
	if err != nil {
		return status, errors.Errorf("%w: %w", ports.ErrDockerUnavailable, err)
	}
	apps := make([]ports.ContainerApp, 0, len(setup.Apps))
	names := make([]string, 0, len(setup.Apps))
	for _, app := range setup.Apps {
		kind := app.Kind
		if kind == "" {
			kind = "app"
		}
		apps = append(apps, ports.ContainerApp{Name: app.Name, Kind: kind, State: ports.ContainerAppStopped})
		names = append(names, app.Name)
	}
	status.Apps = apps
	if state != "running" {
		return status, nil
	}
	states, err := e.appStates(ctx, name, names)
	if err != nil {
		return status, err
	}
	addresses, err := e.addresses(ctx, name, setup)
	if err != nil {
		return status, err
	}
	for i := range apps {
		apps[i].URL, apps[i].Port, apps[i].Log = appURL(appHost(string(session)), setup.Apps[i], addresses[i]), addresses[i], states[i].log
		switch states[i].state {
		case "running":
			apps[i].State = ports.ContainerAppStarting
			if answers(ctx, appURL("127.0.0.1", setup.Apps[i], addresses[i])) {
				apps[i].State = ports.ContainerAppReady
			}
		case "exited":
			apps[i].State = ports.ContainerAppFailed
		}
	}
	if start == nil {
		status.State = overall(apps)
	}
	return status, nil
}

func overall(apps []ports.ContainerApp) string {
	for _, state := range []string{ports.ContainerAppFailed, ports.ContainerAppStarting, ports.ContainerAppReady} {
		if slices.ContainsFunc(apps, func(app ports.ContainerApp) bool { return app.State == state }) {
			return state
		}
	}
	return ports.ContainerAppStopped
}

// HostURL turns the address an app has in the session's container into the one it has on this computer.
func (e *Engine) HostURL(ctx context.Context, session domain.SessionID, address string) string {
	if !e.Owns(session) {
		return address
	}
	target, err := url.Parse(strings.TrimSpace(address))
	if err != nil || target.Scheme != "http" || target.User != nil {
		return address
	}
	host := target.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback() && !ip.IsUnspecified()) {
		return address
	}
	setup, err := e.pinnedSetup(string(session))
	if err != nil || setup == nil {
		return address
	}
	at := slices.IndexFunc(setup.Apps, func(app domain.DockerApp) bool { return strconv.Itoa(app.Port) == target.Port() })
	if at < 0 {
		return address
	}
	addresses, err := e.addresses(ctx, e.containerName(string(session)), setup)
	if err != nil || addresses[at] == 0 {
		return address
	}
	target.Host = net.JoinHostPort(appHost(string(session)), strconv.Itoa(addresses[at]))
	return target.String()
}
