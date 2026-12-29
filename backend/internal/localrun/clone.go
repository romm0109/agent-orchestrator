package localrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/filesnapshot"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	taskRefs  = "refs/ao/services/tasks/"
	asideRefs = "refs/ao/services/aside/"
)

// ErrNoBranch means the clone has no branch of that name.
var ErrNoBranch = errors.New("no such branch")

// git runs in a clone without its hooks: a hook such as husky's could install
// packages on every switch.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := aoprocess.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return "", errors.Errorf("git %s: %s", args[0], said)
		}
		return "", errors.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

func zList(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(s string) bool { return s == "" })
}

// Top is the top of the clone that holds folder, or "" when it is in none.
func Top(ctx context.Context, folder string) string {
	out, err := git(ctx, folder, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return filepath.Clean(out)
}

// Checkout is what a clone holds now.
type Checkout struct {
	Branch string
	Head   string
	// Unfinished are the files with changes that are in no commit.
	Unfinished []string
	// Busy names an operation the user has not finished, such as a merge.
	Busy string
}

// Look reads what the clone at top holds.
func Look(ctx context.Context, top string) (Checkout, error) {
	var c Checkout
	head, err := git(ctx, top, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return c, err
	}
	c.Head = head
	c.Branch, _ = git(ctx, top, "symbolic-ref", "-q", "--short", "HEAD")
	if c.Unfinished, err = unfinished(ctx, top); err != nil {
		return c, err
	}
	for _, op := range []struct{ path, name string }{
		{"MERGE_HEAD", "merge"}, {"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"BISECT_LOG", "bisect"},
	} {
		if path, err := gitPath(ctx, top, op.path); err == nil {
			if _, err := os.Lstat(path); err == nil {
				c.Busy = op.name
				break
			}
		}
	}
	return c, nil
}

func gitPath(ctx context.Context, top, name string) (string, error) {
	out, err := git(ctx, top, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(top, out)
	}
	return out, nil
}

func unfinished(ctx context.Context, top string) ([]string, error) {
	out, err := git(ctx, top, "status", "--porcelain", "-z", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}
	var files []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		if len(entries[i]) < 4 {
			continue
		}
		files = append(files, entries[i][3:])
		if entries[i][0] == 'R' || entries[i][0] == 'C' {
			i++
		}
	}
	return files, nil
}

// OnNoBranch reports whether commit would be lost if the clone left it.
func OnNoBranch(ctx context.Context, top, commit string) bool {
	out, err := git(ctx, top, "for-each-ref", "--count=1", "--contains", commit, "--format=%(refname)", "refs/heads", "refs/remotes", "refs/tags")
	return err == nil && out == ""
}

// BranchInfo is a branch a clone can switch to.
type BranchInfo struct {
	Name string
	At   time.Time
}

// Branches lists the clone's own branches and its remote's, newest first.
func Branches(ctx context.Context, top string) ([]BranchInfo, error) {
	out, err := git(ctx, top, "for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(committerdate:unix)", "refs/heads", "refs/remotes/"+remote(ctx, top))
	if err != nil {
		return nil, err
	}
	var branches []BranchInfo
	seen := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		ref, unix, _ := strings.Cut(line, "\x00")
		name, local := strings.CutPrefix(ref, "refs/heads/")
		if !local {
			_, name, _ = strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/")
		}
		if name == "" || name == "HEAD" || seen[name] {
			continue
		}
		seen[name] = true
		at, _ := strconv.ParseInt(unix, 10, 64)
		branches = append(branches, BranchInfo{Name: name, At: time.Unix(at, 0)})
	}
	return branches, nil
}

func remote(ctx context.Context, top string) string {
	out, _ := git(ctx, top, "remote")
	names := strings.Fields(out)
	if len(names) == 0 || slices.Contains(names, "origin") {
		return "origin"
	}
	return names[0]
}

// Move is a checked switch of a clone.
type Move struct {
	To domain.LocalSource
	// attach names the branch to check out; empty checks out the commit alone,
	// because a branch can be checked out in only one folder.
	attach, track string
}

// ToBranch plans a switch to a branch.
func ToBranch(ctx context.Context, top, name string) (Move, error) {
	move := Move{To: domain.LocalSource{Branch: name}}
	if commit, err := git(ctx, top, "rev-parse", "--verify", "--quiet", "refs/heads/"+name+"^{commit}"); err == nil {
		move.To.Commit = commit
		if !checkedOutElsewhere(ctx, top, name) {
			move.attach = name
		}
		return move, nil
	}
	ref := "refs/remotes/" + remote(ctx, top) + "/" + name
	commit, err := git(ctx, top, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return move, errors.Errorf("%w: %s", ErrNoBranch, name)
	}
	move.To.Commit, move.attach, move.track = commit, name, ref
	return move, nil
}

