//go:build windows

package process

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCommandContextHidesConsoleWindow(t *testing.T) {
	cmd := CommandContext(context.Background(), "git", "--version")
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr = nil, want hidden Windows process attributes")
	}
	if got := cmd.SysProcAttr.CreationFlags; got&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW", got)
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow = false, want true")
	}
}

func TestCommandContextRunsBatchFileWithoutConsole(t *testing.T) {
	script := filepath.Join(t.TempDir(), "console-probe.cmd")
	contents := "@echo off\r\n\"%~1\" -test.run=TestHiddenConsoleHelper\r\n"
	if err := os.WriteFile(script, []byte(contents), 0o600); err != nil {
		t.Fatalf("write batch probe: %v", err)
	}

	cmd := CommandContext(t.Context(), script, os.Args[0])
	cmd.Env = append(os.Environ(), "AO_HIDDEN_CONSOLE_HELPER=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run batch probe: %v\n%s", err, output)
	}
}

func TestHiddenConsoleHelper(t *testing.T) {
	if os.Getenv("AO_HIDDEN_CONSOLE_HELPER") != "1" {
		return
	}
	getConsoleWindow := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
	window, _, callErr := getConsoleWindow.Call()
	if window != 0 {
		fmt.Fprintf(os.Stderr, "helper inherited console window %#x: %v\n", window, callErr)
		os.Exit(1)
	}
}

func TestCommandGitWorktreeAddWritesPathsOverWindowsLimit(t *testing.T) {
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	git := func(args ...string) (string, error) {
		out, err := Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	mustGit := func(args ...string) string {
		t.Helper()
		out, err := git(args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out
	}
	if err := os.Mkdir(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	mustGit("init")
	mustGit("config", "core.longpaths", "false")
	source := filepath.Join(repo, "source.txt")
	if err := os.WriteFile(source, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	blob := mustGit("hash-object", "-w", source)
	long := strings.Repeat("a-long-folder-name-in-the-repo/", 9) + "file.txt"
	mustGit("update-index", "--add", "--cacheinfo", "100644,"+blob+","+long)
	mustGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "long path")

	if out, err := git("worktree", "add", "-b", "without", filepath.Join(root, "without")); err == nil || !strings.Contains(out, "Filename too long") {
		t.Fatalf("worktree add without long paths: err = %v, output:\n%s", err, out)
	}

	AllowLongGitPaths()
	worktree := filepath.Join(root, "with")
	mustGit("worktree", "add", "-b", "with", worktree)
	if _, err := os.Stat(filepath.Join(worktree, filepath.FromSlash(long))); err != nil {
		t.Fatal(err)
	}
	if out := mustGit("-C", worktree, "status", "--porcelain"); out != "" {
		t.Fatalf("new worktree is dirty:\n%s", out)
	}
	mustGit("worktree", "remove", worktree)
}
