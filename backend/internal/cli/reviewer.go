package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

const (
	reviewerAnswerWait = 100 * time.Second
	reviewerAnswerPoll = time.Second
)

type reviewerCapabilitiesDTO struct {
	Commands    []string `json:"commands,omitempty"`
	LiveTesting bool     `json:"liveTesting,omitempty"`
	Web         bool     `json:"web,omitempty"`
	MCP         bool     `json:"mcp,omitempty"`
}

type reviewerSettingsDTO struct {
	Name             string                   `json:"name"`
	Instructions     string                   `json:"instructions,omitempty"`
	Harness          string                   `json:"harness"`
	Model            string                   `json:"model,omitempty"`
	Effort           string                   `json:"effort,omitempty"`
	Capabilities     *reviewerCapabilitiesDTO `json:"capabilities,omitempty"`
	TimeLimitMinutes int                      `json:"timeLimitMinutes,omitempty"`
}

type createReviewerDTO struct {
	ProjectID string `json:"projectId,omitempty"`
	Mode      string `json:"mode,omitempty"`
	reviewerSettingsDTO
}

type reviewerDTO struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId,omitempty"`
	reviewerSettingsDTO
}

type projectReviewerDTO struct {
	Reviewer reviewerDTO `json:"reviewer"`
	Enabled  bool        `json:"enabled"`
	Mode     string      `json:"mode"`
}

type projectReviewersDTO struct {
	BuiltIn struct {
		Harness string `json:"harness"`
		Model   string `json:"model,omitempty"`
		Effort  string `json:"effort,omitempty"`
		Mode    string `json:"mode"`
	} `json:"builtIn"`
	Reviewers []projectReviewerDTO `json:"reviewers"`
}

type setProjectReviewerDTO struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode,omitempty"`
}

type reviewerProposalDTO struct {
	ID         string `json:"id"`
	Action     string `json:"action"`
	State      string `json:"state"`
	ReviewerID string `json:"reviewerId,omitempty"`
}

type reviewerProposalEnvelopeDTO struct {
	Proposal *reviewerProposalDTO `json:"proposal,omitempty"`
}

type reviewerResultDTO struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Next  string `json:"next,omitempty"`
}

type reviewerFlags struct {
	project, agent, model, effort, instructions, instructionsFile, name string
	commands                                                            []string
	liveTesting, web, mcp, automatic, global                            bool
	timeLimit                                                           int
}

func newReviewerCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "reviewer",
		Aliases: []string{"reviewers"},
		Short:   "Create and manage custom reviewers",
		Long: `Create, edit and list custom reviewers: named reviewers with their own
instructions, agent and model. Run one on a worker's PR with
"ao review trigger <session> --reviewer <name>".

When an agent runs these commands, a change to a reviewer that is global, runs
automatically, or may run commands, test the app, use the web or use connected
tools waits for the user's answer in the app. Any other change is saved at once.`,
	}
	cmd.AddCommand(
		newReviewerListCommand(ctx),
		newReviewerShowCommand(ctx),
		newReviewerAddCommand(ctx),
		newReviewerSetCommand(ctx),
		newReviewerRemoveCommand(ctx),
		newReviewerUseCommand(ctx, "on", "Use a reviewer in the project, or change when it runs there", true),
		newReviewerUseCommand(ctx, "off", "Stop using a global reviewer in the project", false),
	)
	return cmd
}

func (f *reviewerFlags) bindSettings(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&f.agent, "agent", "", "Agent that reviews, such as claude-code or codex")
	flags.StringVar(&f.model, "model", "", "Model (default: the agent's default)")
	flags.StringVar(&f.effort, "effort", "", "Reasoning effort (default: the model's default)")
	flags.StringVar(&f.instructions, "instructions", "", "What this reviewer checks")
	flags.StringVar(&f.instructionsFile, "instructions-file", "", "File to read the instructions from")
	flags.IntVar(&f.timeLimit, "time-limit", 0, "Longest one review may run, in minutes (default 60)")
	flags.StringArrayVar(&f.commands, "command", nil, "Exact command it may run in its own checkout, such as \"npm test\"; repeat for more")
	flags.BoolVar(&f.liveTesting, "live-testing", false, "Let it run the app and test it with any command and a browser")
	flags.BoolVar(&f.web, "web", false, "Let it search and open web pages")
	flags.BoolVar(&f.mcp, "mcp", false, "Let it use connected tools, which can change outside systems")
}

