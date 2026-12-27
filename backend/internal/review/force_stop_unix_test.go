//go:build !windows

package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/procmem"
)

// wrapperRuntime is a runtime whose Destroy ends only its root process, as the
// PTY host and AO supervisor did in the reproduced macOS failure.
type wrapperRuntime struct {
	*fakeRuntime
	root int
}

func (r *wrapperRuntime) ProcessRootPIDs(context.Context, ports.RuntimeHandle) ([]int, error) {
	return []int{r.root}, nil
}

func (r *wrapperRuntime) Destroy(context.Context, ports.RuntimeHandle) error {
	// Like the real runtimes, a root that is already gone is torn down.
	if err := syscall.Kill(r.root, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// Real processes, real ps, real signals: a stopped agent below a wrapper
// survives the wrapper's teardown, and ForceStop must kill it before it
// confirms the stop.
func TestForceStopKillsAStoppedDescendantOfARealProcessTree(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps is not available")
	}
	// The agent ignores hangup and terminate, as the surviving Claude process
	// did: otherwise the kernel's SIGHUP to the orphaned, stopped process
	// group would end it and hide the bug.
	wrapper := exec.Command("sh", "-c", `trap "" HUP TERM; sleep 600 & wait`)
	wrapper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := wrapper.Start(); err != nil {
		t.Fatalf("start wrapper: %v", err)
	}
	// One waiter reaps the wrapper as soon as ForceStop's teardown kills it,
	// so it does not linger as a zombie; cleanup waits on that same waiter.
	waited := make(chan struct{})
	go func() {
		_ = wrapper.Wait()
		close(waited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-wrapper.Process.Pid, syscall.SIGKILL)
		<-waited
	})

	agent := waitForChild(t, wrapper.Process.Pid)
	if err := syscall.Kill(agent, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop the agent: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Kill(agent, syscall.SIGKILL) })

	l := &agentLauncher{runtime: &wrapperRuntime{fakeRuntime: &fakeRuntime{}, root: wrapper.Process.Pid}}
	stopped, err := l.ForceStop(context.Background(), "review-mer-1")
	if err != nil || !stopped {
		t.Fatalf("ForceStop = %v, %v; want the stopped agent killed and the stop confirmed", stopped, err)
	}
	if processRunning(t, agent) {
		t.Fatalf("stopped agent %d survived a confirmed force-stop", agent)
	}
}

// waitForChild returns the pid of parent's first child once ps shows it.
func waitForChild(t *testing.T, parent int) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		table, err := procmem.Snapshot(context.Background(), nil)
		if err != nil {
			t.Fatalf("ps: %v", err)
		}
		for _, p := range table.All() {
			if p.PPID == parent {
				return p.PID
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no child of %d appeared", parent)
	return 0
}

// processRunning reports whether pid is a live (non-zombie) process.
func processRunning(t *testing.T, pid int) bool {
	t.Helper()
	table, err := procmem.Snapshot(context.Background(), nil)
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	for _, p := range table.All() {
		if p.PID == pid {
			return true
		}
	}
	return false
}

// A reviewer that spawns a tool in its own session after the capture, while
// the force-stop is underway, must not leave it running (#4850): once the
// reviewer dies the tool is reparented and its ancestry is lost, so no later
// rescan can find it. The reviewer is released to spawn right after the first
// reading that follows the capture: without the freeze that is the kill
// round's reading, which the tool then escapes; with it the reviewer is
// already stopped and cannot spawn at all.
func TestForceStopCatchesAToolSpawnedDuringTeardown(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not available")
	}
	gate := t.TempDir() + "/gate"
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	// The reviewer waits on the gate, then starts a detached tool and keeps
	// working; it ignores hangup and terminate, as an agent can.
	const toolCommand = "sleep 6007"
	reviewer := exec.Command("sh", "-c", `trap "" HUP TERM; read _ < "$0"; setsid `+toolCommand+` & wait`, gate)
	reviewer.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := reviewer.Start(); err != nil {
		t.Fatalf("start reviewer: %v", err)
	}
	waited := make(chan struct{})
	go func() {
		_ = reviewer.Wait()
		close(waited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-reviewer.Process.Pid, syscall.SIGKILL)
		if pid := findProcess(t, toolCommand); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		<-waited
	})
	// Opening the write end returns once the reviewer is blocked reading it.
	gateFile, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}
	defer gateFile.Close()

	l := &agentLauncher{runtime: &wrapperRuntime{fakeRuntime: &fakeRuntime{}, root: reviewer.Process.Pid}}
	l.forceStop = defaultForceStopHooks()
	reads := 0
	l.forceStop.identities = func(ctx context.Context) (map[int]procmem.Identity, error) {
		ids, err := procmem.Identities(ctx)
		reads++
		if reads == 2 {
			_, _ = gateFile.WriteString("go\n")
			// A running reviewer spawns the tool now; a frozen one cannot.
			deadline := time.Now().Add(time.Second)
			for findProcess(t, toolCommand) == 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
		}
		return ids, err
	}
	stopped, err := l.ForceStop(context.Background(), "review-mer-1")
	if err != nil || !stopped {
		t.Fatalf("ForceStop = %v, %v; want the stop confirmed", stopped, err)
	}
	if pid := findProcess(t, toolCommand); pid > 0 {
		t.Fatalf("tool %d spawned during teardown survived a confirmed force-stop", pid)
	}
}

