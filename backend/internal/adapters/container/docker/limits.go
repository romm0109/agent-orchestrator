package docker

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func (e *Engine) limits(ctx context.Context, project domain.ProjectID) (domain.DockerLimits, error) {
	if e.opts.Limits == nil {
		return domain.DockerLimits{}, nil
	}
	limits, err := e.opts.Limits(ctx, project)
	if err != nil {
		return limits, errors.Errorf("read the project's container limits: %w", err)
	}
	if limits.CPUs > 0 {
		// Docker refuses more than the computer has.
		cpus, err := e.cpus(ctx)
		if err != nil {
			return limits, err
		}
		limits.CPUs = min(limits.CPUs, cpus)
	}
	return limits, nil
}

func (e *Engine) cpus(ctx context.Context) (int, error) {
	out, err := e.docker(ctx, "info", "--format", "{{.NCPU}}")
	if err != nil {
		return 0, err
	}
	cpus, err := strconv.Atoi(out)
	if err != nil {
		return 0, errors.Errorf("read Docker's CPU cores: %w", err)
	}
	return cpus, nil
}

func memoryArgs(bytes int64) []string {
	value := strconv.FormatInt(bytes, 10)
	// The same value for both means no swap, which would slow down every worker.
	return []string{"--memory", value, "--memory-swap", value}
}

func (e *Engine) limitArgs(ctx context.Context, project domain.ProjectID) ([]string, error) {
	limits, err := e.limits(ctx, project)
	if err != nil {
		return nil, err
	}
	var args []string
	if limits.MemoryGB > 0 {
		args = memoryArgs(limits.MemoryBytes())
	}
	if limits.CPUs > 0 {
		args = append(args, "--cpus", strconv.Itoa(limits.CPUs))
	}
	return args, nil
}

// applyLimits gives an existing container the project's limits. A running one
// never gets less memory, because that would stop its programs.
func (e *Engine) applyLimits(ctx context.Context, container string, project domain.ProjectID) error {
	limits, err := e.limits(ctx, project)
	if err != nil {
		return err
	}
	out, err := e.docker(ctx, "inspect", "-f", "{{.State.Running}} {{.HostConfig.Memory}} {{.HostConfig.NanoCpus}}", container)
	if err != nil {
		return err
	}
	var running bool
	var memory, nanoCPUs int64
	if _, err := fmt.Sscan(out, &running, &memory, &nanoCPUs); err != nil {
		return errors.Errorf("read the limits of %s: %w", container, err)
	}
	// Docker cannot take a limit away, so without one a container may use everything.
	want := limits.MemoryBytes()
	if want == 0 && memory != 0 {
		want = e.Memory(ctx)
	}
	var args []string
	if want != 0 && want != memory && (!running || memory != 0 && want > memory) {
		args = memoryArgs(want)
	}
	cpus := limits.CPUs
	if cpus == 0 && nanoCPUs != 0 {
		if cpus, err = e.cpus(ctx); err != nil {
			return err
		}
	}
	if cpus != 0 && int64(cpus)*1e9 != nanoCPUs {
		args = append(args, "--cpus", strconv.Itoa(cpus))
	}
	if len(args) == 0 {
		return nil
	}
	_, err = e.docker(ctx, append(append([]string{"update"}, args...), container)...)
	return err
}

// ApplyLimits gives the project's running containers its new limits. Less memory waits for their next start.
func (e *Engine) ApplyLimits(ctx context.Context, project domain.ProjectID) error {
	out, err := e.docker(ctx, "ps", "--filter", "label="+dataLabel+"="+e.dataKey(), "--filter", "label="+dockerreap.SessionLabel,
		"--format", `{{.Names}}|{{.Label "`+dockerreap.SessionLabel+`"}}`)
	if err != nil {
		return err
	}
	var errs []error
	for line := range strings.Lines(out) {
		container, session, _ := strings.Cut(strings.TrimSpace(line), "|")
		if clone := box.DockerClone(e.opts.DataDir, session); clone != "" && projectOf(clone) == project {
			errs = append(errs, e.applyLimits(ctx, container, project))
		}
	}
	return errors.Join(errs...)
}

// explainMemory runs a part of the setup, and says so when it failed because a program ran out of memory.
func (e *Engine) explainMemory(ctx context.Context, name string, run func() error) error {
	before, beforeErr := e.memoryKills(ctx, name)
	err := run()
	var failed *ports.DockerSetupError
	if beforeErr != nil || !errors.As(err, &failed) {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	container := ""
	if kills, err := e.memoryKills(ctx, name); err == nil && kills > before {
		container = name
	} else if out, err := e.docker(ctx, "ps", "-a", "--filter", "name=^/"+name+serviceInfix, "--format", "{{.Names}}"); err == nil {
		for _, service := range strings.Fields(out) {
			if killed, err := e.docker(ctx, "inspect", "-f", "{{.State.OOMKilled}}", service); err == nil && killed == "true" {
				container = cmp.Or(container, service)
			}
		}
	}
	if container == "" {
		return err
	}
	reason := "Docker ran out of memory"
	if out, err := e.docker(ctx, "inspect", "-f", "{{.HostConfig.Memory}}", container); err == nil {
		if limit, _ := strconv.ParseInt(out, 10, 64); limit > 0 {
			reason = "its container reached its memory limit of " + size(limit)
		}
	}
	failed.Err = errors.Errorf("%s: %w", reason, failed.Err)
	return err
}
