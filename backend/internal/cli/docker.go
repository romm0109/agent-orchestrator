package cli

import (
	"context"
	"encoding/json"
	"errors"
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

// dockerWaitDTO mirrors domain.DockerStatus.
type dockerWaitDTO struct {
	State   string    `json:"state"`
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Since   time.Time `json:"since"`
}

func (d *dockerWaitDTO) waiting() bool { return d != nil && d.State == "waiting" }

type dockerRemovableDTO struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes,omitempty"`
}

type dockerStatusDTO struct {
	Installed   bool   `json:"installed"`
	Running     bool   `json:"running"`
	Error       string `json:"error,omitempty"`
	InstallURL  string `json:"installUrl,omitempty"`
	MemoryBytes int64  `json:"memoryBytes,omitempty"`
	FreeBytes   int64  `json:"freeBytes,omitempty"`
	DiskLow     bool   `json:"diskLow"`
	Containers  []struct {
		SessionID string `json:"sessionId"`
		State     string `json:"state"`
	} `json:"containers"`
	Removable []dockerRemovableDTO `json:"removable"`
}

const dockerPoll = 2 * time.Second

type dockerSetupContentDTO struct {
	Packages []string `json:"packages"`
	Install  []string `json:"install"`
	Prepare  []string `json:"prepare"`
	Services []struct {
		Name  string `json:"name"`
		Image string `json:"image"`
	} `json:"services"`
	Data []string `json:"data"`
	Apps []struct {
		Name string `json:"name"`
		Run  string `json:"run"`
		Port int    `json:"port"`
	} `json:"apps"`
	Test []string `json:"test"`
}

type dockerSetupVersionDTO struct {
	Setup     json.RawMessage `json:"setup"`
	Digest    string          `json:"digest"`
	SessionID string          `json:"sessionId,omitempty"`
}

type dockerTryDTO struct {
	Digest      string    `json:"digest"`
	State       string    `json:"state"`
	Step        string    `json:"step,omitempty"`
	Error       string    `json:"error,omitempty"`
	Log         string    `json:"log,omitempty"`
	MemoryBytes int64     `json:"memoryBytes,omitempty"`
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt,omitzero"`
}

type dockerSetupDTO struct {
	Enabled          bool                   `json:"enabled"`
	Approved         *dockerSetupVersionDTO `json:"approved,omitempty"`
	Proposed         *dockerSetupVersionDTO `json:"proposed,omitempty"`
	Try              *dockerTryDTO          `json:"try,omitempty"`
	SuggestedWorkers int                    `json:"suggestedWorkers,omitempty"`
}

type dockerServicesDTO struct {
	Ready bool   `json:"ready"`
	Step  string `json:"step,omitempty"`
}

func newDockerCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "docker",
		Short: "Set up and use a project's Docker mode",
		Long: `Docker mode runs each worker in its own container with its own app, services
and sample data. Turn it on with "ao project set-config <project> --docker on",
or for one worker with "ao spawn --docker".`,
	}
	cmd.AddCommand(newDockerSetupCommand(ctx), newDockerServicesCommand(ctx), newDockerStatusCommand(ctx), newDockerCleanCommand(ctx), newDockerWorktreeCommand(ctx), newDockerAgentsCommand(ctx))
	return cmd
}

func newDockerSetupCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Write, try and approve how a project runs in Docker",
	}
	var project string
	cmd.PersistentFlags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")

	show := markJSON(&cobra.Command{
		Use:   "show",
		Short: "Show the approved setup, the one that waits for approval, and the last try-out",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			id, setup, err := ctx.dockerSetup(cmd.Context(), project)
			if err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), setup)
			}
			return writeDockerSetup(cmd.OutOrStdout(), id, setup)
		},
	})

	var agent string
	write := markJSON(&cobra.Command{
		Use:   "write [change]",
		Short: "Start an agent that writes the setup, or changes the approved one",
		Args:  atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := ctx.dockerProject(cmd.Context(), project)
			if err != nil {
				return err
			}
			body := map[string]string{"harness": agent, "change": strings.Join(args, " ")}
			var out struct {
				Session struct {
					ID string `json:"id"`
				} `json:"session"`
			}
			if err := ctx.postJSON(cmd.Context(), dockerSetupPath(id)+"/write", body, &out); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"sessionId": out.Session.ID})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s writes the Docker setup of %s\n", out.Session.ID, id)
			return err
		},
	})
	write.Flags().StringVar(&agent, "agent", "", "Agent that writes it, claude-code or codex (default: the project's worker agent)")

	try := markJSON(&cobra.Command{
		Use:   "try <file>",
		Short: "Build and run a setup in a throwaway container, and wait for the result",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, body, err := ctx.dockerSetupFile(cmd.Context(), project, args[0])
			if err != nil {
				return err
			}
			if err := ctx.postJSON(cmd.Context(), dockerSetupPath(id)+"/try", body, nil); err != nil {
				return err
			}
			setup, err := ctx.waitForDockerTry(cmd, id)
			if err != nil {
				return err
			}
			if ctx.json {
				if err := writeJSON(cmd.OutOrStdout(), setup.Try); err != nil {
					return err
				}
			} else if err := writeDockerTry(cmd.OutOrStdout(), id, setup); err != nil {
				return err
			}
			if setup.Try.State != "passed" {
				return errors.New("the try-out did not pass")
			}
			return nil
		},
	})

	propose := markJSON(&cobra.Command{
		Use:   "propose <file>",
		Short: "Save a setup for the user to approve",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, body, err := ctx.dockerSetupFile(cmd.Context(), project, args[0])
			if err != nil {
				return err
			}
			var setup dockerSetupDTO
			if err := ctx.postJSON(cmd.Context(), dockerSetupPath(id)+"/propose", body, &setup); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), setup)
			}
			return writeDockerSetup(cmd.OutOrStdout(), id, setup)
		},
	})

	cmd.AddCommand(show, write, try, propose,
		newDockerAnswerCommand(ctx, &project, "approve", "Let workers run the proposed setup (only the user can)"),
		newDockerAnswerCommand(ctx, &project, "decline", "Drop the proposed setup (only the user can)"))
	return cmd
}

func newDockerAnswerCommand(ctx *commandContext, project *string, answer, short string) *cobra.Command {
	return markJSON(&cobra.Command{
		Use:   answer + " <version>",
		Short: short,
		Long:  short + ".\n\n<version> is the one that \"ao docker setup show\" lists, so you answer for exactly the setup you read.",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if ctx.fromSession != "" {
				return exitError{code: exitNeedsInput, err: fmt.Errorf("only the user can %s a Docker setup: ask them to run ao docker setup %s %s", answer, answer, args[0])}
			}
			id, err := ctx.dockerProject(cmd.Context(), *project)
			if err != nil {
				return err
			}
			var setup dockerSetupDTO
			if err := ctx.postJSON(cmd.Context(), dockerSetupPath(id)+"/"+answer, map[string]string{"digest": args[0]}, &setup); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), setup)
			}
			return writeDockerSetup(cmd.OutOrStdout(), id, setup)
		},
	})
}

func newDockerServicesCommand(ctx *commandContext) *cobra.Command {
	var reset bool
	cmd := markJSON(&cobra.Command{
		Use:   "services",
		Short: "Start this worker's services and load its sample data, and wait until they are ready",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			session, ready := ctx.fromSession, "The services are ready"
			if session == "" {
				session, ready = os.Getenv(envDockerReview), "The app and its services are ready"
			}
			if session == "" {
				return usageError{errors.New("run ao docker services inside a session")}
			}
			path := "sessions/" + url.PathEscape(session) + "/docker-services"
			step := ""
			for {
				var out dockerServicesDTO
				if err := ctx.postJSON(cmd.Context(), path, map[string]bool{"reset": reset}, &out); err != nil {
					return err
				}
				if out.Ready {
					if ctx.json {
						return writeJSON(cmd.OutOrStdout(), out)
					}
					_, err := fmt.Fprintln(cmd.OutOrStdout(), ready)
					return err
				}
				reset = false
				if out.Step != step {
					step = out.Step
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), step)
				}
			}
		},
	})
	cmd.Flags().BoolVar(&reset, "reset", false, "Delete this worker's data first, so the sample data is loaded again")
	return cmd
}

func newDockerStatusCommand(ctx *commandContext) *cobra.Command {
	return markJSON(&cobra.Command{
		Use:   "status",
		Short: "Show whether Docker runs, the workers' containers, the free disk space and what can be removed",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var status dockerStatusDTO
			if err := ctx.getJSON(cmd.Context(), "docker/status", &status); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), status)
			}
			return writeDockerStatus(cmd.OutOrStdout(), status)
		},
	})
}

