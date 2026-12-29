package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

const localPoll = time.Second

type localConfigDTO struct {
	Name           string            `json:"name"`
	Folder         string            `json:"folder"`
	Command        string            `json:"command"`
	Port           int               `json:"port,omitempty"`
	ReadyPath      string            `json:"readyPath,omitempty"`
	ReadySeconds   int               `json:"readySeconds,omitempty"`
	Install        string            `json:"install,omitempty"`
	InstallCommand string            `json:"installCommand,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
}

type localSourceDTO struct {
	Branch        string `json:"branch,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Title         string `json:"title,omitempty"`
	Files         int    `json:"files,omitempty"`
	Database      bool   `json:"database,omitempty"`
	CommittedOnly bool   `json:"committedOnly,omitempty"`
}

func (s localSourceDTO) String() string {
	switch {
	case s.SessionID != "":
		return fmt.Sprintf("%s (task %s)", cmp.Or(s.Title, s.SessionID), s.SessionID)
	case s.Branch != "":
		return s.Branch
	case s.Commit != "":
		return "commit " + s.Commit[:min(len(s.Commit), 10)]
	default:
		return "-"
	}
}

type localProblemDTO struct {
	Code     string   `json:"code"`
	Detail   string   `json:"detail,omitempty"`
	ExitCode int      `json:"exitCode,omitempty"`
	Lines    []string `json:"lines"`
	Later    bool     `json:"later,omitempty"`
}

func (p *localProblemDTO) String() string {
	switch p.Code {
	case "address_taken":
		return "its port is used by another program " + p.Detail
	case "package_missing":
		return "a package is missing: " + p.Detail
	case "file_missing":
		return "a file is missing: " + p.Detail
	case "setting_missing":
		return "a setting is missing: " + p.Detail
	case "command_missing":
		return "a command is missing: " + p.Detail
	case "ended":
		return fmt.Sprintf("it ended with code %d", p.ExitCode)
	case "not_answering":
		return "it runs but does not answer"
	case "install_failed":
		return "installing packages failed for " + p.Detail
	case "switch_failed":
		return "the folder could not switch: " + p.Detail
	default:
		return strings.TrimSpace(strings.ReplaceAll(p.Code, "_", " ") + " " + p.Detail)
	}
}

type localOutsideDTO struct {
	Port        int            `json:"port"`
	Folder      string         `json:"folder,omitempty"`
	Source      localSourceDTO `json:"source"`
	ServiceID   string         `json:"serviceId,omitempty"`
	ServiceName string         `json:"serviceName,omitempty"`
	CanStop     bool           `json:"canStop"`
}

func (o *localOutsideDTO) String() string {
	switch {
	case o.ServiceName != "":
		return "the service " + o.ServiceName
	case o.Folder == "":
		return "a program that can't be named"
	case o.Source == (localSourceDTO{}):
		return "a program in " + o.Folder
	default:
		return fmt.Sprintf("a program in %s, on %s", o.Folder, o.Source)
	}
}

type localServiceDTO struct {
	ID string `json:"id"`
	localConfigDTO
	State     string           `json:"state"`
	Clone     string           `json:"clone"`
	Problem   *localProblemDTO `json:"problem,omitempty"`
	Outside   *localOutsideDTO `json:"outside,omitempty"`
	StartedAt time.Time        `json:"startedAt,omitzero"`
}

type localCloneDTO struct {
	Folder     string          `json:"folder"`
	Git        bool            `json:"git"`
	Now        localSourceDTO  `json:"now"`
	Home       *localSourceDTO `json:"home,omitempty"`
	Newer      bool            `json:"newer,omitempty"`
	Unfinished int             `json:"unfinished,omitempty"`
	PutAside   []struct {
		ID    string         `json:"id"`
		From  localSourceDTO `json:"from"`
		Files int            `json:"files"`
		At    time.Time      `json:"at"`
	} `json:"putAside"`
	Workers []localSourceDTO `json:"workers"`
	Switch  *struct {
		To         *localSourceDTO  `json:"to,omitempty"`
		Problem    *localProblemDTO `json:"problem,omitempty"`
		Running    bool             `json:"running"`
		ServiceIDs []string         `json:"serviceIds"`
	} `json:"switch,omitempty"`
	Error string `json:"error,omitempty"`
}

