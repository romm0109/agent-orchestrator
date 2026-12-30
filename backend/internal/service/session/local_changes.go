package session

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

type localRepo struct {
	unpublishedRepo
	folder string
	copy   string
}

// CaptureLocalChanges returns a worker's changes per repository as commits that
// also hold its uncommitted files. The commits are on no branch, so nothing
// pushes them. A repository whose files are the same as in previous keeps the
// commit it had there.
func (s *Service) CaptureLocalChanges(ctx context.Context, id domain.SessionID, previous []domain.LocalChange) ([]domain.LocalChange, error) {
	rec, err := s.sessionWorkspaceRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	project, ok, err := s.sessionProject(ctx, rec)
	if err != nil || !ok {
		return nil, err
	}
	prs, err := s.store.ListPRsBySession(ctx, id)
	if err != nil {
		return nil, errors.Errorf("list PRs of %s: %w", id, err)
	}
	repos, err := s.sessionLocalRepos(ctx, rec, project)
	if err != nil {
		return nil, err
	}
	clones, err := s.workerClones(ctx, id)
	if err != nil {
		return nil, err
	}
	defaultBranch := defaultBranchForProject(project, true)
	var changes []domain.LocalChange
	for _, repo := range repos {
		var before domain.LocalChange
		if i := slices.IndexFunc(previous, func(c domain.LocalChange) bool { return c.Repo == repo.name }); i >= 0 {
			before = previous[i]
		}
		change, changed, err := captureLocalRepo(ctx, repo, defaultBranch, before, prs)
		if err != nil {
			return nil, errors.Errorf("capture the changes in %s: %w", repo.root, err)
		}
		if clone, ok := cloneOf(repo, clones); !changed && ok {
			if before.HeadSHA != "" && !rec.Activity.LastActivityAt.After(before.CapturedAt) && gitCommitExists(ctx, repo.root, before.HeadSHA) {
				changes = append(changes, before)
				continue
			}
			repo.root, repo.copy, repo.baseRef = clone.Path, repo.root, ""
			repo.baseSHA = cloneBase(ctx, clone.Path, defaultBranch, rec.CreatedAt)
			if change, changed, err = captureLocalRepo(ctx, repo, defaultBranch, before, prs); err != nil {
				return nil, errors.Errorf("capture the changes in %s: %w", repo.root, err)
			}
		}
		if changed {
			change.SessionID, change.CapturedAt = id, s.now()
			changes = append(changes, change)
		}
	}
	return changes, nil
}

func (s *Service) workerClones(ctx context.Context, id domain.SessionID) ([]domain.LocalClone, error) {
	store, ok := s.store.(localCloneStore)
	if !ok {
		return nil, nil
	}
	clones, err := store.ListSessionLocalClones(ctx)
	return clones[id], err
}

// cloneOf finds the user's own folder of repo that the worker changed. Both
// share one object store, so commits made in one can be read in the other.
func cloneOf(repo localRepo, clones []domain.LocalClone) (domain.LocalClone, bool) {
	common, _, _, _, ok := readGitHead(repo.root)
	if !ok {
		return domain.LocalClone{}, false
	}
	store, err := os.Stat(common)
	if err != nil {
		return domain.LocalClone{}, false
	}
	i := slices.IndexFunc(clones, func(clone domain.LocalClone) bool {
		dir, _, _, _, ok := readGitHead(clone.Path)
		if !ok {
			return false
		}
		info, err := os.Stat(dir)
		return err == nil && os.SameFile(store, info)
	})
	if i < 0 {
		return domain.LocalClone{}, false
	}
	return clones[i], true
}

// cloneBase is what the user's folder had when the worker started, or the newest
// published default branch commit in it when that is later.
func cloneBase(ctx context.Context, root, defaultBranch string, started time.Time) string {
	base, _ := mergeBaseCandidate(ctx, root, "HEAD@{"+started.UTC().Format(time.RFC3339)+"}")
	for _, ref := range workspaceBaseRefCandidates(defaultBranch) {
		if !strings.HasPrefix(ref, "origin/") {
			continue
		}
		if sha, ok := mergeBaseCandidate(ctx, root, ref); ok && (base == "" || gitIsAncestor(ctx, root, base, sha)) {
			return sha
		}
	}
	return base
}