func (f *reviewerFlags) apply(cmd *cobra.Command, settings *reviewerSettingsDTO) error {
	changed := cmd.Flags().Changed
	if changed("instructions") && changed("instructions-file") {
		return usageError{errors.New("choose either --instructions or --instructions-file")}
	}
	if changed("instructions-file") {
		raw, err := os.ReadFile(f.instructionsFile)
		if err != nil {
			return usageError{fmt.Errorf("read --instructions-file: %w", err)}
		}
		settings.Instructions = string(raw)
	}
	for name, target := range map[string]struct {
		to   *string
		from string
	}{
		"agent": {&settings.Harness, f.agent}, "model": {&settings.Model, f.model}, "effort": {&settings.Effort, f.effort},
		"instructions": {&settings.Instructions, f.instructions},
	} {
		if changed(name) {
			*target.to = strings.TrimSpace(target.from)
		}
	}
	if changed("time-limit") {
		if f.timeLimit < 1 {
			return usageError{errors.New("--time-limit must be at least 1 minute")}
		}
		settings.TimeLimitMinutes = f.timeLimit
	}
	capabilities := reviewerCapabilitiesDTO{}
	if settings.Capabilities != nil {
		capabilities = *settings.Capabilities
	}
	if changed("command") {
		capabilities.Commands = nil
		for _, command := range f.commands {
			if command = strings.TrimSpace(command); command != "" {
				capabilities.Commands = append(capabilities.Commands, command)
			}
		}
	}
	if changed("live-testing") {
		capabilities.LiveTesting = f.liveTesting
	}
	if changed("web") {
		capabilities.Web = f.web
	}
	if changed("mcp") {
		capabilities.MCP = f.mcp
	}
	settings.Capabilities = &capabilities
	return nil
}

func newReviewerListCommand(ctx *commandContext) *cobra.Command {
	var project string
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the project's reviewers and the global ones it can use",
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, list, err := ctx.projectReviewers(cmd.Context(), project)
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			writer := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(writer, "NAME\tSCOPE\tRUNS\tAGENT\tMODEL\tEXTRA PERMISSIONS")
			_, _ = fmt.Fprintf(writer, "Built-in reviewer\tproject\t%s\t%s\t%s\tnone\n", reviewerRuns(true, list.BuiltIn.Mode), list.BuiltIn.Harness, orDefault(list.BuiltIn.Model))
			for i := range list.Reviewers {
				r := &list.Reviewers[i]
				_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Reviewer.Name, reviewerScope(&r.Reviewer), reviewerRuns(r.Enabled, r.Mode), r.Reviewer.Harness, orDefault(r.Reviewer.Model), reviewerPermissions(r.Reviewer.Capabilities))
			}
			return writer.Flush()
		},
	}
	cmd.Flags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	ctx.bindJSON(cmd, &jsonOutput)
	return cmd
}

func newReviewerShowCommand(ctx *commandContext) *cobra.Command {
	var project string
	cmd := markJSON(&cobra.Command{
		Use:   "show <name-or-id>",
		Short: "Show a custom reviewer's settings and instructions",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, found, err := ctx.findReviewer(cmd.Context(), project, args[0])
			if err != nil {
				return err
			}
			r := &found.Reviewer
			instructions := r.Instructions
			if instructions == "" {
				instructions = "none"
			}
			return ctx.printResult(cmd.OutOrStdout(), found, fmt.Sprintf(
				"%s (%s)\nid: %s\nruns: %s\nagent: %s\nmodel: %s\neffort: %s\ntime limit: %d minutes\nextra permissions: %s\ninstructions:\n%s",
				r.Name, reviewerScope(r), r.ID, reviewerRuns(found.Enabled, found.Mode), r.Harness, orDefault(r.Model), orDefault(r.Effort),
				r.TimeLimitMinutes, reviewerPermissions(r.Capabilities), instructions))
		},
	})
	cmd.Flags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	return cmd
}

