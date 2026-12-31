package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

type missionWorkerDTO struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	State     string `json:"state"`
}

type missionDTO struct {
	ID        string             `json:"id"`
	Title     string             `json:"title"`
	Details   string             `json:"details,omitempty"`
	Assignee  string             `json:"assignee"`
	CreatedBy string             `json:"createdBy"`
	Reason    string             `json:"reason,omitempty"`
	State     string             `json:"state"`
	Progress  string             `json:"progress,omitempty"`
	Workers   []missionWorkerDTO `json:"workers"`
	CreatedAt time.Time          `json:"createdAt"`
	DoneAt    time.Time          `json:"doneAt,omitzero"`
}

type missionsDTO struct {
	Missions []missionDTO `json:"missions"`
}

type addMissionDTO struct {
	Title    string `json:"title"`
	Details  string `json:"details,omitempty"`
	Assignee string `json:"assignee,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type missionBase func(context.Context) (string, error)

func newMissionCommand(ctx *commandContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mission",
		Short: "See the user's missions and suggest new ones",
		Long: `Missions are the work planned for a project, on the Missions board in the desktop
app. An orchestrator suggests missions there. The user adds the ones they want
and starts them; a suggestion never starts work by itself.`,
	}
	var project string
	cmd.PersistentFlags().StringVarP(&project, "project", "p", "", "Project id (default: this session's project)")
	base := func(c context.Context) (string, error) {
		details, err := ctx.resolveSpawnProject(c, project)
		if err != nil {
			return "", err
		}
		return "projects/" + url.PathEscape(details.ID) + "/missions", nil
	}
	cmd.AddCommand(newMissionListCommand(ctx, base), newMissionSuggestCommand(ctx, base), newMissionLinkCommand(ctx, base))
	return cmd
}

func newMissionListCommand(ctx *commandContext, base missionBase) *cobra.Command {
	var all bool
	cmd := markJSON(&cobra.Command{
		Use: "ls", Aliases: []string{"list"}, Short: "List the missions, who does each and how far it is", Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := base(cmd.Context())
			if err != nil {
				return err
			}
			if all {
				path += "?dismissed=true"
			}
			var list missionsDTO
			if err := ctx.getJSON(cmd.Context(), path, &list); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			return writeMissions(cmd.OutOrStdout(), list.Missions)
		},
	})
	cmd.Flags().BoolVar(&all, "all", false, "Also list the missions the user dismissed")
	return cmd
}

func writeMissions(out io.Writer, missions []missionDTO) error {
	if len(missions) == 0 {
		_, err := fmt.Fprintln(out, `No missions yet. Suggest one with ao mission suggest "<title>" --reason "<why>"`)
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "ID\tSTATE\tFOR\tWORKERS\tTITLE")
	for _, m := range missions {
		state := m.State
		if m.Progress != "" {
			state += " (" + strings.ReplaceAll(m.Progress, "_", " ") + ")"
		}
		workers := make([]string, 0, len(m.Workers))
		for _, worker := range m.Workers {
			workers = append(workers, worker.SessionID)
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", m.ID, strings.ReplaceAll(state, "in_progress", "in progress"), m.Assignee, strings.Join(workers, ","), m.Title)
	}
	return table.Flush()
}

func newMissionSuggestCommand(ctx *commandContext, base missionBase) *cobra.Command {
	in := addMissionDTO{}
	cmd := markJSON(&cobra.Command{
		Use: "suggest <title>", Short: "Suggest a mission; it waits until the user adds it", Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Title = args[0]
			if in.Assignee != "agents" && in.Assignee != "me" {
				return usageError{errors.New(`--for must be "agents" (workers do it) or "me" (the user does it)`)}
			}
			path, err := base(cmd.Context())
			if err != nil {
				return err
			}
			var m missionDTO
			if err := ctx.postJSON(cmd.Context(), path, in, &m); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), m)
			}
			text := "Suggested %q (%s). It waits on the Missions board until the user adds it.\n"
			if m.State != "suggested" {
				text = "Added %q (%s) to To do.\n"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), text, m.Title, m.ID)
			return err
		},
	})
	cmd.Flags().StringVar(&in.Details, "details", "", "What a worker needs to know to do it")
	cmd.Flags().StringVar(&in.Reason, "reason", "", "Why it is worth doing, in one short sentence for the user")
	cmd.Flags().StringVar(&in.Assignee, "for", "agents", `Who does it: "agents", or "me" for the user`)
	return cmd
}

func newMissionLinkCommand(ctx *commandContext, base missionBase) *cobra.Command {
	return markJSON(&cobra.Command{
		Use: "link <mission-id> <session-id>", Short: "Show another worker on a mission the user already started", Args: exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := base(cmd.Context())
			if err != nil {
				return err
			}
			var m missionDTO
			if err := ctx.postJSON(cmd.Context(), path+"/"+url.PathEscape(args[0])+"/workers", map[string]string{"sessionId": args[1]}, &m); err != nil {
				return err
			}
			if ctx.json {
				return writeJSON(cmd.OutOrStdout(), m)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s now works on %q.\n", args[1], m.Title)
			return err
		},
	})
}