func newDockerCleanCommand(ctx *commandContext) *cobra.Command {
	var images, logins bool
	cmd := markJSON(&cobra.Command{
		Use:   "clean",
		Short: "Remove containers, data, images and copies that no worker uses",
		Long: `Remove the containers and data of workers that are gone, images that no worker
used for a while, and old copies of PullCrew for containers. Workers, their
clones and their data stay.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out struct {
				Removed []dockerRemovableDTO `json:"removed"`
			}
			if err := ctx.postJSON(cmd.Context(), "docker/clean", map[string]bool{"images": images, "logins": logins}, &out); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			if len(out.Removed) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "Nothing to remove")
				return err
			}
			return writeDockerRemovable(cmd.OutOrStdout(), "Removed ", out.Removed)
		},
	})
	cmd.Flags().BoolVar(&images, "all", false, "Also remove recent images that no worker uses; the next worker builds them again")
	cmd.Flags().BoolVar(&logins, "logins", false, "Also remove copied logins that no running container uses; a worker copies its login again when it starts")
	return cmd
}

func newDockerWorktreeCommand(ctx *commandContext) *cobra.Command {
	return markJSON(&cobra.Command{
		Use:   "worktree <session>",
		Short: "Start a worker that waits for its container in a worktree instead (only the user can)",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if ctx.fromSession != "" {
				return exitError{code: exitNeedsInput, err: fmt.Errorf("only the user can move a Docker worker to a worktree: ask them to run ao docker worktree %s", args[0])}
			}
			var out struct {
				Session spawnedSession `json:"session"`
			}
			if err := ctx.postJSON(cmd.Context(), "sessions/"+url.PathEscape(args[0])+"/docker-worktree", nil, &out); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s starts in a worktree\n", out.Session.ID)
			return err
		},
	})
}

func dockerSize(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30)) }

func writeDockerRemovable(out io.Writer, prefix string, removable []dockerRemovableDTO) error {
	names := map[string]string{
		"leftovers": "containers and data of workers that are gone", "images": "unused images",
		"runtimes": "old copies of PullCrew", "logins": "copied logins that no running container uses",
	}
	for _, item := range removable {
		text := fmt.Sprintf("%s%d %s", prefix, item.Count, names[item.Kind])
		if item.Bytes > 0 {
			text += ", " + dockerSize(item.Bytes)
		}
		if _, err := fmt.Fprintln(out, text); err != nil {
			return err
		}
	}
	return nil
}

func writeDockerStatus(out io.Writer, status dockerStatusDTO) error {
	var text strings.Builder
	switch {
	case !status.Installed:
		fmt.Fprintf(&text, "Docker is not installed. Get it from %s\n", status.InstallURL)
	case !status.Running:
		fmt.Fprintf(&text, "Docker is not running: %s\n", status.Error)
	default:
		fmt.Fprintf(&text, "Docker is running, with %s of memory\n", dockerSize(status.MemoryBytes))
	}
	if status.FreeBytes > 0 {
		fmt.Fprintf(&text, "%s of disk space is free\n", dockerSize(status.FreeBytes))
	}
	if status.DiskLow {
		text.WriteString("That is too little to start a new container\n")
	}
	for _, container := range status.Containers {
		fmt.Fprintf(&text, "%s: %s\n", container.SessionID, container.State)
	}
	if _, err := io.WriteString(out, text.String()); err != nil {
		return err
	}
	if len(status.Removable) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out, "ao docker clean can remove (images with --all, logins with --logins):"); err != nil {
		return err
	}
	return writeDockerRemovable(out, "  ", status.Removable)
}

func waitDocker(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(dockerPoll):
		return nil
	}
}

func dockerSetupPath(project string) string {
	return "projects/" + url.PathEscape(project) + "/docker-setup"
}

func (c *commandContext) dockerProject(ctx context.Context, project string) (string, error) {
	resolved, err := c.resolveSpawnProject(ctx, project)
	return resolved.ID, err
}

func (c *commandContext) dockerSetup(ctx context.Context, project string) (string, dockerSetupDTO, error) {
	var out dockerSetupDTO
	id, err := c.dockerProject(ctx, project)
	if err != nil {
		return "", out, err
	}
	err = c.getJSON(ctx, dockerSetupPath(id), &out)
	return id, out, err
}

func (c *commandContext) dockerSetupFile(ctx context.Context, project, file string) (string, map[string]json.RawMessage, error) {
	data, err := os.ReadFile(file) //nolint:gosec // The file the user or agent names.
	if err != nil {
		return "", nil, usageError{err}
	}
	if !json.Valid(data) {
		return "", nil, usageError{fmt.Errorf("%s is not valid JSON", file)}
	}
	id, err := c.dockerProject(ctx, project)
	return id, map[string]json.RawMessage{"setup": data}, err
}

func (c *commandContext) waitForDockerTry(cmd *cobra.Command, id string) (dockerSetupDTO, error) {
	step := ""
	for {
		var out dockerSetupDTO
		if err := c.getJSON(cmd.Context(), dockerSetupPath(id), &out); err != nil {
			return out, err
		}
		if out.Try == nil {
			return out, errors.New("the try-out ended without a result; try again")
		}
		if out.Try.State != "running" {
			return out, nil
		}
		if out.Try.Step != step {
			step = out.Try.Step
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), step)
		}
		if err := waitDocker(cmd.Context()); err != nil {
			return out, err
		}
	}
}

func writeDockerTry(out io.Writer, project string, setup dockerSetupDTO) error {
	try := setup.Try
	text := "The try-out of " + try.Digest + " " + try.State
	if took := try.FinishedAt.Sub(try.StartedAt); took > 0 {
		text += " after " + took.Round(time.Second).String()
	}
	if try.Step != "" {
		text += ": " + try.Step
	}
	if try.Error != "" {
		text += "\n" + try.Error
	}
	if try.Log != "" {
		text += "\n\n" + strings.TrimRight(try.Log, "\n")
	}
	if try.MemoryBytes > 0 {
		text += fmt.Sprintf("\nIt used up to %d MB of memory.", try.MemoryBytes>>20)
	}
	if setup.SuggestedWorkers > 0 && try.State == "passed" {
		text += fmt.Sprintf("\nAbout %d workers fit in Docker's memory: ao project set-config %s --max-workers %d", setup.SuggestedWorkers, project, setup.SuggestedWorkers)
	}
	_, err := fmt.Fprintln(out, text)
	return err
}

func writeDockerSetup(out io.Writer, project string, setup dockerSetupDTO) error {
	var text strings.Builder
	state := "off"
	if setup.Enabled {
		state = "on"
	}
	fmt.Fprintf(&text, "Docker mode is %s for new workers of %s\n", state, project)
	for _, version := range []struct {
		title string
		dto   *dockerSetupVersionDTO
	}{{"Approved setup", setup.Approved}, {"Waits for your approval:", setup.Proposed}} {
		if version.dto == nil {
			continue
		}
		var content dockerSetupContentDTO
		if err := json.Unmarshal(version.dto.Setup, &content); err != nil {
			return err
		}
		fmt.Fprintf(&text, "\n%s %s\n", version.title, version.dto.Digest)
		content.write(&text)
	}
	if setup.Approved == nil && setup.Proposed == nil {
		fmt.Fprintf(&text, "\nIt has no setup yet. To have an agent write one: ao docker setup write --project %s\n", project)
	}
	if setup.Proposed != nil {
		fmt.Fprintf(&text, "\nRead all of it with --json, then run: ao docker setup approve %s --project %s\n", setup.Proposed.Digest, project)
	}
	if _, err := io.WriteString(out, text.String()); err != nil || setup.Try == nil {
		return err
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	return writeDockerTry(out, project, setup)
}

func (s dockerSetupContentDTO) write(out *strings.Builder) {
	line := func(title string, values []string) {
		if len(values) > 0 {
			fmt.Fprintf(out, "  %-10s %s\n", title, strings.Join(values, "\n             "))
		}
	}
	if len(s.Packages) > 0 {
		line("Packages", []string{strings.Join(s.Packages, " ")})
	}
	line("Installs", s.Install)
	line("Prepares", s.Prepare)
	services := make([]string, 0, len(s.Services))
	for _, service := range s.Services {
		services = append(services, service.Name+" ("+service.Image+")")
	}
	line("Services", services)
	line("Data", s.Data)
	apps := make([]string, 0, len(s.Apps))
	for _, app := range s.Apps {
		apps = append(apps, fmt.Sprintf("%s on port %d: %s", app.Name, app.Port, app.Run))
	}
	line("Apps", apps)
	line("Tests", s.Test)
}

type dockerAgent struct {
	Agent        string    `json:"agent"`
	State        string    `json:"state"`
	CanSignIn    bool      `json:"canSignIn,omitempty"`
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

func newDockerAgentsCommand(ctx *commandContext) *cobra.Command {
	agents := &cobra.Command{Use: "agents", Short: "Make this computer's agents work in containers"}
	agents.AddCommand(newDockerAgentsListCommand(ctx), newDockerAgentsSyncCommand(ctx), newDockerAgentsLoginCommand(ctx))
	return agents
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
		if agent.State == "needs_sign_in" && agent.CanSignIn {
			detail += " Run `ao docker agents login " + agent.Agent + "`."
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