type localStatusDTO struct {
	Services []localServiceDTO `json:"services"`
	Clones   []localCloneDTO   `json:"clones"`
}

func (s localStatusDTO) clone(folder string) localCloneDTO {
	for _, clone := range s.Clones {
		if clone.Folder == folder {
			return clone
		}
	}
	return localCloneDTO{}
}

func (s localStatusDTO) find(names []string) ([]localServiceDTO, error) {
	if len(names) == 0 {
		return s.Services, nil
	}
	found := make([]localServiceDTO, 0, len(names))
	for _, name := range names {
		i := slices.IndexFunc(s.Services, func(service localServiceDTO) bool {
			return service.ID == name || strings.EqualFold(service.Name, name)
		})
		if i < 0 {
			return nil, usageError{fmt.Errorf("this project has no service %q; ao local ls lists them", name)}
		}
		found = append(found, s.Services[i])
	}
	return found, nil
}

type localNeedDTO struct {
	Kind        string           `json:"kind"`
	Folder      string           `json:"folder"`
	Now         localSourceDTO   `json:"now"`
	Files       []string         `json:"files,omitempty"`
	TotalFiles  int              `json:"totalFiles,omitempty"`
	Workers     []localSourceDTO `json:"workers,omitempty"`
	ServiceName string           `json:"serviceName,omitempty"`
	Outside     *localOutsideDTO `json:"outside,omitempty"`
	Allow       string           `json:"allow,omitempty"`
	Commands    []string         `json:"commands,omitempty"`
}

func (n localNeedDTO) String() string {
	switch n.Kind {
	case "unfinished":
		return fmt.Sprintf("%s has %d unfinished files on %s (%s). To put them aside until that branch comes back, add --put-aside", n.Folder, n.TotalFiles, n.Now, strings.Join(n.Files[:min(len(n.Files), 5)], ", "))
	case "worker":
		names := make([]string, 0, len(n.Workers))
		for _, worker := range n.Workers {
			names = append(names, cmp.Or(worker.Title, worker.SessionID))
		}
		return fmt.Sprintf("%s works directly in %s, so a switch changes its files too. To switch anyway, add --even-if-worker", strings.Join(names, " and "), n.Folder)
	case "allow":
		return fmt.Sprintf("%s is new or changed (%s), so the user must allow it once: they press Start on it in the Services tab", n.ServiceName, strings.Join(n.Commands, "; "))
	default:
		return fmt.Sprintf("the port of %s, %d, is used by %s. To stop that first, add --stop-other", n.ServiceName, n.Outside.Port, n.Outside)
	}
}

type localRunDTO struct {
	Needs     []localNeedDTO `json:"needs"`
	Switched  []string       `json:"switched"`
	Unchanged []string       `json:"unchanged"`
}

func newLocalCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Run the project's services on this computer, from the user's own folders",
		Long: `Each project has a list of services, such as a web app and its API. They run
from the user's own clones. A branch or a worker's task can be put into those
folders, and "ao local run --back" brings the user's own branch back. The desktop
app shows the same services in the Services tab beside the orchestrator chat.`,
	}
	var project string
	cmd.PersistentFlags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	base := func(c context.Context) (string, error) {
		details, err := ctx.resolveSpawnProject(c, project)
		if err != nil {
			return "", err
		}
		return "projects/" + url.PathEscape(details.ID) + "/services", nil
	}
	cmd.AddCommand(
		newLocalListCommand(ctx, base), newLocalAddCommand(ctx, base), newLocalSetCommand(ctx, base), newLocalRemoveCommand(ctx, base),
		newLocalRunCommand(ctx, base), newLocalStopCommand(ctx, base), newLocalCancelCommand(ctx, base), newLocalPutBackCommand(ctx, base),
		newLocalTargetsCommand(ctx, base), newLocalLogsCommand(ctx, base),
	)
	return cmd
}

type localBase func(context.Context) (string, error)

func (c *commandContext) localStatus(ctx context.Context, base localBase) (string, localStatusDTO, error) {
	var status localStatusDTO
	path, err := base(ctx)
	if err == nil {
		err = c.getJSON(ctx, path, &status)
	}
	return path, status, err
}

