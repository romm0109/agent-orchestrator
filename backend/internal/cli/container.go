package cli

import (
	"strconv"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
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
