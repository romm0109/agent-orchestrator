package docker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/diskusage"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	minFreeDisk = 5 << 30
	// A clean-up keeps newer images, which the next worker probably needs.
	recentImage = 7 * 24 * time.Hour
)

// Installed reports whether this computer has Docker, running or not.
func (*Engine) Installed() error {
	_, err := dockerBinary()
	return err
}

// Open starts the Docker app. It returns before Docker is ready.
func (e *Engine) Open(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	current, err := e.docker(ctx, "context", "show")
	if err != nil {
		return err
	}
	var command []string
	switch {
	case runtime.GOOS == "darwin" && current == "orbstack":
		command = []string{"open", "-ga", "OrbStack"}
	case runtime.GOOS == "darwin" && (current == "default" || current == "desktop-linux"):
		command = []string{"open", "-ga", "Docker"}
	case runtime.GOOS == "linux" && current == "desktop-linux":
		command = []string{"systemctl", "--user", "start", "docker-desktop"}
	default:
		return errors.Errorf("%w: PullCrew cannot open it on this computer", ports.ErrDockerUnavailable)
	}
	if out, err := aoprocess.CommandContext(ctx, command[0], command[1:]...).CombinedOutput(); err != nil {
		return errors.Errorf("open Docker: %w: %s", err, tail(string(out), 400))
	}
	return nil
}

func (e *Engine) containerState(ctx context.Context, name string) (string, error) {
	return e.docker(ctx, "ps", "-a", "--filter", "name=^/"+name+"$", "--format", "{{.State}}")
}

// Running reports whether the session's container runs.
func (e *Engine) Running(ctx context.Context, session domain.SessionID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	state, err := e.containerState(ctx, e.containerName(string(session)))
	return state == "running", err
}

// RunningSessions returns the sessions whose containers run.
func (e *Engine) RunningSessions(ctx context.Context) ([]domain.SessionID, error) {
	containers, err := e.containers(ctx, false)
	var sessions []domain.SessionID
	for _, container := range containers {
		if container.State == "running" && e.tryOf(container.SessionID) == nil {
			sessions = append(sessions, domain.SessionID(container.SessionID))
		}
	}
	return sessions, err
}

// UsedAt is when something last started in the session's container, or was starting.
func (e *Engine) UsedAt(session domain.SessionID) time.Time {
	e.appsMu.Lock()
	start := e.starts[string(session)]
	busy := start != nil && start.err == nil
	e.appsMu.Unlock()
	if busy {
		return time.Now()
	}
	value, _ := e.used.Load(string(session))
	at, _ := value.(time.Time)
	return at
}

// Stop stops the session's containers. Their data stays.
func (e *Engine) Stop(ctx context.Context, session domain.SessionID) error {
	e.cancelStart(string(session))
	name := e.containerName(string(session))
	defer e.lock(name)()
	found, err := e.docker(ctx, "ps", "--filter", "label="+dockerreap.SessionLabel+"="+string(session),
		"--filter", "label="+dataLabel+"="+e.dataKey(), "--format", "{{.Names}}")
	if err != nil {
		return err
	}
	names := strings.Fields(found)
	services := slices.DeleteFunc(slices.Clone(names), func(other string) bool { return other == name })
	if len(services) > 0 {
		if _, err := e.docker(ctx, append([]string{"stop", "-t", "10"}, services...)...); err != nil {
			return err
		}
	}
	if len(services) == len(names) {
		return nil
	}
	e.bridgeMu.Lock()
	b := e.bridges[name]
	e.bridgeMu.Unlock()
	if b != nil {
		b.stopping.Store(true)
	}
	_, err = e.docker(ctx, "stop", "-t", "3", name)
	if err != nil && b != nil {
		b.stopping.Store(false)
	}
	return err
}

func (e *Engine) checkDisk(ctx context.Context) error {
	free, err := e.freeDisk(ctx)
	if err == nil && free < minFreeDisk {
		return errors.Errorf("%w: %s is free, and a new container needs %s", ports.ErrDockerDiskFull, size(free), size(minFreeDisk))
	}
	return nil
}

// DiskFull reports why no new container can start now, or nil.
func (e *Engine) DiskFull(ctx context.Context) error { return e.checkDisk(ctx) }

