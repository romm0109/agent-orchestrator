package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type showAppsRequest struct {
	Sessions []string `json:"sessions"`
	KeepAsIs bool     `json:"keepAsIs,omitempty"`
}

type shownAppsDTO struct {
	Apps []previewServerStatusDTO `json:"apps"`
}

func newShowCommand(ctx *commandContext) *cobra.Command {
	var closeApps bool
	cmd := &cobra.Command{
		Use:   "show <session>...",
		Short: "Start the apps of Docker workers and open them beside this chat for the user",
		Long: "Start the services and apps of one or more Docker workers and open them\n" +
			"beside this session's chat, next to each other. The workers are not\n" +
			"interrupted. It waits until every app is ready, and fails with the app's\n" +
			"log when one did not start.\n\n" +
			"Run it when the user asks to see a feature. In a worker's own session, use\n" +
			"`ao preview start` instead.",
		Example: `  ao show shop-2
  ao show shop-2 shop-3
  ao show --close`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if closeApps == (len(args) > 0) {
				return usageError{errors.New("name the workers to show, or use --close")}
			}
			id := strings.TrimSpace(os.Getenv("AO_SESSION_ID"))
			if id == "" {
				return usageError{errors.New("ao show must run inside an Orchestrator-managed session (AO_SESSION_ID is not set)")}
			}
			path := "sessions/" + url.PathEscape(id) + "/shown-apps"
			var shown shownAppsDTO
			if err := ctx.postJSON(cmd.Context(), path, showAppsRequest{Sessions: append([]string{}, args...)}, &shown); err != nil {
				return err
			}
			steps := map[string]string{}
			for anyAppStarting(shown) {
				for _, app := range shown.Apps {
					if app.Step != "" && steps[app.SessionID] != app.Step {
						steps[app.SessionID] = app.Step
						_, _ = fmt.Fprintln(cmd.ErrOrStderr(), app.SessionID+": "+app.Step)
					}
				}
				if err := waitDocker(cmd.Context()); err != nil {
					return err
				}
				if err := ctx.getJSON(cmd.Context(), path, &shown); err != nil {
					return err
				}
			}
			if ctx.json {
				if err := writeJSON(cmd.OutOrStdout(), shown); err != nil {
					return err
				}
			}
			var failed []string
			for _, app := range shown.Apps {
				if app.State != "ready" {
					failed = append(failed, app.SessionID)
				}
				if ctx.json {
					continue
				}
				if _, err := fmt.Fprint(cmd.OutOrStdout(), app.SessionID, " "); err != nil {
					return err
				}
				if err := writePreviewServerStatus(cmd.OutOrStdout(), app, false); err != nil {
					return err
				}
			}
			if len(failed) > 0 {
				return fmt.Errorf("the app of %s did not start. The user sees that beside the chat: say in plain words what is wrong, and have the worker fix it", strings.Join(failed, " and "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&closeApps, "close", false, "Close the apps shown beside this chat; they go on running")
	markJSON(cmd)
	return cmd
}

func anyAppStarting(shown shownAppsDTO) bool {
	for _, app := range shown.Apps {
		if app.State == "starting" {
			return true
		}
	}
	return false
}
