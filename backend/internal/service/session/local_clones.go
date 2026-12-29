package session

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/fspath"
)

const (
	localCloneNoteInterval = time.Minute
	localCloneNoteTimeout  = 10 * time.Second
)

type localCloneStore interface {
	ListProjects(ctx context.Context) ([]domain.ProjectRecord, error)
	ListSessionLocalClones(ctx context.Context) (map[domain.SessionID][]domain.LocalClone, error)
	RecordSessionLocalClone(ctx context.Context, id domain.SessionID, path string, at time.Time) error
}

// RecordChangedPlaces notes in the background which of the user's own
// repository folders a worker's finished tool call worked in. Every worker
// starts in its own copy, so this is how one that leaves it is noticed.
func (s *Service) RecordChangedPlaces(id domain.SessionID, places []string) {
	store, ok := s.store.(localCloneStore)
	if !ok || id == "" || len(places) == 0 {
		return
	}
	places = slices.Clone(places)
	work := func() {
		parent := s.backgroundContext
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithTimeout(parent, localCloneNoteTimeout)
		defer cancel()
		if err := s.recordLocalClones(ctx, store, id, places); err != nil && s.logger != nil {
			s.logger.Warn("record worker's local clone", "session", id, "err", err)
		}
	}
	if s.runBackground != nil {
		s.runBackground(work)
		return
	}
	go work()
}

func (s *Service) recordLocalClones(ctx context.Context, store localCloneStore, id domain.SessionID, places []string) error {
	rec, found, err := s.store.GetSession(ctx, id)
	if err == nil && found && rec.Kind == domain.KindSubagent {
		rec, found, err = s.store.GetSession(ctx, rec.ParentSessionID)
	}
	if err != nil || !found || rec.Kind != domain.KindWorker || box.DockerAgent(s.dataDir, string(rec.ID)) != "" {
		return err
	}
	own := []string{}
	for _, root := range []string{rec.Metadata.WorkspacePath, s.dataDir} {
		if root != "" {
			own = append(own, fspath.ResolveInOrder(root))
		}
	}
	outside := make([]string, 0, len(places))
	for _, place := range places {
		resolved := fspath.ResolveInOrder(place)
		if !slices.ContainsFunc(own, func(root string) bool { return folderHolds(root, resolved) }) {
			outside = append(outside, resolved)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	folders, err := s.userRepositoryFolders(ctx, store)
	if err != nil {
		return err
	}
	now := s.clock()
	for _, place := range outside {
		path, resolved := "", ""
		for folder, root := range folders {
			if folderHolds(root, place) && (len(root) > len(resolved) || len(root) == len(resolved) && folder < path) {
				path, resolved = folder, root
			}
		}
		if path == "" || insideLinkedWorktree(resolved, place) {
			continue
		}
		key := string(rec.ID) + "\n" + path
		noted, _ := s.localCloneNotes.Load(key)
		if last, ok := noted.(time.Time); ok && now.Sub(last) < localCloneNoteInterval {
			continue
		}
		if err := store.RecordSessionLocalClone(ctx, rec.ID, path, now); err != nil {
			return err
		}
		s.localCloneNotes.Store(key, now)
	}
	return nil
}

// userRepositoryFolders maps each registered folder that belongs to the user to
// the path it resolves to.
func (s *Service) userRepositoryFolders(ctx context.Context, store localCloneStore) (map[string]string, error) {
	projects, err := store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	folders := map[string]string{}
	for _, project := range projects {
		if project.Kind == domain.ProjectKindScratch {
			continue
		}
		if project.Path != "" && !project.RootManaged {
			folders[project.Path] = fspath.ResolveInOrder(project.Path)
		}
		repos, err := s.store.ListWorkspaceRepos(ctx, project.ID)
		if err != nil {
			return nil, err
		}
		for _, repo := range repos {
			if repo.SourcePath == "" && project.RootManaged {
				continue
			}
			path := repo.SourcePathUnder(project.Path)
			folders[path] = fspath.ResolveInOrder(path)
		}
	}
	return folders, nil
}

// insideLinkedWorktree reports whether place is in a separate worktree kept
// somewhere below root, which is not the user's checkout.
func insideLinkedWorktree(root, place string) bool {
	for dir := place; dir != root && folderHolds(root, dir); dir = filepath.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || info.IsDir() {
			continue
		}
		commonDir, gitDir, _, _, ok := readGitHead(dir)
		return ok && commonDir != gitDir
	}
	return false
}

func folderHolds(root, path string) bool { return path == root || pathWithin(root, path) }

// localClones maps each worker to the user's folders it worked in. Best effort,
// like the other facts read beside the session row.
func (s *Service) localClones(ctx context.Context) map[domain.SessionID][]domain.LocalClone {
	store, ok := s.store.(localCloneStore)
	if !ok {
		return nil
	}
	clones, err := store.ListSessionLocalClones(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("list workers' local clones", "err", err)
		}
		return nil
	}
	branches := map[string]string{}
	for _, list := range clones {
		for i := range list {
			branch, read := branches[list[i].Path]
			if !read {
				_, _, branch, _, _ = readGitHead(list[i].Path)
				branches[list[i].Path] = branch
			}
			list[i].Branch = branch
		}
	}
	return clones
}
