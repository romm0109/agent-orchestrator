package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/sessionartifacts"
	"github.com/aoagents/agent-orchestrator/backend/internal/skillassets"
)

type pluginUsesDTO struct {
	Events  []string `json:"events"`
	Actions []string `json:"actions"`
	UI      []string `json:"ui"`
}

func (u pluginUsesDTO) String() string {
	return cmp.Or(strings.Join(slices.Concat(u.Events, u.Actions, u.UI), ", "), "nothing")
}

type pluginDTO struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	Version      string        `json:"version"`
	State        string        `json:"state"`
	Reason       string        `json:"reason,omitempty"`
	Enabled      bool          `json:"enabled"`
	Uses         pluginUsesDTO `json:"uses"`
	ApprovedUses pluginUsesDTO `json:"approvedUses"`
	AllProjects  bool          `json:"allProjects"`
	ProjectIDs   []string      `json:"projectIds"`
	ReloadOnSave bool          `json:"reloadOnSave"`
	Hash         string        `json:"hash"`
	Path         string        `json:"path"`
	Asked        bool          `json:"asked,omitempty"`
}

type pluginListDTO struct {
	Plugins []pluginDTO `json:"plugins"`
}

type pluginPathRequest struct {
	Path string `json:"path"`
}

type pluginCheckDTO struct {
	ID       string               `json:"id"`
	Problems []pluginhost.Problem `json:"problems"`
}

type pluginRuntimeDTO struct {
	Node    string `json:"node"`
	HostDir string `json:"hostDir"`
}

type pluginOnRequest struct {
	Hash         string   `json:"hash"`
	AllProjects  bool     `json:"allProjects,omitempty"`
	ProjectIDs   []string `json:"projectIds,omitempty"`
	ReloadOnSave bool     `json:"reloadOnSave,omitempty"`
}

type pluginLogsDTO struct {
	Text string `json:"text"`
}

func pluginPath(id, suffix string) string { return "plugins/" + url.PathEscape(id) + suffix }

func newPluginCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Write, check and run plugins that add to PullCrew",
		Long: "Write, check and run plugins that add to PullCrew.\n\n" +
			"A plugin is a folder with a plugin.json and a TypeScript file. A new plugin is\n" +
			"off until the user turns it on. It runs with the user's access to this computer.",
		Example: `  ao plugin new rom.hello
  ao plugin check ./rom.hello
  ao plugin test ./rom.hello
  ao plugin add ./rom.hello
  ao plugin on rom.hello --all-projects`,
	}
	cmd.AddCommand(
		newPluginNewCommand(ctx), newPluginCheckCommand(ctx), newPluginTestCommand(ctx), newPluginAddCommand(ctx),
		newPluginListCommand(ctx), newPluginOnCommand(ctx), newPluginOffCommand(ctx), newPluginReloadCommand(ctx),
		newPluginLogsCommand(ctx), newPluginRemoveCommand(ctx),
	)
	return cmd
}

func newPluginNewCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	var example string
	cmd := &cobra.Command{
		Use:   "new <author.name> [folder]",
		Short: "Create a working starter plugin",
		Long: "Create a working starter plugin.\n\n" +
			"An agent's plugin goes into its session's own files, outside the repository,\n" +
			"unless you name a folder. The folder must not exist yet.\n\n" +
			"--example finish-checks starts from a plugin that runs the tests when a worker\n" +
			"finishes, asks the reviewer named Security, then asks the user. board replaces\n" +
			"the board, and chat-look changes how chat messages look.",
		Args: usageArgs(cobra.RangeArgs(1, 2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !pluginhost.ValidID(domain.PluginID(id)) {
				return usageError{fmt.Errorf("%q can't be a plugin id; use your name, a dot and the plugin's name in small letters, such as rom.hello", id)}
			}
			if !slices.Contains(pluginExamples, example) {
				return usageError{fmt.Errorf("there is no example %q; use one of %s", example, strings.Join(pluginExamples[1:], ", "))}
			}
			dir := id
			if len(args) == 2 {
				dir = args[1]
			} else if ctx.fromSession != "" {
				cfg, err := config.Load()
				if err != nil {
					return err
				}
				dir = filepath.Join(sessionartifacts.Dir(cfg.DataDir, domain.SessionID(ctx.fromSession)), "plugins", id)
			}
			dir, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			if err := writeStarterPlugin(dir, id, example); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": id, "path": dir})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Created %s\nEdit its code, then run:\n  ao plugin check %q\n  ao plugin test %q\n  ao plugin add %q\n", dir, dir, dir, dir)
			return err
		},
	}
	cmd.Flags().StringVar(&example, "example", "starter", "What to start from: "+strings.Join(pluginExamples, ", "))
	ctx.bindJSON(cmd, &asJSON)
	return cmd
}