func (s *Service) sessionLocalRepos(ctx context.Context, rec domain.SessionRecord, project domain.ProjectRecord) ([]localRepo, error) {
	repos := []localRepo{{unpublishedRepo: unpublishedRepo{
		name: domain.RootWorkspaceRepoName, root: rec.Metadata.WorkspacePath, baseSHA: rec.Metadata.DiffBaseSHA, baseRef: rec.Metadata.DiffBaseRef,
	}}}
	if project.Kind.WithDefault() == domain.ProjectKindWorkspace {
		rows, err := s.store.ListSessionWorktrees(ctx, rec.ID)
		if err != nil {
			return nil, errors.Errorf("list worktrees of %s: %w", rec.ID, err)
		}
		if len(rows) > 0 {
			repos = localRepos(rec.Metadata.WorkspacePath, rows)
		}
	}
	return repos, nil
}

func localRepos(root string, rows []domain.SessionWorktreeRecord) []localRepo {
	prefixes := workspaceProjectPrefixes(root, rows)
	repos := make([]localRepo, 0, len(rows))
	for _, row := range rows {
		folder, ok := prefixes[row.RepoName]
		if !ok || strings.TrimSpace(row.WorktreePath) == "" {
			continue
		}
		repo := localRepo{folder: folder, unpublishedRepo: unpublishedRepo{name: row.RepoName, root: row.WorktreePath, baseSHA: row.BaseSHA, baseRef: row.BaseRef}}
		if folder == "" {
			repo.exclude = nonEmptyWorkspacePrefixes(prefixes)
		}
		repos = append(repos, repo)
	}
	return repos
}

func captureLocalRepo(ctx context.Context, repo localRepo, defaultBranch string, before domain.LocalChange, prs []domain.PullRequest) (domain.LocalChange, bool, error) {
	head, ok := gitRevision(ctx, repo.root, "HEAD")
	if !ok {
		return domain.LocalChange{}, false, nil
	}
	tree, err := workspaceTree(ctx, repo.root, repo.exclude)
	if err != nil {
		return domain.LocalChange{}, false, err
	}
	headTree, _ := gitRevision(ctx, repo.root, "HEAD^{tree}")
	base := resolveWorkspaceCompare(ctx, repo.root, repo.baseSHA, repo.baseRef, defaultBranch, nil).BaseSHA
	if base == "" {
		base = head
	}
	baseTree, _ := gitRevision(ctx, repo.root, base+"^{tree}")
	committed := tree == headTree
	merged := slices.ContainsFunc(prs, func(pr domain.PullRequest) bool {
		return pr.Merged && (pr.HeadSHA == head || gitIsAncestor(ctx, repo.root, head, pr.HeadSHA))
	})
	if tree == baseTree || (committed && merged) {
		return domain.LocalChange{}, false, nil
	}
	branch, _ := gitWorkspaceOutput(ctx, repo.root, "branch", "--show-current")
	change := domain.LocalChange{
		Repo: repo.name, Folder: repo.folder, HeadSHA: head, TreeSHA: tree, BaseSHA: base,
		CommitSHA: head, Committed: committed, Branch: strings.TrimSpace(branch),
	}
	switch {
	case before.TreeSHA == tree && gitCommitExists(ctx, repo.root, before.HeadSHA):
		change.HeadSHA = before.HeadSHA
		return change, true, nil
	case !committed:
		sha, err := gitWorkspaceOutputEnv(ctx, repo.root, []string{
			"GIT_AUTHOR_NAME=PullCrew", "GIT_AUTHOR_EMAIL=local@pullcrew.invalid", "GIT_COMMITTER_NAME=PullCrew", "GIT_COMMITTER_EMAIL=local@pullcrew.invalid",
		}, "commit-tree", tree, "-p", head, "-m", "Changes on this computer, for a PullCrew review")
		if err != nil {
			return domain.LocalChange{}, false, err
		}
		change.HeadSHA = strings.TrimSpace(sha)
	}
	// A per-worktree ref keeps the commit from garbage collection and is never pushed.
	_, err = gitWorkspaceOutput(ctx, cmp.Or(repo.copy, repo.root), "update-ref", "refs/worktree/pullcrew/"+change.HeadSHA, change.HeadSHA)
	return change, err == nil, err
}

// workspaceTree writes root's files, uncommitted ones included, as a git tree
// without touching its index.
func workspaceTree(ctx context.Context, root string, exclude []string) (string, error) {
	dir, err := os.MkdirTemp("", "pullcrew-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	index, err := gitWorkspaceOutput(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	scratch := filepath.Join(dir, "index")
	current, err := os.ReadFile(strings.TrimSpace(index))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil {
		if err := os.WriteFile(scratch, current, 0o600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + scratch}
	add := []string{"add", "-A", "--ignore-errors", "--", "."}
	for _, folder := range exclude {
		// git add refuses a pathspec that names an ignored folder, even to leave it out.
		if _, err := gitWorkspaceOutput(ctx, root, "check-ignore", "-q", "--", folder); err != nil {
			add = append(add, ":(exclude,top,literal)"+folder)
		}
	}
	cmd := workspaceGitCommand(ctx, root, add...)
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", errors.Errorf("read the files in %s: %w: %s", root, err, strings.TrimSpace(string(out)))
		}
		slog.Default().WarnContext(ctx, "local reviews: left out files that can't be read", "root", root, "output", strings.TrimSpace(string(out)))
	}
	tree, err := gitWorkspaceOutputEnv(ctx, root, env, "write-tree")
	return strings.TrimSpace(tree), err
}

