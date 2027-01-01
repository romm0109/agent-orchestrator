package cli

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/registry"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

func newContainerExecCommand() *cobra.Command {
	var binary, container, dir string
	var env []string
	cmd := &cobra.Command{
		Use:    "container-exec --container <name> -- <command> [args...]",
		Short:  "Run a command in a Docker mode session's container (internal)",
		Hidden: true,
		Args:   cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return containerlink.Exec(binary, container, dir, env, args)
		},
	}
	cmd.Flags().StringVar(&binary, "docker", "", "docker executable")
	cmd.Flags().StringVar(&container, "container", "", "container name")
	cmd.Flags().StringVar(&dir, "dir", "", "working folder")
	cmd.Flags().StringArrayVar(&env, "env", nil, "variable to pass on")
	return cmd
}

func newContainerCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "container-check <agent>",
		Short:  "Start an agent in a Docker mode container and check its sign-in (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(checkContainerAgent(cmd.Context(), domain.AgentHarness(args[0])))
		},
	}
}

func checkContainerAgent(ctx context.Context, harness domain.AgentHarness) containerlink.AgentCheck {
	agents := registry.Harnessed()
	index := slices.IndexFunc(agents, func(agent registry.HarnessAgent) bool { return agent.Harness == harness })
	if index < 0 {
		return containerlink.AgentCheck{Error: "unknown agent"}
	}
	result := containerlink.AgentCheck{Auth: ports.AgentAuthStatusUnknown}
	if resolver, ok := agents[index].Agent.(ports.AgentBinaryResolver); ok && !harness.BuiltInOn(runtime.GOOS) {
		binary, err := resolver.ResolveBinary(ctx)
		if err != nil {
			return containerlink.AgentCheck{Error: err.Error()}
		}
		version, err := containerAgentVersion(ctx, binary)
		if err != nil {
			return containerlink.AgentCheck{Error: err.Error()}
		}
		result.Version = version
	}
	if checker, ok := agents[index].Agent.(ports.AgentAuthChecker); ok {
		ctx, cancel := context.WithTimeout(ports.WithAgentAuthDataDir(ctx, os.Getenv("AO_DATA_DIR")), time.Minute)
		defer cancel()
		// An agent's first start in a new image can take longer than its check waits.
		for range 3 {
			if status, err := checker.AuthStatus(ctx); err == nil {
				result.Auth = status
				break
			}
		}
	}
	return result
}

// Not every agent has a version command, but each one has help.
func containerAgentVersion(ctx context.Context, binary string) (string, error) {
	var failure error
	started := false
	for _, argument := range []string{"--version", "version", "--help"} {
		tryCtx, cancel := context.WithTimeout(ctx, time.Minute)
		out, err := aoprocess.CommandContext(tryCtx, binary, argument).CombinedOutput()
		cancel()
		started = started || err == nil
		if err != nil && failure == nil {
			failure = errors.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		if version := containerlink.Version(string(out)); err == nil && version != "" && argument != "--help" {
			return version, nil
		}
	}
	if started {
		return "", nil
	}
	return "", failure
}

func newContainerBridgeCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "container-bridge <port>",
		Short:  "Connect a Docker mode container to the daemon (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			port, err := strconv.Atoi(args[0])
			if err != nil {
				return usageError{err}
			}
			return containerlink.Bridge(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), port)
		},
	}
}

func newContainerForwardCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "container-forward <address>=<port>...",
		Short:  "Join a Docker mode container's published ports to its apps (internal)",
		Hidden: true,
		Args:   cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return containerlink.Forward(cmd.Context(), args)
		},
	}
}