// findProcess returns the pid of a live process running command, or 0.
func findProcess(t *testing.T, command string) int {
	t.Helper()
	table, err := procmem.Snapshot(context.Background(), nil)
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	for _, p := range table.All() {
		if p.Command == command {
			return p.PID
		}
	}
	return 0
}

func TestReviewerEnvironmentCleanupLeavesTheWorkerAlone(t *testing.T) {
	ctx := context.Background()
	worker := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := runGit(ctx, append([]string{"-C", worker, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet")
	git("remote", "add", "origin", "https://user:secret@example.com/o/r.git")
	write(filepath.Join(worker, "app.txt"), "committed")
	git("add", ".")
	git("commit", "--quiet", "-m", "init")
	sha := git("rev-parse", "HEAD")
	write(filepath.Join(worker, "app.txt"), "worker's unsaved edit")
	before := git("status", "--porcelain") + git("for-each-ref") + git("worktree", "list")

	l := &agentLauncher{dataDir: t.TempDir(), executable: os.Executable}
	env, err := l.PrepareEnvironment(ctx, LaunchSpec{
		LaunchID: "launch-1", ReviewSessionID: "review-1", WorkerID: "mer-1", RunID: "run-1", WorkspacePath: worker, TargetSHA: sha,
		Capabilities: domain.ReviewerCapabilities{LiveTesting: true},
	}, domain.PullRequest{}, "")
	if err != nil {
		t.Fatalf("PrepareEnvironment: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(env.checkout(), "app.txt")); err != nil || string(content) != "committed" {
		t.Fatalf("checkout holds %q, %v; want the commit under review", content, err)
	}
	if config, err := os.ReadFile(filepath.Join(env.checkout(), ".git", "config")); err != nil || strings.Contains(string(config), "secret") {
		t.Fatalf("checkout's git config = %s, %v; want no login in it", config, err)
	}
	write(filepath.Join(env.checkout(), "app.txt"), "tester's edit")
	readOnly := filepath.Join(env.checkout(), "modcache", "pkg")
	if err := os.MkdirAll(readOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(readOnly, "file"), "")
	if err := os.Chmod(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}

	start := func(dir string, extra ...string) int {
		t.Helper()
		cmd := exec.Command("sleep", "600")
		cmd.Dir, cmd.Env = dir, append(os.Environ(), extra...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		waited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(waited) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-waited })
		return cmd.Process.Pid
	}
	server := start(t.TempDir(), "AO_RUNTIME_LAUNCH_ID=launch-1")
	browser := start(env.checkout())
	workers := start(worker, "AO_RUNTIME_LAUNCH_ID=launch-10")

	environments, err := l.Environments()
	if err != nil || len(environments) != 1 {
		t.Fatalf("Environments = %+v, %v; want the one on disk", environments, err)
	}
	if err := l.RemoveEnvironment(ctx, environments[0]); err != nil {
		t.Fatalf("RemoveEnvironment: %v", err)
	}
	if processRunning(t, server) || processRunning(t, browser) {
		t.Fatal("a process the tester started survived the cleanup")
	}
	if !processRunning(t, workers) {
		t.Fatal("the cleanup killed the worker's process")
	}
	if _, err := os.Stat(env.root); !os.IsNotExist(err) {
		t.Fatalf("checkout still on disk: %v", err)
	}
	after := git("status", "--porcelain") + git("for-each-ref") + git("worktree", "list")
	if content, _ := os.ReadFile(filepath.Join(worker, "app.txt")); string(content) != "worker's unsaved edit" || after != before {
		t.Fatalf("worker's checkout changed: %q\n%s\n%s", content, before, after)
	}
}