func newLocalListCommand(ctx *commandContext, base localBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "ls", Aliases: []string{"list", "status"}, Short: "List the services, what each does and what code it runs", Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			return ctx.writeLocal(cmd.OutOrStdout(), status, nil)
		},
	})
}

func (c *commandContext) writeLocal(out io.Writer, status localStatusDTO, ids []string) error {
	if c.json {
		return writeJSON(out, status)
	}
	if len(status.Services) == 0 {
		_, err := fmt.Fprintln(out, "No services yet. Add one with ao local add <name> --folder <path> --command <command> --port <port>")
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "NAME\tSTATE\tADDRESS\tRUNS\tFOLDER")
	var notes []string
	folders := map[string]bool{}
	for _, service := range status.Services {
		if len(ids) > 0 && !slices.Contains(ids, service.ID) {
			continue
		}
		clone := status.clone(service.Clone)
		address := "-"
		if service.Port != 0 {
			address = "localhost:" + strconv.Itoa(service.Port)
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", service.Name, strings.ReplaceAll(service.State, "_", " "), address, clone.Now, service.Folder)
		if service.Problem != nil {
			notes = append(notes, service.Name+": "+service.Problem.String())
			for _, line := range service.Problem.Lines {
				notes = append(notes, "    "+line)
			}
		}
		if service.Outside != nil {
			notes = append(notes, fmt.Sprintf("%s: port %d is used by %s, which was not started here", service.Name, service.Outside.Port, service.Outside))
		}
		if !folders[clone.Folder] {
			folders[clone.Folder] = true
			notes = append(notes, localCloneNotes(clone)...)
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(out, note); err != nil {
			return err
		}
	}
	return nil
}

func localCloneNotes(clone localCloneDTO) []string {
	var notes []string
	add := func(format string, args ...any) {
		notes = append(notes, clone.Folder+": "+fmt.Sprintf(format, args...))
	}
	if clone.Home != nil {
		add("the user's own branch is %s", clone.Home)
	}
	if clone.Newer {
		add("the worker has newer code; ao local run --update takes it")
	}
	if clone.Now.Database {
		add("this task changes the database, and the service uses the user's own one")
	}
	if clone.Now.CommittedOnly {
		add("only the worker's committed code could be copied")
	}
	for _, aside := range clone.PutAside {
		add("%d unfinished files from %s are put aside (%s)", aside.Files, aside.From, aside.ID[:min(len(aside.ID), 10)])
	}
	if clone.Error != "" {
		add("%s", clone.Error)
	}
	if clone.Switch != nil && clone.Switch.Problem != nil {
		add("%s", clone.Switch.Problem)
		for _, line := range clone.Switch.Problem.Lines {
			notes = append(notes, "    "+line)
		}
	}
	return notes
}

func localConfigFlags(cmd *cobra.Command, cfg *localConfigDTO, env *[]string) {
	flags := cmd.Flags()
	flags.StringVar(&cfg.Folder, "folder", "", "The user's own folder where the command runs")
	flags.StringVar(&cfg.Command, "command", "", "Command that starts the service and keeps running")
	flags.IntVar(&cfg.Port, "port", 0, "Port it answers on (0: none)")
	flags.StringVar(&cfg.ReadyPath, "ready-path", "", "Path that must answer before it counts as running (default: only the port)")
	flags.IntVar(&cfg.ReadySeconds, "ready-seconds", 0, "How long to wait for the first answer (default 60)")
	flags.StringVar(&cfg.Install, "install", "", "When to install packages: changed (default), never or always")
	flags.StringVar(&cfg.InstallCommand, "install-command", "", "Install command (default: picked from the lockfile)")
	flags.StringArrayVar(env, "env", nil, "Setting for this service only, as NAME=value; NAME= removes it on set (repeatable)")
}

func (cfg *localConfigDTO) apply(cmd *cobra.Command, from localConfigDTO, env []string) error {
	changed := cmd.Flags().Changed
	for _, field := range []struct {
		flag     string
		to, from *string
	}{
		{"folder", &cfg.Folder, &from.Folder}, {"command", &cfg.Command, &from.Command}, {"ready-path", &cfg.ReadyPath, &from.ReadyPath},
		{"install", &cfg.Install, &from.Install}, {"install-command", &cfg.InstallCommand, &from.InstallCommand},
	} {
		if changed(field.flag) {
			*field.to = *field.from
		}
	}
	if changed("port") {
		cfg.Port = from.Port
	}
	if changed("ready-seconds") {
		cfg.ReadySeconds = from.ReadySeconds
	}
	if changed("folder") {
		folder, err := filepath.Abs(cfg.Folder)
		if err != nil {
			return err
		}
		cfg.Folder = folder
	}
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			return usageError{fmt.Errorf("--env %q must be NAME=value", entry)}
		}
		if cfg.Env == nil {
			cfg.Env = map[string]string{}
		}
		if cfg.Env[name] = value; value == "" {
			delete(cfg.Env, name)
		}
	}
	return nil
}