var pluginExamples = []string{"starter", "finish-checks", "board", "chat-look"}

func writeStarterPlugin(dir, id, example string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o750); err != nil {
		return err
	}
	_, name, _ := strings.Cut(id, ".")
	name = strings.ReplaceAll(name, "-", " ")
	name = strings.ToUpper(name[:1]) + name[1:]
	fill := strings.NewReplacer("PLUGIN_ID", id, "PLUGIN_NAME", name)
	for file, source := range map[string]string{"plugin.json": example + "/plugin.json", "index.ts": example + "/index.ts", "ao-plugin.d.ts": "ao-plugin.d.ts", "screen.js": example + "/screen.js"} {
		data, err := skillassets.PluginFile(source)
		if file == "screen.js" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(fill.Replace(string(data))), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func folderArg(args []string) (string, error) {
	if len(args) == 0 {
		return os.Getwd()
	}
	return filepath.Abs(args[0])
}

func newPluginCheckCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check [folder]",
		Short: "Find mistakes in a plugin without running it",
		Args:  atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := folderArg(args)
			if err != nil {
				return err
			}
			var result pluginCheckDTO
			if err := ctx.postJSON(cmd.Context(), "plugins/check", pluginPathRequest{Path: path}, &result); err != nil {
				return err
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), result); err != nil {
					return err
				}
			} else {
				for _, problem := range result.Problems {
					if _, err := fmt.Fprintln(cmd.OutOrStdout(), problem); err != nil {
						return err
					}
				}
			}
			if n := len(result.Problems); n > 0 {
				return fmt.Errorf("found %d problem%s", n, pluralS(n))
			}
			if asJSON {
				return nil
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s has no problems.\n", result.ID)
			return err
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	return cmd
}

func newPluginAddCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "add [folder]",
		Short: "Copy a plugin into PullCrew, turned off",
		Long: "Copy a plugin into PullCrew, turned off.\n\n" +
			"Adding a plugin that is already there replaces its code. If it is on, the new\n" +
			"code waits for the user's approval.",
		Args: atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := folderArg(args)
			if err != nil {
				return err
			}
			var plugin pluginDTO
			if err := ctx.postJSON(cmd.Context(), "plugins", pluginPathRequest{Path: path}, &plugin); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), plugin)
			}
			next := "Turn it on with: ao plugin on " + plugin.ID
			if plugin.State == "on" || plugin.State == "starting" {
				next = "It is on."
			} else if ctx.fromSession != "" {
				next = "The user was told. Turning it on is their step."
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Added %s to %s\n%s\n", plugin.ID, plugin.Path, next)
			return err
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	return cmd
}

func newPluginListCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List plugins and what they are doing",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var list pluginListDTO
			if err := ctx.getJSON(cmd.Context(), "plugins", &list); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			if len(list.Plugins) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "No plugins. Create one with: ao plugin new <author.name>")
				return err
			}
			table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "ID\tVERSION\tSTATE\tPROJECTS\tUSES")
			for i := range list.Plugins {
				p := &list.Plugins[i]
				projects := cmp.Or(strings.Join(p.ProjectIDs, ", "), "-")
				if p.AllProjects {
					projects = "all"
				}
				_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", p.ID, cmp.Or(p.Version, "-"), p.State, projects, p.Uses)
			}
			if err := table.Flush(); err != nil {
				return err
			}
			for i := range list.Plugins {
				if p := &list.Plugins[i]; p.Reason != "" {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", p.ID, p.Reason); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	return cmd
}

func newPluginOnCommand(ctx *commandContext) *cobra.Command {
	var asJSON, all, reloadOnSave, yes bool
	var projects []string
	cmd := &cobra.Command{
		Use:   "on <id>",
		Short: "Approve a plugin's current code and run it",
		Long: "Approve a plugin's current code and run it.\n\n" +
			"Only the user can do this. When an agent runs it, PullCrew asks the user\n" +
			"and the command exits with code 3.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && len(projects) > 0 {
				return usageError{errors.New("use --all-projects or --project, not both")}
			}
			if ctx.fromSession != "" {
				return ctx.askToTurnOnPlugin(cmd, args[0], asJSON)
			}
			if asJSON && !yes {
				return usageError{errors.New("--json needs --yes, which approves the plugin's code")}
			}
			var plugin pluginDTO
			if err := ctx.getJSON(cmd.Context(), pluginPath(args[0], ""), &plugin); err != nil {
				return err
			}
			req := pluginOnRequest{Hash: plugin.Hash, AllProjects: all, ProjectIDs: projects, ReloadOnSave: plugin.ReloadOnSave}
			if cmd.Flags().Changed("reload-on-save") {
				req.ReloadOnSave = reloadOnSave
			}
			if !all && len(projects) == 0 {
				req.AllProjects, req.ProjectIDs = plugin.AllProjects, plugin.ProjectIDs
			}
			if !yes {
				approved, err := reviewPlugin(cmd, &plugin, &req)
				if err != nil {
					return err
				}
				if !approved {
					return errors.New("not turned on")
				}
			}
			if !req.AllProjects && len(req.ProjectIDs) == 0 {
				return usageError{errors.New("choose where it works: --all-projects or --project <id>")}
			}
			var on pluginDTO
			if err := ctx.postJSON(cmd.Context(), pluginPath(args[0], "/on"), req, &on); err != nil {
				return err
			}
			on, err := ctx.waitForPlugin(cmd.Context(), on)
			if err != nil {
				return err
			}
			return ctx.printPlugin(cmd, on, asJSON)
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	cmd.Flags().BoolVar(&all, "all-projects", false, "Let it work in every project")
	cmd.Flags().StringSliceVarP(&projects, "project", "p", nil, "Let it work in this project; repeat for more")
	cmd.Flags().BoolVar(&reloadOnSave, "reload-on-save", false, "Run changed code without asking again, while you write the plugin")
	cmd.Flags().BoolVar(&yes, "yes", false, "Approve without the question")
	return cmd
}

func (c *commandContext) askToTurnOnPlugin(cmd *cobra.Command, id string, asJSON bool) error {
	var plugin pluginDTO
	if err := c.postJSON(cmd.Context(), pluginPath(id, "/on"), pluginOnRequest{}, &plugin); err != nil {
		return err
	}
	if !plugin.Asked {
		return c.printPlugin(cmd, plugin, asJSON)
	}
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), plugin); err != nil {
			return err
		}
	}
	return exitError{code: exitNeedsInput, err: fmt.Errorf("only the user can turn on a plugin. They were asked about %s; tell them what it does and end your turn", id)}
}