func (e *Engine) freeDisk(ctx context.Context) (int64, error) {
	free, _, err := diskusage.Volume(e.opts.DataDir)
	if err != nil {
		return 0, errors.Errorf("read the free disk space: %w", err)
	}
	// Elsewhere this folder is inside Docker's own virtual machine.
	if runtime.GOOS == "linux" {
		if root, err := e.docker(ctx, "info", "--format", "{{.DockerRootDir}}"); err == nil {
			if other, _, err := diskusage.Volume(root); err == nil {
				free = min(free, other)
			}
		}
	}
	return free, nil
}

func size(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30)) }

func memoryFile(root string) string { return filepath.Join(box.DockerState(root), "memory") }

const memoryScript = `cat /sys/fs/cgroup/memory.events 2>/dev/null || cat /sys/fs/cgroup/memory/memory.oom_control`

// memoryKills counts the programs of a running container that were stopped for its memory.
func (e *Engine) memoryKills(ctx context.Context, name string) (int, error) {
	events, err := e.docker(ctx, "exec", name, "sh", "-c", memoryScript)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(events, "\n") {
		if count, ok := strings.CutPrefix(line, "oom_kill "); ok {
			return strconv.Atoi(strings.TrimSpace(count))
		}
	}
	return 0, nil
}

// OutOfMemory reports whether the system stopped a program of the session's
// container for its memory since the last call.
func (e *Engine) OutOfMemory(ctx context.Context, session domain.SessionID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	name := e.containerName(string(session))
	out, err := e.docker(ctx, "inspect", "-f", "{{.State.Running}} {{.State.OOMKilled}} {{.State.StartedAt}}", name)
	if err != nil {
		return false, err
	}
	fields := strings.Fields(out)
	if len(fields) != 3 {
		return false, errors.New("read the container's state")
	}
	kills := 0
	if fields[0] == "true" {
		if kills, err = e.memoryKills(ctx, name); err != nil {
			return false, err
		}
	} else if fields[1] == "true" {
		kills = 1
	}
	path := memoryFile(e.sessionRoot(string(session)))
	seen := 0
	if saved, err := os.ReadFile(path); err == nil {
		if count, ok := strings.CutPrefix(string(saved), fields[2]+" "); ok {
			seen, _ = strconv.Atoi(count)
		}
	}
	if kills <= seen {
		return false, nil
	}
	return true, writePrivate(path, []byte(fields[2]+" "+strconv.Itoa(kills)))
}

func (e *Engine) containers(ctx context.Context, services bool) ([]ports.DockerContainer, error) {
	out, err := e.docker(ctx, "ps", "-a", "--filter", "label="+dataLabel+"="+e.dataKey(), "--filter", "label="+dockerreap.SessionLabel,
		"--format", `{{.Label "`+dockerreap.SessionLabel+`"}}|{{.State}}|{{.Label "`+roleLabel+`"}}`)
	if err != nil {
		return nil, err
	}
	var found []ports.DockerContainer
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 3 || fields[0] == "" || fields[2] == roleData && !services {
			continue
		}
		found = append(found, ports.DockerContainer{SessionID: fields[0], State: fields[1]})
	}
	return found, nil
}

// leftovers returns the sessions that keep does not know but that still have containers or data.
func (e *Engine) leftovers(ctx context.Context, keep func(domain.SessionID) bool) ([]string, error) {
	containers, err := e.containers(ctx, true)
	if err != nil {
		return nil, err
	}
	out, err := e.docker(ctx, "volume", "ls", "--filter", "label="+dataLabel+"="+e.dataKey(), "--format", `{{.Label "`+dockerreap.SessionLabel+`"}}`)
	if err != nil {
		return nil, err
	}
	sessions := strings.Fields(out)
	for _, container := range containers {
		sessions = append(sessions, container.SessionID)
	}
	slices.Sort(sessions)
	return slices.DeleteFunc(slices.Compact(sessions), func(session string) bool {
		return e.tryOf(session) != nil || keep(domain.SessionID(session))
	}), nil
}