func checkedOutElsewhere(ctx context.Context, top, branch string) bool {
	out, err := git(ctx, top, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	path := ""
	for line := range strings.SplitSeq(out, "\n") {
		if value, ok := strings.CutPrefix(line, "worktree "); ok {
			path = filepath.Clean(value)
		} else if line == "branch refs/heads/"+branch && path != top {
			return true
		}
	}
	return false
}

// ToCommit plans a switch to code the clone already has.
func ToCommit(to domain.LocalSource) Move { return Move{To: to} }

// Worker is where a worker's code is.
type Worker struct {
	SessionID domain.SessionID
	Title     string
	// Path is the worker's folder, empty once it is gone.
	Path   string
	Branch string
	// Base is the commit the worker started from.
	Base string
}

var changesDatabase = regexp.MustCompile(`(?i)(?:^|/)(?:migrations?|migrate|alembic)/|(?:^|/)schema\.(?:prisma|rb|sql)$`)

// ToTask copies a worker's files, finished or not, and plans a switch to them.
// The worker's own folder is only read.
func ToTask(ctx context.Context, top string, worker Worker) (Move, error) {
	to := domain.LocalSource{SessionID: worker.SessionID, Title: worker.Title, Branch: worker.Branch}
	ref := taskRefs + string(worker.SessionID)
	var head string
	var err error
	if worker.Path != "" {
		to.Seen = Seen(ctx, worker.Path)
		err = filesnapshot.Capture(ctx, worker.Path, ref)
		if errors.Is(err, filesnapshot.ErrNestedRepository) || errors.Is(err, filesnapshot.ErrTooLarge) {
			to.CommittedOnly = true
			_, err = git(ctx, worker.Path, "update-ref", ref, "HEAD")
		}
		if err != nil {
			return Move{}, errors.Errorf("copy the worker's files: %w", err)
		}
		if head, err = git(ctx, worker.Path, "rev-parse", "HEAD"); err != nil {
			return Move{}, err
		}
		if commonDir(ctx, worker.Path) != commonDir(ctx, top) {
			if _, err := git(ctx, top, "fetch", "--no-tags", "--no-write-fetch-head", "--quiet", worker.Path, "+"+ref+":"+ref); err != nil {
				return Move{}, err
			}
		}
	} else {
		branch, err := ToBranch(ctx, top, worker.Branch)
		if err != nil {
			return Move{}, err
		}
		head = branch.To.Commit
		if _, err := git(ctx, top, "update-ref", ref, head); err != nil {
			return Move{}, err
		}
	}
	if to.Commit, err = git(ctx, top, "rev-parse", "--verify", ref+"^{commit}"); err != nil {
		return Move{}, err
	}
	changed, err := changedSince(ctx, top, worker.Base, head, to.Commit)
	if err != nil {
		return Move{}, err
	}
	to.Files, to.Database = len(changed), slices.ContainsFunc(changed, changesDatabase.MatchString)
	return Move{To: to}, nil
}

func changedSince(ctx context.Context, top, base, head, commit string) ([]string, error) {
	// A worker that took in the newest main did not change what main changed.
	if main, err := git(ctx, top, "merge-base", "refs/remotes/"+remote(ctx, top)+"/HEAD", head); err == nil {
		if _, err := git(ctx, top, "merge-base", "--is-ancestor", base, main); base == "" || err == nil {
			base = main
		}
	}
	if base == "" {
		base = head
	}
	out, err := git(ctx, top, "diff", "--name-only", "--no-renames", "-z", base, commit)
	return zList(out), err
}

func commonDir(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	return resolved(out)
}

func resolved(path string) string {
	if actual, err := filepath.EvalSymlinks(path); err == nil {
		return actual
	}
	return filepath.Clean(path)
}

// SameRepository reports whether two folders hold the same repository: one is a
// worktree of the other, or both were cloned from the same place.
func SameRepository(ctx context.Context, a, b string) bool {
	if dir := commonDir(ctx, a); dir != "" && dir == commonDir(ctx, b) {
		return true
	}
	from, err := git(ctx, a, "config", "--get", "remote."+remote(ctx, a)+".url")
	if err != nil || from == "" {
		return false
	}
	other, err := git(ctx, b, "config", "--get", "remote."+remote(ctx, b)+".url")
	return err == nil && address(from) == address(other)
}

func address(url string) string {
	url = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(url), "/"), ".git")
	if _, rest, ok := strings.Cut(url, "://"); ok {
		url = rest
	} else if !filepath.IsAbs(url) {
		url = strings.Replace(url, ":", "/", 1)
	}
	return url[strings.LastIndexByte(url[:max(strings.IndexByte(url, '/'), 0)], '@')+1:]
}