func newReviewerAddCommand(ctx *commandContext) *cobra.Command {
	var f reviewerFlags
	cmd := markJSON(&cobra.Command{
		Use:   "add <name> --agent <agent> --instructions <text>",
		Short: "Create a custom reviewer, on demand and for this project unless a flag says otherwise",
		Example: "  ao reviewer add Security --agent codex --instructions \"Look for injection, broken access checks and leaked secrets.\"\n" +
			"  ao reviewer add \"UI tester\" --agent claude-code --live-testing --instructions-file ui-tester.md",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(f.agent) == "" {
				return usageError{errors.New("--agent is required")}
			}
			if f.global && (f.automatic || strings.TrimSpace(f.project) != "") {
				return usageError{errors.New("--global makes a reviewer for every project; leave out --project and --automatic, then turn it on with `ao reviewer on`")}
			}
			body := createReviewerDTO{reviewerSettingsDTO: reviewerSettingsDTO{Name: args[0]}}
			if err := f.apply(cmd, &body.reviewerSettingsDTO); err != nil {
				return err
			}
			if !f.global {
				project, err := ctx.resolveSpawnProject(cmd.Context(), f.project)
				if err != nil {
					return err
				}
				body.ProjectID = project.ID
				if f.automatic {
					body.Mode = "automatic"
				}
			}
			return ctx.changeReviewer(cmd, http.MethodPost, "reviewers", body, args[0], "created")
		},
	})
	f.bindSettings(cmd)
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "Project that owns it (default: this session's project)")
	cmd.Flags().BoolVar(&f.global, "global", false, "Make it available to every project instead")
	cmd.Flags().BoolVar(&f.automatic, "automatic", false, "Run it whenever a worker finishes (default: only when asked)")
	return cmd
}

func newReviewerSetCommand(ctx *commandContext) *cobra.Command {
	var f reviewerFlags
	cmd := markJSON(&cobra.Command{
		Use:   "set <name-or-id> [flags]",
		Short: "Change a custom reviewer; settings you leave out stay as they are",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, found, err := ctx.findReviewer(cmd.Context(), f.project, args[0])
			if err != nil {
				return err
			}
			settings := found.Reviewer.reviewerSettingsDTO
			if cmd.Flags().Changed("name") {
				settings.Name = f.name
			}
			if err := f.apply(cmd, &settings); err != nil {
				return err
			}
			return ctx.changeReviewer(cmd, http.MethodPut, "reviewers/"+url.PathEscape(found.Reviewer.ID), settings, settings.Name, "changed")
		},
	})
	f.bindSettings(cmd)
	cmd.Flags().StringVar(&f.name, "name", "", "New name")
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "Project id (default: this session's project)")
	return cmd
}

func newReviewerRemoveCommand(ctx *commandContext) *cobra.Command {
	var project string
	cmd := markJSON(&cobra.Command{
		Use:     "rm <name-or-id>",
		Aliases: []string{"remove"},
		Short:   "Delete a custom reviewer; its past reviews stay",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, found, err := ctx.findReviewer(cmd.Context(), project, args[0])
			if err != nil {
				return err
			}
			return ctx.changeReviewer(cmd, http.MethodDelete, "reviewers/"+url.PathEscape(found.Reviewer.ID), nil, found.Reviewer.Name, "deleted")
		},
	})
	cmd.Flags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	return cmd
}

func newReviewerUseCommand(ctx *commandContext, use, short string, enabled bool) *cobra.Command {
	var project string
	var automatic, onDemand bool
	cmd := markJSON(&cobra.Command{
		Use:   use + " <name-or-id>",
		Short: short,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if automatic && onDemand {
				return usageError{errors.New("choose either --automatic or --on-demand")}
			}
			projectID, found, err := ctx.findReviewer(cmd.Context(), project, args[0])
			if err != nil {
				return err
			}
			body := setProjectReviewerDTO{Enabled: enabled}
			if enabled {
				body.Mode = found.Mode
				if automatic {
					body.Mode = "automatic"
				} else if onDemand {
					body.Mode = "on_demand"
				}
			}
			path := "projects/" + url.PathEscape(projectID) + "/reviewers/" + url.PathEscape(found.Reviewer.ID)
			return ctx.changeReviewer(cmd, http.MethodPut, path, body, found.Reviewer.Name, "turned "+use)
		},
	})
	cmd.Flags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	if enabled {
		cmd.Flags().BoolVar(&automatic, "automatic", false, "Run it whenever a worker finishes")
		cmd.Flags().BoolVar(&onDemand, "on-demand", false, "Run it only when asked")
	}
	return cmd
}