func reviewPlugin(cmd *cobra.Command, plugin *pluginDTO, req *pluginOnRequest) (bool, error) {
	out := cmd.OutOrStdout()
	in := bufio.NewReader(cmd.InOrStdin())
	_, _ = fmt.Fprintf(out, "%s %s (%s)\n", plugin.Name, plugin.Version, plugin.ID)
	if plugin.Description != "" {
		_, _ = fmt.Fprintln(out, plugin.Description)
	}
	_, _ = fmt.Fprintf(out, "Uses: %s\nCode: %s\n\n", plugin.Uses, plugin.Path)
	_, _ = fmt.Fprintln(out, "It runs with your access to this computer, so it can read your files and use the internet.")
	if req.ReloadOnSave {
		_, _ = fmt.Fprintln(out, "Reload on save is on: later changes to its code run without asking you.")
	}
	ask := func(question string) (string, error) {
		_, _ = fmt.Fprint(out, question)
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimSpace(line), nil
	}
	if !req.AllProjects && len(req.ProjectIDs) == 0 {
		answer, err := ask("Which projects? Type all, or project ids separated by commas: ")
		if err != nil {
			return false, err
		}
		req.AllProjects = strings.EqualFold(answer, "all")
		if !req.AllProjects {
			req.ProjectIDs = strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || r == ' ' })
		}
	}
	answer, err := ask("Turn it on? Type yes to confirm: ")
	return strings.EqualFold(answer, "yes"), err
}

func (c *commandContext) waitForPlugin(ctx context.Context, plugin pluginDTO) (pluginDTO, error) {
	for range 100 {
		if plugin.State != "starting" {
			break
		}
		c.deps.Sleep(300 * time.Millisecond)
		var next pluginDTO
		if err := c.getJSON(ctx, pluginPath(plugin.ID, ""), &next); err != nil {
			return plugin, err
		}
		plugin = next
	}
	return plugin, nil
}

func (c *commandContext) printPlugin(cmd *cobra.Command, plugin pluginDTO, asJSON bool) error {
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), plugin)
	}
	line := plugin.ID + " is " + strings.ReplaceAll(plugin.State, "_", " ")
	if plugin.Reason != "" {
		line += ": " + plugin.Reason
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), line)
	return err
}

func newPluginOffCommand(ctx *commandContext) *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "off [id]",
		Short: "Stop a plugin and keep its data, or stop all of them",
		Args:  atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return usageError{errors.New("name one plugin, or use --all")}
			}
			if all {
				if err := ctx.postJSON(cmd.Context(), "plugins/off", nil, nil); err != nil {
					return err
				}
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), map[string]bool{"off": true})
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "All plugins are off.")
				return err
			}
			var plugin pluginDTO
			if err := ctx.postJSON(cmd.Context(), pluginPath(args[0], "/off"), nil, &plugin); err != nil {
				return err
			}
			return ctx.printPlugin(cmd, plugin, asJSON)
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	cmd.Flags().BoolVar(&all, "all", false, "Turn off every plugin")
	return cmd
}

func newPluginReloadCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "reload <id>",
		Short: "Restart a plugin that is on",
		Long: "Restart a plugin that is on, also after it was paused for crashing.\n" +
			"Changed code still needs approval with ao plugin on.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			var plugin pluginDTO
			if err := ctx.postJSON(cmd.Context(), pluginPath(args[0], "/reload"), nil, &plugin); err != nil {
				return err
			}
			plugin, err := ctx.waitForPlugin(cmd.Context(), plugin)
			if err != nil {
				return err
			}
			return ctx.printPlugin(cmd, plugin, asJSON)
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	return cmd
}

func newPluginLogsCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	var lines int
	cmd := &cobra.Command{
		Use:   "logs <id>",
		Short: "Show what a plugin printed",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			var logs pluginLogsDTO
			if err := ctx.getJSON(cmd.Context(), pluginPath(args[0], "/logs?lines="+strconv.Itoa(lines)), &logs); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), logs)
			}
			_, err := io.WriteString(cmd.OutOrStdout(), logs.Text)
			return err
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	cmd.Flags().IntVar(&lines, "lines", 200, "How many lines to show")
	return cmd
}

func newPluginRemoveCommand(ctx *commandContext) *cobra.Command {
	var asJSON, yes bool
	cmd := &cobra.Command{
		Use:     "remove <id>",
		Aliases: []string{"rm"},
		Short:   "Delete a plugin with its data and log",
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON && !yes {
				return usageError{errors.New("--json needs --yes")}
			}
			if !yes && ctx.fromSession == "" {
				confirmed, err := confirmTyped(cmd, fmt.Sprintf("Delete %s, its code, its saved data and its log? Type yes to confirm: ", args[0]))
				if err != nil {
					return err
				}
				if !confirmed {
					return errors.New("not removed")
				}
			}
			if err := ctx.deleteJSON(cmd.Context(), pluginPath(args[0], ""), nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"id": args[0], "removed": true})
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "Removed %s.\n", args[0])
			return err
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	cmd.Flags().BoolVar(&yes, "yes", false, "Delete without the question")
	return cmd
}