// RemoveLeftovers removes the containers and data of sessions that keep does not know.
func (e *Engine) RemoveLeftovers(ctx context.Context, keep func(domain.SessionID) bool) (int, error) {
	sessions, err := e.leftovers(ctx, keep)
	if err != nil {
		return 0, err
	}
	var errs []error
	removed := 0
	for _, session := range sessions {
		if err := e.removeLabeled(ctx, dockerreap.SessionLabel+"="+session); err != nil {
			errs = append(errs, errors.Errorf("remove what %s left in Docker: %w", session, err))
			continue
		}
		e.opts.Log.Info("removed the container and data of a session that is gone", "session", session)
		removed++
	}
	return removed, errors.Join(errs...)
}

type oldImage struct {
	name   string
	bytes  int64
	recent bool
}

// unusedImages returns the images of Docker mode that no container uses.
func (e *Engine) unusedImages(ctx context.Context) ([]oldImage, error) {
	ids, err := e.docker(ctx, "images", "-q", "--no-trunc", "--filter", "label="+dataLabel+"="+e.dataKey())
	if err != nil || ids == "" {
		return nil, err
	}
	using, err := e.docker(ctx, "ps", "-aq")
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	if containers := strings.Fields(using); len(containers) > 0 {
		out, err := e.docker(ctx, append([]string{"inspect", "-f", "{{.Image}}"}, containers...)...)
		if err != nil {
			return nil, err
		}
		for _, id := range strings.Fields(out) {
			used[id] = true
		}
	}
	unique := strings.Fields(ids)
	slices.Sort(unique)
	out, err := e.docker(ctx, append([]string{"image", "inspect", "-f", `{{.Id}}|{{.Size}}|{{.Created}}|{{join .RepoTags ","}}`}, slices.Compact(unique)...)...)
	if err != nil {
		return nil, err
	}
	var images []oldImage
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 4 || used[fields[0]] {
			continue
		}
		image := oldImage{name: fields[0]}
		image.bytes, _ = strconv.ParseInt(fields[1], 10, 64)
		if tag, _, _ := strings.Cut(fields[3], ","); tag != "" {
			image.name = tag
		}
		created, _ := time.Parse(time.RFC3339Nano, fields[2])
		image.recent = time.Since(created) < recentImage
		images = append(images, image)
	}
	return images, nil
}

// oldRuntimes returns the copies of Orchestrator that no new container uses. A running one may still use an older copy.
func (e *Engine) oldRuntimes(ctx context.Context) ([]string, error) {
	running, err := e.RunningSessions(ctx)
	if err != nil || len(running) > 0 {
		return nil, err
	}
	current, _ := os.Readlink(e.currentAssets())
	if current == "" {
		return nil, nil
	}
	return e.entries(e.assetsDir(), func(name string) bool { return name != "current" && name != current })
}

