package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	setupLabel = "ao.docker.setup"
	tryLabel   = "ao.docker.try"

	// Apps often listen on the container's own loopback only, which Docker cannot publish.
	firstForwardPort = 43200
)

func setupDigest(setup *domain.DockerSetup) string {
	if setup == nil {
		return ""
	}
	return setup.Digest()
}

func (e *Engine) tryOf(session string) *domain.DockerSetup {
	value, ok := e.tries.Load(session)
	if !ok {
		return nil
	}
	setup, _ := value.(*domain.DockerSetup)
	return setup
}

func (e *Engine) setupFor(ctx context.Context, root string) (*domain.DockerSetup, error) {
	if try := e.tryOf(filepath.Base(root)); try != nil {
		return try, nil
	}
	if box.NoSetup(e.opts.DataDir, filepath.Base(root)) {
		return nil, nil
	}
	return e.Setup(ctx, projectOf(root))
}

// Setup returns the project's approved setup, or nil.
func (e *Engine) Setup(ctx context.Context, project domain.ProjectID) (*domain.DockerSetup, error) {
	if e.opts.Setup == nil {
		return nil, nil
	}
	setup, err := e.opts.Setup(ctx, project)
	if err != nil {
		return nil, errors.Errorf("read the project's Docker setup: %w", err)
	}
	return setup, nil
}

// MissesSetup reports a running container that was made before the project's first setup was approved.
func (e *Engine) MissesSetup(ctx context.Context, session domain.SessionID) (bool, error) {
	root := box.DockerClone(e.opts.DataDir, string(session))
	if pinned, err := e.pinnedSetup(string(session)); err != nil || pinned != nil || root == "" || e.tryOf(string(session)) != nil {
		return false, err
	}
	setup, err := e.setupFor(ctx, root)
	if err != nil || setup == nil {
		return false, err
	}
	return e.Running(ctx, session)
}

func pinnedSetupFile(root string) string { return filepath.Join(box.DockerState(root), "setup.json") }

// pinnedSetup is the setup the session's container was made with.
func (e *Engine) pinnedSetup(session string) (*domain.DockerSetup, error) {
	data, err := os.ReadFile(pinnedSetupFile(e.sessionRoot(session)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Errorf("read the container's setup: %w", err)
	}
	setup := new(domain.DockerSetup)
	if err := json.Unmarshal(data, setup); err != nil {
		return nil, errors.Errorf("read the container's setup: %w", err)
	}
	return setup, nil
}

func (e *Engine) networkName() string { return "ao-" + e.dataKey() }

// Containers on this network cannot reach each other, only the internet.
func (e *Engine) ensureNetwork(ctx context.Context) error {
	name := e.networkName()
	defer e.lock("network")()
	found, err := e.docker(ctx, "network", "ls", "-q", "--filter", "name=^"+name+"$")
	if err != nil || found != "" {
		return err
	}
	args := []string{"network", "create", "--label", dataLabel + "=" + e.dataKey(), "-o", "com.docker.network.bridge.enable_icc=false"}
	if mtu := hostMTU(); mtu > 0 && mtu < 1500 {
		args = append(args, "-o", "com.docker.network.driver.mtu="+strconv.Itoa(mtu))
	}
	_, err = e.docker(ctx, append(args, name)...)
	return err
}

// hostMTU is the packet size of this computer's default network, or 0. Docker
// assumes 1500, and on a smaller network replies to containers get lost.
func hostMTU() int {
	routes, _ := os.ReadFile("/proc/net/route")
	for line := range strings.Lines(string(routes)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "00000000" {
			continue
		}
		data, _ := os.ReadFile("/sys/class/net/" + fields[0] + "/mtu")
		mtu, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		return mtu
	}
	return 0
}

func setupDockerfile(base string, setup *domain.DockerSetup) (string, error) {
	if len(setup.Packages)+len(setup.Install)+len(setup.Env) == 0 {
		return "", nil
	}
	var file strings.Builder
	fmt.Fprintf(&file, "FROM %s\nUSER 0:0\nENV HOME=/root\n", base)
	run := func(command string) error {
		step, err := json.Marshal([]string{"/bin/bash", "-euo", "pipefail", "-c", useNetwork + command})
		fmt.Fprintf(&file, "RUN %s %s\n", networkMounts, step)
		return err
	}
	if len(setup.Packages) > 0 {
		if err := run("apt-get update && apt-get install -y --no-install-recommends " + strings.Join(setup.Packages, " ") + " && rm -rf /var/lib/apt/lists/*"); err != nil {
			return "", err
		}
	}
	names := make([]string, 0, len(setup.Env))
	for name := range setup.Env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(&file, "ENV %s=\"%s\"\n", name, strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(setup.Env[name]))
	}
	for _, command := range setup.Install {
		if err := run(command); err != nil {
			return "", err
		}
	}
	fmt.Fprintf(&file, "ENV HOME=/home/agent\nUSER %d:%d\n", os.Getuid(), os.Getgid())
	return file.String(), nil
}