type pluginTestAction struct {
	Step   string          `json:"step,omitempty"`
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// pluginTestPart is one part of the plugin's UI, drawn at a made-up spot.
type pluginTestPart struct {
	domain.PluginUIPart
	Context domain.PluginUIContext `json:"context"`
	Drawn   json.RawMessage        `json:"drawn,omitempty"`
	Error   string                 `json:"error,omitempty"`
}

type pluginTestResult struct {
	Events  []string           `json:"events"`
	UI      []pluginTestPart   `json:"ui"`
	Actions []pluginTestAction `json:"actions"`
	Saved   map[string]any     `json:"saved"`
	Log     string             `json:"log"`
	Error   string             `json:"error,omitempty"`
}

func newPluginTestCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	var events, data, results []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "test [folder]",
		Short: "Run a plugin with made-up events and a stand-in for the app",
		Long: "Run a plugin with made-up events and a stand-in for the app, and draw its UI once.\n\n" +
			"No worker, notification or saved data is touched. The plugin's own code really\n" +
			"runs, with the permissions of this shell. e.run runs no command and says it\n" +
			"worked, and e.ask picks the first answer. Set other results with --result.",
		Example: `  ao plugin test ./rom.hello
  ao plugin test ./rom.checks --result 'tests={"ok":false,"exitCode":1,"output":"2 failed"}' --result 'look="Send back"'
  ao plugin test ./rom.hello --event worker.started --data '{"workerId":"w-1","workerName":"Fix login","projectId":"app"}'`,
		Args: atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := folderArg(args)
			if err != nil {
				return err
			}
			if len(data) > 0 && len(events) != 1 {
				return usageError{errors.New("--data needs exactly one --event")}
			}
			for _, value := range data {
				if !json.Valid([]byte(value)) {
					return usageError{fmt.Errorf("--data %s is not JSON", value)}
				}
			}
			given := map[string]json.RawMessage{}
			for _, value := range results {
				step, result, _ := strings.Cut(value, "=")
				if step == "" || !json.Valid([]byte(result)) {
					return usageError{fmt.Errorf("--result %s is not a step's name, = and JSON", value)}
				}
				given[step] = json.RawMessage(result)
			}
			folder, err := pluginhost.ReadFolder(path)
			if err != nil {
				return err
			}
			if len(folder.Problems) > 0 {
				return errors.New(folder.Problems[0].String())
			}
			var runtime pluginRuntimeDTO
			if err := ctx.getJSON(cmd.Context(), "plugins/runtime", &runtime); err != nil {
				return err
			}
			if len(events) == 0 {
				events = folder.Manifest.Uses.Events
			}
			testCtx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			result, err := testPlugin(testCtx, runtime, path, folder.Manifest, events, data, given)
			if err != nil {
				result.Error = err.Error()
			}
			if asJSON {
				if writeErr := writeJSON(cmd.OutOrStdout(), result); writeErr != nil {
					return writeErr
				}
			} else {
				printPluginTest(cmd.OutOrStdout(), &result)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return exitError{code: exitTimedOut, err: fmt.Errorf("the plugin did not finish in %s", timeout)}
			}
			return err
		},
	}
	ctx.bindJSON(cmd, &asJSON)
	cmd.Flags().StringSliceVar(&events, "event", nil, "Send this event; by default every event in uses.events")
	cmd.Flags().StringArrayVar(&data, "data", nil, "The event's data as JSON, instead of the made-up data; repeat to send the event again")
	cmd.Flags().StringArrayVar(&results, "result", nil, "What a step returns, as <step name>=<JSON>; repeat for more steps")
	cmd.Flags().DurationVar(&timeout, "timeout", time.Minute, "How long the plugin may take")
	return cmd
}

