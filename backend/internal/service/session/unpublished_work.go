package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

type unpublishedRepo struct {
	name, root, baseSHA, baseRef string
	exclude                      []string
}

// UnpublishedWork returns the session's repositories that have changes and a
// GitHub or GitLab remote, but no pull request. A pull request that was merged
// or closed still covers the commits it had.
func (s *Service) UnpublishedWork(ctx context.Context, id domain.SessionID) (domain.UnpublishedWork, error) {
	rec, err := s.sessionWorkspaceRecord(ctx, id)
	if err != nil {
		return domain.UnpublishedWork{}, err
	}
	project, ok, err := s.sessionProject(ctx, rec)
	if err != nil || !ok || project.Kind.WithDefault() == domain.ProjectKindScratch {
		return domain.UnpublishedWork{}, err
	}
	prs, err := s.store.ListPRsBySession(ctx, id)
	if err != nil {
		return domain.UnpublishedWork{}, errors.Errorf("list PRs of %s: %w", id, err)
	}
	defaultBranch := defaultBranchForProject(project, true)
	repos := []unpublishedRepo{{root: rec.Metadata.WorkspacePath, baseSHA: rec.Metadata.DiffBaseSHA, baseRef: rec.Metadata.DiffBaseRef}}
	if project.Kind.WithDefault() == domain.ProjectKindWorkspace {
		rows, err := s.store.ListSessionWorktrees(ctx, id)
		if err != nil {
			return domain.UnpublishedWork{}, errors.Errorf("list worktrees of %s: %w", id, err)
		}
		if len(rows) > 0 {
			repos = workspaceUnpublishedRepos(rec.Metadata.WorkspacePath, rows)
		}
	}
	var renames map[string]string
	if len(repos) > 1 && len(prs) > 0 {
		renames = s.repositoryRenames(ctx)
	}
	var work domain.UnpublishedWork
	changes := sha256.New()
	for _, repo := range repos {
		remotes, _, ok := readRemoteURLs(ctx, repo.root)
		if !ok {
			return domain.UnpublishedWork{}, errors.Errorf("read the remotes of %s", repo.root)
		}
		if !hasHostedRemote(remotes) {
			continue
		}
		own := prs
		if len(repos) > 1 {
			own = slices.DeleteFunc(slices.Clone(prs), func(pr domain.PullRequest) bool { return !anyRemoteMatchesPR(remotes, pr, renames) })
		}
		state, changed, err := unpublishedChanges(ctx, repo, defaultBranch, own)
		if err != nil {
			return domain.UnpublishedWork{}, err
		}
		if changed {
			work.Repos = append(work.Repos, repo.name)
			_, _ = fmt.Fprintf(changes, "%s\x00%s\x00", repo.name, state)
		}
	}
	if len(work.Repos) > 0 {
		work.Changes = hex.EncodeToString(changes.Sum(nil))
	}
	return work, nil
}

func workspaceUnpublishedRepos(root string, rows []domain.SessionWorktreeRecord) []unpublishedRepo {
	prefixes := workspaceProjectPrefixes(root, rows)
	repos := make([]unpublishedRepo, 0, len(rows))
	for _, row := range rows {
		prefix, ok := prefixes[row.RepoName]
		if !ok || strings.TrimSpace(row.WorktreePath) == "" {
			continue
		}
		name := row.RepoName
		if name == domain.RootWorkspaceRepoName {
			name = "the workspace root"
		}
		repo := unpublishedRepo{name: name, root: row.WorktreePath, baseSHA: row.BaseSHA, baseRef: row.BaseRef}
		if prefix == "" {
			repo.exclude = nonEmptyWorkspacePrefixes(prefixes)
		}
		repos = append(repos, repo)
	}
	return repos
}

func hasHostedRemote(remotes map[string]string) bool {
	for _, raw := range remotes {
		if _, err := domain.ParseRepositoryIdentity(strings.TrimSpace(raw)); err == nil {
			return true
		}
	}
	return false
}

func anyRemoteMatchesPR(remotes map[string]string, pr domain.PullRequest, renames map[string]string) bool {
	for _, raw := range remotes {
		if remoteURLMatchesPR(raw, pr, renames) {
			return true
		}
	}
	return false
}

// unpublishedChanges reports whether repo has changes prs do not cover, with a text that identifies them.
func unpublishedChanges(ctx context.Context, repo unpublishedRepo, defaultBranch string, prs []domain.PullRequest) (string, bool, error) {
	for i := range prs {
		if !prs[i].Merged && !prs[i].Closed {
			return "", false, nil
		}
	}
	head, ok := gitRevision(ctx, repo.root, "HEAD")
	if !ok {
		return "", false, nil
	}
	uncommitted, err := workspaceUncommittedFiles(ctx, repo.root, "", repo.exclude)
	if err != nil {
		return "", false, err
	}
	changed := len(uncommitted) > 0
	if !changed && !slices.ContainsFunc(prs, func(pr domain.PullRequest) bool {
		return pr.HeadSHA == head || gitIsAncestor(ctx, repo.root, head, pr.HeadSHA)
	}) {
		base := resolveWorkspaceCompare(ctx, repo.root, repo.baseSHA, repo.baseRef, defaultBranch, nil)
		files, err := gitWorkspaceOutput(ctx, repo.root, "diff", "--name-only", base.gitBase(), "HEAD")
		if err != nil {
			return "", false, err
		}
		changed = strings.TrimSpace(files) != ""
	}
	return fmt.Sprintf("%s %+v", head, uncommitted), changed, nil
}

type pullRequestSkipper interface {
	SkipPullRequest(ctx context.Context, id domain.SessionID, at time.Time) error
}

// SkipPullRequest stops the reminders to open a pull request for a session.
func (s *Service) SkipPullRequest(ctx context.Context, id domain.SessionID) error {
	if _, ok, err := s.store.GetSession(ctx, id); err != nil {
		return errors.Errorf("get %s: %w", id, err)
	} else if !ok {
		return apierr.NotFound("SESSION_NOT_FOUND", "Unknown session")
	}
	store, ok := s.store.(pullRequestSkipper)
	if !ok {
		return errors.New("this store keeps no pull request reminders")
	}
	return store.SkipPullRequest(ctx, id, s.now())
}