func (e *Engine) ensureSetupImage(ctx context.Context, root, base string, setup *domain.DockerSetup) (string, error) {
	if setup == nil {
		return base, nil
	}
	file, err := setupDockerfile(base, setup)
	if err != nil || file == "" {
		return base, err
	}
	image := "ao-setup:" + digest(e.dataKey(), file)
	defer e.lock(image)()
	if found, err := e.docker(ctx, "images", "-q", image); err != nil {
		return "", err
	} else if found != "" {
		return image, nil
	}
	e.reportStep(filepath.Base(root), "building the image")
	e.opts.Log.Info("building a project's Docker setup", "image", image)
	if err := e.build(ctx, image, file, "--label", dataLabel+"="+e.dataKey()); err != nil {
		return "", &ports.DockerSetupError{Step: "building the image", Err: err}
	}
	return image, nil
}

func (e *Engine) volume(ctx context.Context, name, session string) error {
	_, err := e.docker(ctx, append([]string{"volume", "create", "--label", dockerreap.SessionLabel + "=" + session}, append(e.ownLabels(session), name)...)...)
	return err
}

func (e *Engine) ownLabels(session string) []string {
	labels := []string{"--label", dataLabel + "=" + e.dataKey()}
	if e.tryOf(session) != nil {
		labels = append(labels, "--label", tryLabel+"="+e.dataKey())
	}
	return labels
}

func folderVolume(container, folder string) string { return container + "-folder-" + digest(folder) }

// withSetup adds the setup's folders and ports to the container's run command.
func (e *Engine) withSetup(ctx context.Context, args []string, name, root, session string, setup *domain.DockerSetup) ([]string, error) {
	extra := append([]string{"--label", setupLabel + "=" + setupDigest(setup)}, e.ownLabels(session)...)
	if setup == nil {
		if err := os.Remove(pinnedSetupFile(root)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.Errorf("forget the container's setup: %w", err)
		}
		return slices.Insert(args, len(args)-3, extra...), nil
	}
	data, err := json.Marshal(setup)
	if err != nil {
		return nil, errors.Errorf("record the container's setup: %w", err)
	}
	if err := writePrivate(pinnedSetupFile(root), data); err != nil {
		return nil, err
	}
	if err := makeFolders(root, setup.Folders); err != nil {
		return nil, err
	}
	for _, folder := range setup.Folders {
		volume := folderVolume(name, folder)
		if err := e.volume(ctx, volume, session); err != nil {
			return nil, err
		}
		extra = append(extra, "--mount", "type=volume,source="+volume+",target="+filepath.Join(root, folder))
	}
	for key, value := range setup.Env {
		if slices.Contains(networkEnv, key) || slices.Contains(certificateEnv, key) {
			extra = append(extra, "-e", key+"="+value)
		}
	}
	for i := range setup.Apps {
		extra = append(extra, "-p", fmt.Sprintf("127.0.0.1::%d", firstForwardPort+i))
	}
	return slices.Insert(args, len(args)-3, extra...), nil
}

// The worker can plant links in its clone, so nothing here may follow one out of it.
func makeFolders(root string, folders []string) error {
	if len(folders) == 0 {
		return nil
	}
	clone, err := os.OpenRoot(root)
	if err != nil {
		return errors.Errorf("open the clone: %w", err)
	}
	defer func() { _ = clone.Close() }()
	for _, folder := range folders {
		current := ""
		for _, part := range strings.Split(folder, "/") {
			current = filepath.Join(current, part)
			info, err := clone.Lstat(current)
			if errors.Is(err, os.ErrNotExist) {
				err = clone.Mkdir(current, 0o755)
			} else if err == nil && !info.IsDir() {
				err = errors.New("it is not a folder")
			}
			if err != nil {
				return errors.Errorf("make the folder %s in the clone: %w", folder, err)
			}
		}
	}
	return nil
}

// A new volume belongs to root.
func (e *Engine) ownFolders(ctx context.Context, name, root string, setup *domain.DockerSetup) error {
	if setup == nil || len(setup.Folders) == 0 {
		return nil
	}
	args := []string{"exec", "-u", "0", name, "chown", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())}
	for _, folder := range setup.Folders {
		args = append(args, filepath.Join(root, folder))
	}
	_, err := e.docker(ctx, args...)
	return err
}

func (e *Engine) removeLabeled(ctx context.Context, label string) error {
	return e.removeFound(ctx, []string{"--filter", "label=" + label, "--filter", "label=" + dataLabel + "=" + e.dataKey()})
}

func (e *Engine) removeFound(ctx context.Context, filters []string) error {
	for _, kind := range []struct{ list, remove []string }{
		{[]string{"ps", "-aq"}, []string{"rm", "-f", "-v"}},
		{[]string{"volume", "ls", "-q"}, []string{"volume", "rm", "-f"}},
	} {
		found, err := e.docker(ctx, slices.Concat(kind.list, filters)...)
		if err != nil {
			return err
		}
		if names := strings.Fields(found); len(names) > 0 {
			if _, err := e.docker(ctx, slices.Concat(kind.remove, names)...); err != nil {
				return err
			}
		}
	}
	return nil
}