func printPluginTest(out io.Writer, result *pluginTestResult) {
	for _, event := range result.Events {
		_, _ = fmt.Fprintln(out, "Sent event:", event)
	}
	for _, part := range result.UI {
		where := cmp.Or(part.Near, part.Kind)
		switch {
		case part.Error != "":
			_, _ = fmt.Fprintf(out, "UI: %s in %s failed: %s\n", part.ID, where, part.Error)
		case string(part.Drawn) == "null" || len(part.Drawn) == 0:
			_, _ = fmt.Fprintf(out, "UI: %s in %s drew nothing\n", part.ID, where)
		default:
			_, _ = fmt.Fprintf(out, "UI: %s in %s drew %s\n", part.ID, where, part.Drawn)
		}
	}
	for _, action := range result.Actions {
		if action.Step == "" {
			_, _ = fmt.Fprintf(out, "Action: %s %s\n", action.Name, action.Input)
			continue
		}
		line := "Step " + strconv.Quote(action.Step) + ": " + action.Name
		if len(action.Input) > 0 {
			line += " " + string(action.Input)
		}
		if len(action.Result) > 0 && string(action.Result) != "null" {
			line += " -> " + string(action.Result)
		}
		_, _ = fmt.Fprintln(out, line)
	}
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for key := range result.Saved {
			if !yield(key) {
				return
			}
		}
	}) {
		value, _ := json.Marshal(result.Saved[key])
		_, _ = fmt.Fprintf(out, "Saved: %s = %s\n", key, value)
	}
	if result.Log != "" {
		_, _ = fmt.Fprintf(out, "Log:\n%s\n", strings.TrimRight(result.Log, "\n"))
	}
	if result.Error == "" {
		_, _ = fmt.Fprintln(out, "The plugin finished without errors.")
	}
}

// standInApp answers a plugin under test in place of the daemon.
type standInApp struct {
	mu      sync.Mutex
	uses    domain.PluginUses
	actions []pluginTestAction
	saved   map[string]json.RawMessage
	results map[string]json.RawMessage
	parts   []domain.PluginUIPart
	drawn   []pluginTestPart
	log     strings.Builder
}

func (a *standInApp) Write(data []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.log.Write(data)
}

func (a *standInApp) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "action":
		var call pluginhost.ActionCall
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, err
		}
		return a.act("", call.Name, call.Input)
	case "step", "step.begin", "step.end":
		call, err := pluginhost.ReadStep(params)
		if err != nil {
			return nil, err
		}
		result, given := a.results[call.Name]
		switch {
		case method == "step":
			return a.act(call.Name, call.Action, call.Input)
		case method == "step.end":
			a.add(pluginTestAction{Step: call.Name, Name: pluginhost.StepCustom, Result: call.Result})
			return nil, nil
		case given:
			a.add(pluginTestAction{Step: call.Name, Name: pluginhost.StepCustom, Result: result})
		}
		return pluginhost.StepBegun{Done: given, Result: result}, nil
	case "read":
		var call pluginhost.ReadCall
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, err
		}
		return pluginhost.SampleRead(call)
	case "ui.parts":
		parts, err := pluginhost.ReadParts(a.uses, params)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.parts = parts
		return nil, nil
	case "ui.changed":
		return nil, nil
	default:
		return pluginhost.HandleStorage(ctx, a, method, params)
	}
}

func (a *standInApp) add(action pluginTestAction) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, action)
}

func (a *standInApp) act(step, name string, input json.RawMessage) (any, error) {
	if err := pluginhost.Allowed(a.uses, name); err != nil {
		return nil, err
	}
	spec, _ := pluginhost.Action(name)
	if spec.Validate != nil {
		if err := spec.Validate(input); err != nil {
			return nil, err
		}
	}
	result, given := a.results[step]
	if !given {
		sample := spec.Sample
		if name == pluginhost.ActionAsk {
			in, err := pluginhost.ReadAsk(input)
			if err != nil {
				return nil, err
			}
			sample = in.Options[0]
		}
		var err error
		if result, err = json.Marshal(sample); err != nil {
			return nil, err
		}
	}
	action := pluginTestAction{Step: step, Name: name, Input: input}
	if step != "" {
		action.Result = result
	}
	a.add(action)
	return result, nil
}