// localRepoRoot is the worktree of one of a session's repositories.
func (s *Service) localRepoRoot(ctx context.Context, id domain.SessionID, name string) (string, error) {
	rec, err := s.sessionWorkspaceRecord(ctx, id)
	if err != nil {
		return "", err
	}
	project, _, err := s.sessionProject(ctx, rec)
	if err != nil {
		return "", err
	}
	repos, err := s.sessionLocalRepos(ctx, rec, project)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(repos, func(repo localRepo) bool { return repo.name == name })
	if i < 0 {
		return "", apierr.NotFound("WORKSPACE_REPOSITORY_NOT_FOUND", "This task has no such repository")
	}
	return repos[i].root, nil
}

// resolveLocalView ranges one repository's captured changes. Both ends must be
// named: they are commits on no branch.
func (s *Service) resolveLocalView(ctx context.Context, id domain.SessionID, v WorkspaceView) (resolvedWorkspaceView, error) {
	owner, repo, ok := domain.ParseLocalReviewURL(v.SourceURL)
	if !ok || owner != id || !fullCommitSHA.MatchString(v.ExpectedTipSHA) || !fullCommitSHA.MatchString(v.ExpectedBaseSHA) {
		return resolvedWorkspaceView{}, apierr.Invalid("INVALID_WORKSPACE_VIEW", "Local changes need their session, tip and base", nil)
	}
	root, err := s.localRepoRoot(ctx, id, repo)
	if err != nil {
		return resolvedWorkspaceView{}, err
	}
	if !gitCommitExists(ctx, root, v.ExpectedTipSHA) || !gitCommitExists(ctx, root, v.ExpectedBaseSHA) {
		return resolvedWorkspaceView{}, apierr.NotFound("WORKSPACE_COMMIT_NOT_FOUND", "These changes are not on this computer any more")
	}
	return resolvedWorkspaceView{
		WorkspaceViewInfo: WorkspaceViewInfo{Kind: WorkspaceViewLocal, Name: repo, TipSHA: v.ExpectedTipSHA, BaseSHA: v.ExpectedBaseSHA, RangeMode: WorkspaceRangeSinceBase},
		root:              root,
		rangeBefore:       v.ExpectedBaseSHA,
		logArgs:           []string{v.ExpectedBaseSHA + ".." + v.ExpectedTipSHA},
		maxCommits:        maxCommitLogCommits,
	}, nil
}

var diffHunkHeader = regexp.MustCompile(`(?m)^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// FollowLocalLines returns where each line of a file in one captured commit is
// in another. A rewritten line maps to what replaced it, a deleted one to the
// line after it.
func (s *Service) FollowLocalLines(ctx context.Context, id domain.SessionID, repo, from, to, path string) (func(int) int, error) {
	root, err := s.localRepoRoot(ctx, id, repo)
	if err != nil {
		return nil, err
	}
	diff, err := gitWorkspaceOutput(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--unified=0", from, to, "--", ":(literal)"+path)
	if err != nil {
		return nil, err
	}
	return followLines(diff), nil
}

func followLines(diff string) func(int) int {
	matches := diffHunkHeader.FindAllStringSubmatch(diff, -1)
	hunks := make([][4]int, 0, len(matches))
	for _, match := range matches {
		hunk := [4]int{1, 1, 1, 1}
		for i := range hunk {
			if match[i+1] != "" {
				hunk[i], _ = strconv.Atoi(match[i+1])
			}
		}
		hunks = append(hunks, hunk)
	}
	return func(line int) int {
		shift := 0
		for _, hunk := range hunks {
			start, count, newStart, newCount := hunk[0], hunk[1], hunk[2], hunk[3]
			if count == 0 {
				start++
			}
			switch {
			case line < start:
				return line + shift
			case line < start+count && newCount == 0:
				return newStart + 1
			case line < start+count:
				return newStart + min(line-start, newCount-1)
			}
			shift += newCount - count
		}
		return line + shift
	}
}
