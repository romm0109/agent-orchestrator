package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

type dockerAgent struct {
	Agent        string    `json:"agent"`
	State        string    `json:"state"`
	Reason       string    `json:"reason,omitempty"`
	Version      string    `json:"version,omitempty"`
	HostPrograms []string  `json:"hostPrograms,omitempty"`
	CheckedAt    time.Time `json:"checkedAt"`
}

type dockerAgentsResponse struct {
	Running bool          `json:"running"`
	Pending []string      `json:"pending"`
	Error   string        `json:"error,omitempty"`
	Agents  []dockerAgent `json:"agents"`
}

const (
	dockerSyncPoll = time.Second
	// The agent's image may have to be built first.
	dockerSignInTimeout = 30 * time.Minute
)

var dockerAgentStates = map[string]string{
	"ready": "ready", "unconfirmed": "starts, sign-in unknown", "needs_sign_in": "needs sign-in", "failed": "failed", "not_possible": "not possible",
}

func newDockerCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{Use: "docker", Short: "Prepare this computer for Docker mode"}
	agents := &cobra.Command{Use: "agents", Short: "Make this computer's agents work in containers"}
	agents.AddCommand(newDockerAgentsListCommand(ctx), newDockerAgentsSyncCommand(ctx), newDockerAgentsLoginCommand(ctx))
	cmd.AddCommand(agents)
	return cmd
}

func newDockerAgentsListCommand(ctx *commandContext) *cobra.Command {
	return markJSON(&cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Show which agents work in containers, from the last sync",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var report dockerAgentsResponse
			if err := ctx.getJSON(cmd.Context(), "docker/agents", &report); err != nil {
				return err
			}
			return ctx.printDockerAgents(cmd.OutOrStdout(), report, nil)
		},
	})
}

func newDockerAgentsSyncCommand(ctx *commandContext) *cobra.Command {
	return markJSON(&cobra.Command{
		Use:   "sync [agent...]",
		Short: "Install the Linux version of each agent, copy its settings and login, and test it in a container",
		Long: "Find the agents installed on this computer, or only the named ones, and make each work in a container: install its Linux version,\n" +
			"copy its settings, skills and login, start it in a container and check that it is signed in. The computer's own logins never change.\n" +
			"macOS can ask you to allow reading a login from the Keychain.",
		Example: "  ao docker agents sync\n  ao docker agents sync cursor grok",
		RunE: func(cmd *cobra.Command, args []string) error {
			return ctx.syncDockerAgents(cmd, args)
		},
	})
}

func (c *commandContext) syncDockerAgents(cmd *cobra.Command, only []string) error {
	var report dockerAgentsResponse
	if err := c.postJSON(cmd.Context(), "docker/agents/sync", map[string][]string{"agents": only}, &report); err != nil {
		return err
	}
	progress := c.humanOut(cmd)
	waiting := report.Pending
	if len(waiting) == 0 && len(report.Agents) == 0 {
		_, err := fmt.Fprintln(progress, "No agents are installed on this computer.")
		return err
	}
	names := slices.Clone(waiting)
	if len(waiting) > 0 {
		_, _ = fmt.Fprintf(progress, "Preparing %s. The first time can take some minutes.\n", strings.Join(waiting, ", "))
	}
	for report.Running {
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(dockerSyncPoll):
		}
		report = dockerAgentsResponse{}
		if err := c.getJSON(cmd.Context(), "docker/agents", &report); err != nil {
			return err
		}
		for _, agent := range report.Agents {
			if slices.Contains(waiting, agent.Agent) && !slices.Contains(report.Pending, agent.Agent) {
				_, _ = fmt.Fprintf(progress, "%s: %s\n", agent.Agent, dockerAgentStates[agent.State])
			}
		}
		waiting = report.Pending
	}
	if err := c.printDockerAgents(cmd.OutOrStdout(), report, names); err != nil {
		return err
	}
	if report.Error != "" {
		return fmt.Errorf("the sync did not finish: %s", report.Error)
	}
	return nil
}

func (c *commandContext) printDockerAgents(w io.Writer, report dockerAgentsResponse, only []string) error {
	if c.json {
		return writeJSON(w, report)
	}
	if len(report.Agents) == 0 {
		_, err := fmt.Fprintln(w, "No agents are prepared yet. Run `ao docker agents sync`.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "\nAGENT\tSTATE\tDETAIL")
	var programs []string
	for _, agent := range report.Agents {
		if only != nil && !slices.Contains(only, agent.Agent) {
			continue
		}
		detail := agent.Reason
		if detail == "" {
			detail = agent.Version
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\n", agent.Agent, dockerAgentStates[agent.State], detail)
		for _, program := range agent.HostPrograms {
			programs = append(programs, "  "+agent.Agent+": "+program)
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if len(programs) > 0 {
		_, err := fmt.Fprintf(w, "\nThese settings name programs of this computer, which containers do not have:\n%s\n", strings.Join(programs, "\n"))
		return err
	}
	return nil
}

func newDockerAgentsLoginCommand(ctx *commandContext) *cobra.Command {
	return &cobra.Command{
		Use:   "login <agent>",
		Short: "Sign an agent in for containers only, when its login cannot be copied",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var response struct {
				Command []string `json:"command"`
			}
			if err := ctx.doJSONPathWithHeadersAndTimeout(cmd.Context(), http.MethodPost, "/api/v1/docker/agents/"+url.PathEscape(args[0])+"/sign-in", nil, &response, nil, dockerSignInTimeout); err != nil {
				return err
			}
			if len(response.Command) == 0 {
				return fmt.Errorf("no sign-in command for %s", args[0])
			}
			signIn := aoprocess.CommandContext(cmd.Context(), response.Command[0], response.Command[1:]...)
			signIn.Stdin, signIn.Stdout, signIn.Stderr = os.Stdin, os.Stdout, os.Stderr
			failure := signIn.Run()
			if err := ctx.syncDockerAgents(cmd, args); err != nil {
				return err
			}
			if failure != nil {
				return fmt.Errorf("sign in to %s: %w", args[0], failure)
			}
			return nil
		},
	}
}