// Get, Set, Delete and Keys keep the plugin's saved data for one test.
func (a *standInApp) Get(_ context.Context, key string) (json.RawMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saved[key], nil
}

func (a *standInApp) Set(_ context.Context, key string, value json.RawMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.saved[key] = value
	return nil
}

func (a *standInApp) Delete(_ context.Context, key string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.saved, key)
	return nil
}

func (a *standInApp) Keys(context.Context) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	keys := make([]string, 0, len(a.saved))
	for key := range a.saved {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys, nil
}

func testPlugin(ctx context.Context, runtime pluginRuntimeDTO, dir string, manifest pluginhost.Manifest, events, data []string, results map[string]json.RawMessage) (pluginTestResult, error) {
	app := &standInApp{uses: manifest.Uses, saved: map[string]json.RawMessage{}, results: results}
	sent, err := sendTestEvents(ctx, app, runtime, dir, manifest, events, data)
	app.mu.Lock()
	defer app.mu.Unlock()
	result := pluginTestResult{Events: sent, UI: append([]pluginTestPart{}, app.drawn...), Actions: append([]pluginTestAction{}, app.actions...), Saved: map[string]any{}, Log: app.log.String()}
	for key, value := range app.saved {
		result.Saved[key] = value
	}
	return result, err
}

func sendTestEvents(ctx context.Context, app *standInApp, runtime pluginRuntimeDTO, dir string, manifest pluginhost.Manifest, events, data []string) ([]string, error) {
	sent := []string{}
	process, err := pluginhost.Start(ctx, pluginhost.Config{
		Node: runtime.Node, HostDir: runtime.HostDir, Dir: dir, Manifest: manifest, Uses: manifest.Uses, Handle: app.handle, Log: app,
	})
	if err != nil {
		return sent, err
	}
	defer process.Stop()
	for _, name := range events {
		spec, ok := pluginhost.Event(name)
		if !ok || !slices.Contains(manifest.Uses.Events, name) {
			return sent, fmt.Errorf("%q is not in uses.events in plugin.json", name)
		}
		samples := []any{spec.Sample}
		if len(data) > 0 {
			samples = nil
			for _, value := range data {
				samples = append(samples, json.RawMessage(value))
			}
		}
		for _, sample := range samples {
			sent = append(sent, name)
			var outcome pluginhost.EventOutcome
			if err := process.Call(ctx, "event", pluginhost.EventCall{Name: name, Event: sample, Workflow: "test"}, &outcome); err != nil {
				return sent, err
			}
			if !outcome.OK {
				_, _ = fmt.Fprintln(app, outcome.Stack)
				message := outcome.Message
				if outcome.Step != "" {
					message = outcome.Step + ": " + message
				}
				return sent, errors.New(message)
			}
		}
	}
	return sent, app.draw(ctx, process)
}

// draw draws each part of the plugin once, at its sample spot.
func (a *standInApp) draw(ctx context.Context, process *pluginhost.Process) error {
	a.mu.Lock()
	parts := a.parts
	a.mu.Unlock()
	requests := make([]pluginhost.UIRequest, len(parts))
	for i, part := range parts {
		requests[i] = pluginhost.UIRequest{Part: part.ID, Context: pluginhost.SampleContext(part)}
	}
	var out pluginhost.UIResults
	if err := process.Call(ctx, "ui.render", map[string]any{"requests": requests}, &out); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	failed := 0
	for i, result := range out.Results {
		a.drawn = append(a.drawn, pluginTestPart{PluginUIPart: parts[i], Context: requests[i].Context, Drawn: result.Node, Error: result.Error})
		if result.Error != "" {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d parts could not be drawn", failed, len(parts))
	}
	return nil
}