func (c *commandContext) projectReviewers(ctx context.Context, project string) (string, projectReviewersDTO, error) {
	var list projectReviewersDTO
	resolved, err := c.resolveSpawnProject(ctx, project)
	if err != nil {
		return "", list, err
	}
	err = c.getJSON(ctx, "projects/"+url.PathEscape(resolved.ID)+"/reviewers", &list)
	return resolved.ID, list, err
}

func (c *commandContext) findReviewer(ctx context.Context, project, ref string) (string, projectReviewerDTO, error) {
	projectID, list, err := c.projectReviewers(ctx, project)
	if err != nil {
		return "", projectReviewerDTO{}, err
	}
	var named *projectReviewerDTO
	for i := range list.Reviewers {
		r := &list.Reviewers[i]
		if r.Reviewer.ID == ref {
			return projectID, *r, nil
		}
		if strings.EqualFold(r.Reviewer.Name, strings.TrimSpace(ref)) && (named == nil || r.Reviewer.ProjectID != "") {
			named = r
		}
	}
	if named == nil {
		return "", projectReviewerDTO{}, fmt.Errorf("no custom reviewer %q in project %s; `ao reviewer ls` lists them", ref, projectID)
	}
	return projectID, *named, nil
}

// changeReviewer sends one change. When only the user may make it, the daemon
// answers with a proposal, and this waits a while for their answer.
func (c *commandContext) changeReviewer(cmd *cobra.Command, method, path string, body any, name, done string) error {
	var response reviewerProposalEnvelopeDTO
	if err := c.doJSON(cmd.Context(), method, path, body, &response); err != nil {
		return err
	}
	proposal := response.Proposal
	if proposal == nil {
		return c.printResult(cmd.OutOrStdout(), reviewerResultDTO{Name: name, State: "saved"}, fmt.Sprintf("%s reviewer %q", done, name))
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "waiting for the user to answer in the app: %s\n", name); err != nil {
		return err
	}
	deadline := time.NewTimer(reviewerAnswerWait)
	defer deadline.Stop()
	tick := time.NewTicker(reviewerAnswerPoll)
	defer tick.Stop()
	for proposal.State == "pending" {
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-deadline.C:
			next := "Nothing is saved yet. The user can still approve it in this chat or under Settings, Reviewers. Do not send it again; tell the user it waits for them."
			return c.printResult(cmd.OutOrStdout(), reviewerResultDTO{Name: name, State: "pending", Next: next}, "not answered yet. "+next)
		case <-tick.C:
		}
		var current reviewerProposalEnvelopeDTO
		if err := c.getJSON(cmd.Context(), "reviewers/proposals/"+url.PathEscape(proposal.ID), &current); err != nil {
			return err
		}
		if current.Proposal == nil {
			return errors.New("the daemon returned no reviewer request")
		}
		proposal = current.Proposal
	}
	if proposal.State != "approved" {
		return fmt.Errorf("the user declined, so nothing changed for reviewer %q; do not ask again unless they want to", name)
	}
	return c.printResult(cmd.OutOrStdout(), reviewerResultDTO{Name: name, State: "saved"}, fmt.Sprintf("the user approved: %s reviewer %q", done, name))
}

func reviewerScope(r *reviewerDTO) string {
	if r.ProjectID == "" {
		return "global"
	}
	return "project"
}

func reviewerRuns(enabled bool, mode string) string {
	switch {
	case !enabled:
		return "off"
	case mode == "automatic":
		return "automatic"
	default:
		return "on demand"
	}
}

func orDefault(value string) string {
	if value == "" {
		return "default"
	}
	return value
}

func reviewerPermissions(c *reviewerCapabilitiesDTO) string {
	if c == nil {
		return "none"
	}
	var parts []string
	if len(c.Commands) > 0 {
		parts = append(parts, "commands ("+strings.Join(c.Commands, "; ")+")")
	}
	if c.LiveTesting {
		parts = append(parts, "live testing")
	}
	if c.Web {
		parts = append(parts, "web")
	}
	if c.MCP {
		parts = append(parts, "connected tools")
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}