// Seen identifies the state of a worker's files without copying them.
func Seen(ctx context.Context, path string) string {
	head, err := git(ctx, path, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	files, err := git(ctx, path, "status", "--porcelain", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return ""
	}
	hash := sha256.New()
	_, _ = fmt.Fprintln(hash, head)
	for _, entry := range zList(files) {
		_, _ = fmt.Fprintln(hash, entry)
		if len(entry) > 3 {
			if info, err := os.Lstat(filepath.Join(path, filepath.FromSlash(entry[3:]))); err == nil {
				_, _ = fmt.Fprintln(hash, info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// InTheWay lists files git ignores in the clone that the move would replace.
// Git keeps no copy of them.
func InTheWay(ctx context.Context, top string, move Move) ([]string, error) {
	out, err := git(ctx, top, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", "HEAD", move.To.Commit)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, file := range zList(out) {
		if _, err := os.Lstat(filepath.Join(top, filepath.FromSlash(file))); err != nil {
			continue
		}
		if _, err := git(ctx, top, "check-ignore", "-q", "--", file); err == nil {
			files = append(files, file)
		}
	}
	return files, nil
}

// SameFiles reports whether the clone already holds the files of commit.
func SameFiles(ctx context.Context, top, commit string) bool {
	_, err := git(ctx, top, "diff", "--quiet", "HEAD", commit)
	return err == nil
}

// Switch makes the move. It refuses to replace a file that is in no commit.
func Switch(ctx context.Context, top string, move Move) error {
	args := []string{"switch", "--quiet", "--no-guess", "--no-overwrite-ignore"}
	switch {
	case move.track != "":
		args = append(args, "--create", move.attach, "--track", move.track)
	case move.attach != "":
		args = append(args, move.attach)
	default:
		args = append(args, "--detach", move.To.Commit)
	}
	_, err := git(ctx, top, args...)
	return err
}

// PutAside takes the clone's unfinished files out and keeps them under a ref of
// Orchestrator's own. They don't stay in git's stash, which the clone shares
// with its worktrees: a worker's `git stash pop` would take them.
func PutAside(ctx context.Context, top string, from domain.LocalSource, now time.Time) (*domain.LocalPutAside, error) {
	files, err := unfinished(ctx, top)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	message := "Services panel " + strconv.FormatInt(now.UnixNano(), 36)
	if _, err := git(ctx, top, "stash", "push", "--quiet", "--include-untracked", "--message", message); err != nil {
		return nil, err
	}
	entry, commit, err := stashed(ctx, top, message)
	if err != nil {
		return nil, err
	}
	if commit == "" {
		return nil, nil
	}
	if _, err := git(ctx, top, "update-ref", asideRefs+commit, commit); err != nil {
		return nil, err
	}
	aside := &domain.LocalPutAside{From: from, Commit: commit, Files: len(files), At: now}
	_, err = git(ctx, top, "stash", "drop", "--quiet", entry)
	return aside, err
}

func stashed(ctx context.Context, top, message string) (entry, commit string, err error) {
	out, err := git(ctx, top, "stash", "list", "--format=%gd%x00%H%x00%gs")
	if err != nil {
		return "", "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		if parts := strings.Split(line, "\x00"); len(parts) == 3 && strings.HasSuffix(parts[2], message) {
			return parts[0], parts[1], nil
		}
	}
	return "", "", nil
}

// PutBack brings put-aside files back into the clone. When they no longer fit,
// it leaves the clone as it was and they stay put aside.
func PutBack(ctx context.Context, top string, aside domain.LocalPutAside) error {
	if out, err := git(ctx, top, "status", "--porcelain", "--untracked-files=no"); err != nil || out != "" {
		return errors.New("the folder has other unfinished changes")
	}
	extra, _ := git(ctx, top, "ls-tree", "-r", "--name-only", "-z", aside.Commit+"^3")
	untracked := zList(extra)
	for _, file := range untracked {
		if _, err := os.Lstat(filepath.Join(top, filepath.FromSlash(file))); err == nil {
			return errors.Errorf("%s already exists", file)
		}
	}
	_, err := git(ctx, top, "stash", "apply", "--quiet", "--index", aside.Commit)
	if err != nil {
		if undo := undoPutBack(ctx, top, untracked); undo != nil {
			return errors.Join(err, undo)
		}
		if _, err = git(ctx, top, "stash", "apply", "--quiet", aside.Commit); err != nil {
			return errors.Join(err, undoPutBack(ctx, top, untracked))
		}
	}
	_, err = git(ctx, top, "update-ref", "-d", asideRefs+aside.Commit)
	return err
}

// undoPutBack is only used right after the checks of PutBack: the clone had no
// changes, and none of the untracked files existed.
func undoPutBack(ctx context.Context, top string, untracked []string) error {
	if _, err := git(ctx, top, "reset", "--quiet", "--hard", "HEAD"); err != nil {
		return err
	}
	for _, file := range untracked {
		if err := os.Remove(filepath.Join(top, filepath.FromSlash(file))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Resolved is path without links.
func Resolved(path string) string { return resolved(path) }

// Holds reports whether someone who works in path works in the clone at top:
// inside it, or in a folder that holds it.
func Holds(ctx context.Context, path, top string) bool {
	path = resolved(path)
	if rel, err := filepath.Rel(path, top); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return true
	}
	if rel, err := filepath.Rel(top, path); err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	return Top(ctx, path) == top
}
