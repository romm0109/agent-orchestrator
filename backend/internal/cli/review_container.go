package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// envDockerReview names the container of a Docker mode reviewer.
const envDockerReview = "AO_DOCKER_REVIEW"

// newReviewGHCommand stands in for gh in a reviewer's container, which has no
// GitHub login: it hands the reviewer's one gh command to Orchestrator.
func newReviewGHCommand(ctx *commandContext) *cobra.Command {
	return &cobra.Command{
		Use: "gh", Short: "Post a review from a reviewer's container", Hidden: true, DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--" })
			endpoint, ok := reviewPostEndpoint(args)
			if !ok {
				return errors.New("this container has no GitHub login. gh only posts your review here: gh api --method POST repos/<owner>/<repo>/pulls/<number>/reviews --input - --jq '.id'")
			}
			worker := strings.TrimSpace(os.Getenv("AO_REVIEW_WORKER_SESSION_ID"))
			if worker == "" {
				return usageError{errors.New("only a reviewer posts a review this way")}
			}
			review, err := io.ReadAll(cmd.InOrStdin())
			if err != nil {
				return fmt.Errorf("read the review: %w", err)
			}
			if !json.Valid(review) {
				return errors.New("read the review: expected one valid JSON object on stdin")
			}
			var posted struct {
				GithubReviewID string `json:"githubReviewId"`
			}
			body := map[string]any{"endpoint": endpoint, "review": json.RawMessage(review)}
			if err := ctx.postJSON(cmd.Context(), "sessions/"+url.PathEscape(worker)+"/reviews/post", body, &posted); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), posted.GithubReviewID)
			return err
		},
	}
}

func reviewPostEndpoint(args []string) (string, bool) {
	if len(args) != 8 || !slices.Equal(args[:3], []string{"api", "--method", "POST"}) || !slices.Equal(args[4:], []string{"--input", "-", "--jq", ".id"}) {
		return "", false
	}
	return args[3], reviewEndpoint.MatchString(args[3])
}