func newLocalAddCommand(ctx *commandContext, base localBase) *cobra.Command {
	var flags localConfigDTO
	var env []string
	cmd := markJSON(&cobra.Command{
		Use: "add <name>", Short: "Add a service; it does not start yet", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := localConfigDTO{Name: args[0]}
			if err := cfg.apply(cmd, flags, env); err != nil {
				return err
			}
			if cfg.Folder == "" || cfg.Command == "" {
				return usageError{errors.New("--folder and --command are required")}
			}
			path, err := base(cmd.Context())
			if err != nil {
				return err
			}
			var service localServiceDTO
			if err := ctx.postJSON(cmd.Context(), path, cfg, &service); err != nil {
				return err
			}
			return ctx.sayLocal(cmd.OutOrStdout(), service, fmt.Sprintf("Added %s. Start it with ao local run %q", service.Name, service.Name))
		},
	})
	localConfigFlags(cmd, &flags, &env)
	return cmd
}

func (c *commandContext) sayLocal(out io.Writer, value any, text string) error {
	if c.json {
		return writeJSON(out, value)
	}
	_, err := fmt.Fprintln(out, text)
	return err
}

func newLocalSetCommand(ctx *commandContext, base localBase) *cobra.Command {
	var flags localConfigDTO
	var env []string
	var name string
	cmd := markJSON(&cobra.Command{
		Use: "set <service>", Short: "Change how a service runs; restart it to use the change", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			found, err := status.find(args)
			if err != nil {
				return err
			}
			cfg := found[0].localConfigDTO
			if cmd.Flags().Changed("name") {
				cfg.Name = name
			}
			if err := cfg.apply(cmd, flags, env); err != nil {
				return err
			}
			var service localServiceDTO
			if err := ctx.putJSON(cmd.Context(), path+"/"+url.PathEscape(found[0].ID), cfg, &service); err != nil {
				return err
			}
			return ctx.sayLocal(cmd.OutOrStdout(), service, fmt.Sprintf("Saved %s. If it runs, restart it with ao local run %q --restart", service.Name, service.Name))
		},
	})
	localConfigFlags(cmd, &flags, &env)
	cmd.Flags().StringVar(&name, "name", "", "New name")
	return cmd
}

func newLocalRemoveCommand(ctx *commandContext, base localBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "rm <service>", Aliases: []string{"remove"}, Short: "Stop a service and take it off the list; its folder stays", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			found, err := status.find(args)
			if err != nil {
				return err
			}
			if err := ctx.deleteJSON(cmd.Context(), path+"/"+url.PathEscape(found[0].ID), nil); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"id": found[0].ID, "removed": true})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Removed %s\n", found[0].Name)
			return err
		},
	})
}

