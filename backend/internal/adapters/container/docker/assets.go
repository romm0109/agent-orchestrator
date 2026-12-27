package docker

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func (e *Engine) assetsDir() string { return filepath.Join(e.root(), "runtime") }

func (e *Engine) currentAssets() string { return filepath.Join(e.assetsDir(), "current") }

type assetLinks struct{ executable, acp string }

// syncAssets copies the Linux ao and the Claude chat runtime out of the app,
// whose own folder Docker Desktop does not share.
func (e *Engine) syncAssets(ctx context.Context) (assetLinks, error) {
	e.assetsMu.Lock()
	defer e.assetsMu.Unlock()
	executable, err := e.opts.Executable()
	if err != nil {
		return assetLinks{}, errors.Errorf("find ao: %w", err)
	}
	links := assetLinks{executable: executable}
	if links.acp, err = e.opts.ACPRuntime(ctx); err != nil {
		links.acp = ""
	}
	linuxAO, err := linuxExecutable(executable)
	if err != nil {
		return assetLinks{}, err
	}
	stamp := []string{links.acp}
	for _, path := range []string{linuxAO, filepath.Join(links.acp, "package-lock.json"), filepath.Join(links.acp, "package.json")} {
		if info, err := os.Stat(path); err == nil {
			stamp = append(stamp, path, strconv.FormatInt(info.Size(), 10), info.ModTime().UTC().String())
		}
	}
	version := digest(stamp...)
	dir := filepath.Join(e.assetsDir(), version)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := copyAssets(dir, linuxAO, links.acp); err != nil {
			return assetLinks{}, err
		}
	} else if err != nil {
		return assetLinks{}, errors.Errorf("read container files: %w", err)
	}
	if target, err := os.Readlink(e.currentAssets()); err != nil || target != version {
		next := e.currentAssets() + ".new"
		_ = os.Remove(next)
		if err := os.Symlink(version, next); err != nil {
			return assetLinks{}, errors.Errorf("select container files: %w", err)
		}
		if err := os.Rename(next, e.currentAssets()); err != nil {
			return assetLinks{}, errors.Errorf("select container files: %w", err)
		}
	}
	return links, nil
}

func linuxExecutable(executable string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	bundled := filepath.Join(filepath.Dir(executable), "ao-linux-"+runtime.GOARCH)
	if _, err := os.Stat(bundled); err == nil {
		return bundled, nil
	}
	if runtime.GOOS == "linux" {
		return executable, nil
	}
	return "", errors.Errorf("this build of Orchestrator has no Linux ao for containers at %s", bundled)
}

func copyAssets(dir, linuxAO, acp string) error {
	staged := dir + ".new"
	if err := os.RemoveAll(staged); err != nil {
		return errors.Errorf("clear container files: %w", err)
	}
	if err := copyFile(linuxAO, filepath.Join(staged, "ao"), 0o755); err != nil {
		return err
	}
	if acp != "" {
		err := filepath.WalkDir(acp, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(acp, path)
			if err != nil {
				return err
			}
			target := filepath.Join(staged, "acp-runtime", rel)
			switch {
			case rel == "node":
				return fs.SkipDir
			case entry.IsDir():
				return os.MkdirAll(target, 0o750)
			case entry.Type()&fs.ModeSymlink != 0:
				link, err := os.Readlink(path)
				if err != nil {
					return err
				}
				return os.Symlink(link, target)
			}
			return copyFile(path, target, 0o644)
		})
		if err != nil {
			return errors.Errorf("copy the Claude chat runtime: %w", err)
		}
	}
	if err := os.Rename(staged, dir); err != nil {
		return errors.Errorf("keep container files: %w", err)
	}
	return nil
}

func copyFile(source, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return errors.Errorf("copy %s: %w", source, err)
	}
	in, err := os.Open(source)
	if err != nil {
		return errors.Errorf("copy %s: %w", source, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return errors.Errorf("copy %s: %w", source, err)
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		return errors.Errorf("copy %s: %w", source, err)
	}
	return nil
}

// linkAssets puts the container's ao and chat runtime where commands made on
// this computer look for them.
func (e *Engine) linkAssets(ctx context.Context, container string, links assetLinks) error {
	script := `set -e
link() { [ "$(readlink "$2" 2>/dev/null)" = "$1" ] || { mkdir -p "$(dirname "$2")"; ln -sfn "$1" "$2"; }; }
link "$0/ao" /usr/local/bin/ao
link "$0/ao" "$1"
[ -z "$2" ] || link "$0/acp-runtime" "$2"`
	if _, err := e.docker(ctx, "exec", "-u", "0", container, "sh", "-c", script, e.currentAssets(), links.executable, links.acp); err != nil {
		return errors.Errorf("set up %s: %w", container, err)
	}
	return nil
}

func writePrivate(path string, data []byte) error {
	if current, err := os.ReadFile(path); err == nil && string(current) == string(data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	next := fmt.Sprintf("%s.ao-%d", path, os.Getpid())
	if err := os.WriteFile(next, data, 0o600); err != nil {
		return errors.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(next, path); err != nil {
		return errors.Errorf("write %s: %w", path, err)
	}
	return nil
}