func (*Engine) entries(dir string, want func(string) bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Errorf("read %s: %w", dir, err)
	}
	var paths []string
	for _, entry := range entries {
		if want(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
}

// unusedLogins returns the credentials that no running container mounts. A worker copies them again when it starts.
// Agents keep their conversations beside them, so the folders stay.
func (e *Engine) unusedLogins(ctx context.Context) ([]string, error) {
	out, err := e.docker(ctx, "ps", "--filter", "label="+dataLabel+"="+e.dataKey(), "--format", `{{.Label "`+loginLabel+`"}}`)
	if err != nil {
		return nil, err
	}
	used := strings.Fields(out)
	var paths []string
	if len(used) == 0 {
		paths = append(paths, e.ghTokenFile(), e.glabConfigFile())
	}
	files := map[domain.AgentHarness][]string{}
	for harness, kind := range recipes {
		for _, login := range kind.logins {
			if len(kind.loginTables) > 0 && filepath.Ext(login) == ".db" {
				continue
			}
			files[harness] = append(files[harness], copiedPath(login))
		}
	}
	for harness, kind := range logins {
		files[harness] = []string{kind.file}
	}
	for harness, names := range files {
		copies, err := e.entries(e.loginsDir(), func(name string) bool {
			return strings.HasPrefix(name, string(harness)+"-") && !strings.HasSuffix(name, ".json") && !slices.Contains(used, name)
		})
		if err != nil {
			return nil, err
		}
		for _, dir := range copies {
			for _, name := range names {
				paths = append(paths, filepath.Join(dir, name))
			}
		}
	}
	return slices.DeleteFunc(paths, func(path string) bool {
		_, err := os.Lstat(path)
		return err != nil
	}), nil
}

// Status reports what Docker mode uses and what a clean-up can remove.
func (e *Engine) Status(ctx context.Context, keep func(domain.SessionID) bool) (ports.DockerStatus, error) {
	status := ports.DockerStatus{Installed: true, Running: true, Containers: []ports.DockerContainer{}, Removable: []ports.DockerRemovable{}}
	if err := e.Check(ctx); err != nil {
		status.Running, status.Error = false, err.Error()
		if errors.Is(err, ports.ErrDockerNotInstalled) {
			status.Installed, status.InstallURL = false, ports.DockerInstallURL
		}
		return status, nil
	}
	status.MemoryBytes = e.Memory(ctx)
	if free, err := e.freeDisk(ctx); err == nil {
		status.FreeBytes, status.DiskLow = free, free < minFreeDisk
	}
	containers, err := e.containers(ctx, false)
	if err != nil {
		return status, err
	}
	status.Containers = append(status.Containers, containers...)
	status.UsedMemory, _ = e.containersMemory(ctx, "ao-"+e.dataKey()+"-")
	add := func(kind string, count int, bytes int64) {
		if count > 0 {
			status.Removable = append(status.Removable, ports.DockerRemovable{Kind: kind, Count: count, Bytes: bytes})
		}
	}
	leftovers, err := e.leftovers(ctx, keep)
	if err != nil {
		return status, err
	}
	add(ports.DockerLeftovers, len(leftovers), 0)
	images, err := e.unusedImages(ctx)
	if err != nil {
		return status, err
	}
	var bytes int64
	for _, image := range images {
		bytes += image.bytes
	}
	add(ports.DockerImages, len(images), bytes)
	runtimes, err := e.oldRuntimes(ctx)
	if err != nil {
		return status, err
	}
	bytes = 0
	for _, path := range runtimes {
		used, _ := diskusage.Dir(ctx, path)
		bytes += used
	}
	add(ports.DockerRuntimes, len(runtimes), bytes)
	logins, err := e.unusedLogins(ctx)
	if err != nil {
		return status, err
	}
	add(ports.DockerLogins, len(logins), 0)
	return status, nil
}

// Clean removes leftovers, images that no container uses and old copies of Orchestrator.
func (e *Engine) Clean(ctx context.Context, clean ports.DockerClean, keep func(domain.SessionID) bool) ([]ports.DockerRemovable, error) {
	if err := e.Check(ctx); err != nil {
		return nil, err
	}
	removed := []ports.DockerRemovable{}
	add := func(kind string, count int, bytes int64) {
		if count > 0 {
			removed = append(removed, ports.DockerRemovable{Kind: kind, Count: count, Bytes: bytes})
		}
	}
	count, err := e.RemoveLeftovers(ctx, keep)
	add(ports.DockerLeftovers, count, 0)
	errs := []error{err}

	images, err := e.unusedImages(ctx)
	errs = append(errs, err)
	count = 0
	var bytes int64
	for _, image := range images {
		if image.recent && !clean.Images {
			continue
		}
		if _, err := e.docker(ctx, "rmi", image.name); err != nil {
			errs = append(errs, err)
			continue
		}
		count, bytes = count+1, bytes+image.bytes
	}
	add(ports.DockerImages, count, bytes)

	e.assetsMu.Lock()
	runtimes, err := e.oldRuntimes(ctx)
	errs = append(errs, err)
	count, bytes = 0, 0
	for _, path := range runtimes {
		used, _ := diskusage.Dir(ctx, path)
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, errors.Errorf("remove an old copy of PullCrew: %w", err))
			continue
		}
		count, bytes = count+1, bytes+used
	}
	e.assetsMu.Unlock()
	add(ports.DockerRuntimes, count, bytes)

	if clean.Logins {
		e.loginsMu.Lock()
		logins, err := e.unusedLogins(ctx)
		errs = append(errs, err)
		count = 0
		for _, path := range logins {
			if err := os.Remove(path); err != nil {
				errs = append(errs, errors.Errorf("remove a copied login: %w", err))
				continue
			}
			count++
		}
		e.loginsMu.Unlock()
		add(ports.DockerLogins, count, 0)
	}
	return removed, errors.Join(errs...)
}