func newLocalRunCommand(ctx *commandContext, base localBase) *cobra.Command {
	var body struct {
		ServiceIDs   []string `json:"serviceIds,omitempty"`
		Target       string   `json:"target,omitempty"`
		Branch       string   `json:"branch,omitempty"`
		SessionID    string   `json:"sessionId,omitempty"`
		Restart      bool     `json:"restart,omitempty"`
		PutAside     bool     `json:"putAside,omitempty"`
		StopOther    bool     `json:"stopOther,omitempty"`
		EvenIfWorker bool     `json:"evenIfWorker,omitempty"`
	}
	var back, update, noWait bool
	cmd := markJSON(&cobra.Command{
		Use: "run [service...]", Aliases: []string{"start"}, Short: "Start services, after switching their folders to a task or branch when asked",
		Long: `Without names it means every service. With --task or --branch, only folders in
which the task changed something, or that have the branch, switch. The rest keep
what they hold. Services in one folder switch and restart together.

It exits 3, and changes nothing, when the user must decide first. Ask them, then
run it again with the flag it names.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			chosen := 0
			for target, on := range map[string]bool{"task": body.SessionID != "", "branch": body.Branch != "", "home": back, "update": update} {
				if on {
					body.Target = target
					chosen++
				}
			}
			if chosen > 1 {
				return usageError{errors.New("use only one of --task, --branch, --back and --update")}
			}
			path, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			found, err := status.find(args)
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(found))
			for _, service := range found {
				ids = append(ids, service.ID)
			}
			if len(args) > 0 {
				body.ServiceIDs = ids
			}
			var result localRunDTO
			if err := ctx.postJSON(cmd.Context(), path+"/run", body, &result); err != nil {
				return err
			}
			if len(result.Needs) > 0 {
				questions := make([]string, 0, len(result.Needs))
				for _, need := range result.Needs {
					questions = append(questions, need.String())
				}
				return exitError{code: exitNeedsInput, err: fmt.Errorf("nothing changed. Ask the user first: %s", strings.Join(questions, "; "))}
			}
			if !noWait {
				if status, err = ctx.awaitLocal(cmd.Context(), path, ids); err != nil {
					return err
				}
			} else if err := ctx.getJSON(cmd.Context(), path, &status); err != nil {
				return err
			}
			if err := ctx.writeLocal(cmd.OutOrStdout(), status, ids); err != nil {
				return err
			}
			for _, service := range status.Services {
				if slices.Contains(ids, service.ID) && (service.State == "failed" || service.State == "not_answering" || localFailed(status.clone(service.Clone))) {
					return exitError{code: 1, err: fmt.Errorf("%s did not start; ao local logs %q shows its output", service.Name, service.Name)}
				}
			}
			return nil
		},
	})
	flags := cmd.Flags()
	flags.StringVar(&body.SessionID, "task", "", "Run this worker's code, finished or not (session id)")
	flags.StringVar(&body.Branch, "branch", "", "Run this branch")
	flags.BoolVar(&back, "back", false, "Go back to the user's own branch")
	flags.BoolVar(&update, "update", false, "Take the worker's newest code")
	flags.BoolVar(&body.Restart, "restart", false, "Also restart services that already run")
	flags.BoolVar(&body.PutAside, "put-aside", false, "Put the user's unfinished files aside; only after they agreed")
	flags.BoolVar(&body.StopOther, "stop-other", false, "Stop what uses a service's port; only after the user agreed")
	flags.BoolVar(&body.EvenIfWorker, "even-if-worker", false, "Switch a folder a worker works in; only after the user agreed")
	flags.BoolVar(&noWait, "no-wait", false, "Don't wait until the services answer")
	return cmd
}

func localFailed(clone localCloneDTO) bool {
	return clone.Switch != nil && !clone.Switch.Running && clone.Switch.Problem != nil
}

func (c *commandContext) awaitLocal(ctx context.Context, path string, ids []string) (localStatusDTO, error) {
	for {
		var status localStatusDTO
		if err := c.getJSON(ctx, path, &status); err != nil {
			return status, err
		}
		if !slices.ContainsFunc(status.Services, func(service localServiceDTO) bool {
			return slices.Contains(ids, service.ID) && service.State == "starting"
		}) {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(localPoll):
		}
	}
}

func (c *commandContext) changeLocal(cmd *cobra.Command, base localBase, action string, names []string, extra map[string]any) error {
	path, status, err := c.localStatus(cmd.Context(), base)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if len(names) > 0 {
		found, err := status.find(names)
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(found))
		for _, service := range found {
			ids = append(ids, service.ID)
		}
		body["serviceIds"] = ids
	}
	for key, value := range extra {
		body[key] = value
	}
	if err := c.doJSON(cmd.Context(), http.MethodPost, path+"/"+action, body, &status); err != nil {
		return err
	}
	return c.writeLocal(cmd.OutOrStdout(), status, nil)
}

func newLocalStopCommand(ctx *commandContext, base localBase) *cobra.Command {
	var outside bool
	cmd := markJSON(&cobra.Command{
		Use: "stop [service...]", Short: "Stop services; without names, all of them",
		RunE: func(cmd *cobra.Command, args []string) error {
			return ctx.changeLocal(cmd, base, "stop", args, map[string]any{"outside": outside})
		},
	})
	cmd.Flags().BoolVar(&outside, "outside", false, "Also stop what uses their ports without being started here; only after the user agreed")
	return cmd
}

func newLocalCancelCommand(ctx *commandContext, base localBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "cancel [service...]", Short: "Cancel a switch or start and go back to what ran before",
		RunE: func(cmd *cobra.Command, args []string) error {
			return ctx.changeLocal(cmd, base, "cancel", args, nil)
		},
	})
}

func newLocalPutBackCommand(ctx *commandContext, base localBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "put-back <id>", Short: "Bring unfinished files that were put aside back into their folder", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			for _, clone := range status.Clones {
				for _, aside := range clone.PutAside {
					if strings.HasPrefix(aside.ID, args[0]) {
						return ctx.changeLocal(cmd, base, "put-back", nil, map[string]any{"id": aside.ID})
					}
				}
			}
			return usageError{fmt.Errorf("no files are put aside as %q; ao local ls lists them", args[0])}
		},
	})
}

func newLocalTargetsCommand(ctx *commandContext, base localBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "targets", Short: "List the workers' tasks and the branches the services can run", Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := base(cmd.Context())
			if err != nil {
				return err
			}
			type target struct {
				localSourceDTO
				Folders []string  `json:"folders"`
				At      time.Time `json:"at"`
				Live    bool      `json:"live,omitempty"`
			}
			var out struct {
				Tasks    []target `json:"tasks"`
				Branches []target `json:"branches"`
			}
			if err := ctx.getJSON(cmd.Context(), path+"/targets", &out); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "RUN WITH\tTITLE\tFOLDERS")
			for _, task := range out.Tasks {
				_, _ = fmt.Fprintf(table, "--task %s\t%s\t%s\n", task.SessionID, task.Title, strings.Join(task.Folders, ", "))
			}
			for _, branch := range out.Branches {
				_, _ = fmt.Fprintf(table, "--branch %s\t\t%s\n", branch.Branch, strings.Join(branch.Folders, ", "))
			}
			return table.Flush()
		},
	})
}

func newLocalLogsCommand(ctx *commandContext, base localBase) *cobra.Command {
	var follow bool
	var tail int
	cmd := markJSON(&cobra.Command{
		Use: "logs <service>", Short: "Show a service's output", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if follow && ctx.json {
				return usageError{errors.New("--follow can't be used with --json")}
			}
			path, status, err := ctx.localStatus(cmd.Context(), base)
			if err != nil {
				return err
			}
			found, err := status.find(args)
			if err != nil {
				return err
			}
			path += "/" + url.PathEscape(found[0].ID) + "/logs"
			after := int64(0)
			for {
				var out struct {
					Lines []struct {
						Seq  int64  `json:"seq"`
						Text string `json:"text"`
					} `json:"lines"`
				}
				if err := ctx.getJSON(cmd.Context(), path+"?after="+strconv.FormatInt(after, 10), &out); err != nil {
					return err
				}
				if after == 0 && tail > 0 && len(out.Lines) > tail {
					out.Lines = out.Lines[len(out.Lines)-tail:]
				}
				if ctx.json {
					return writeJSON(cmd.OutOrStdout(), out)
				}
				for _, line := range out.Lines {
					after = line.Seq
					if _, err := fmt.Fprintln(cmd.OutOrStdout(), line.Text); err != nil {
						return err
					}
				}
				if !follow {
					return nil
				}
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(localPoll):
				}
			}
		},
	})
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Keep showing new lines")
	cmd.Flags().IntVarP(&tail, "tail", "n", 200, "Show only the last lines (0: all)")
	return cmd
}
