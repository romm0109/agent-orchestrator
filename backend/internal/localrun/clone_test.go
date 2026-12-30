package localrun

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func cloneWithWorker(t *testing.T) (clone, worker string) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clone, worker = filepath.Join(root, "clone"), filepath.Join(root, "worker")
	run(t, root, "init", "-q", "-b", "main", clone)
	write(t, clone, "app.txt", "main\n")
	write(t, clone, ".gitignore", "node_modules/\n.env\n")
	run(t, clone, "add", ".")
	run(t, clone, "commit", "-qm", "first")
	run(t, clone, "worktree", "add", "-q", "-b", "refunds", worker)
	write(t, worker, "app.txt", "worker, not committed\n")
	write(t, worker, "new.txt", "new file\n")
	return clone, worker
}

func TestSwitchToTaskAndBackKeepsUnfinishedFiles(t *testing.T) {
	ctx := context.Background()
	clone, worker := cloneWithWorker(t)
	write(t, clone, "node_modules/pkg/index.js", "installed")
	write(t, clone, "app.txt", "mine\n")
	run(t, clone, "add", "app.txt")
	write(t, clone, "app.txt", "mine, twice\n")
	write(t, clone, "draft.txt", "mine too\n")
	workerStatus := run(t, worker, "status", "--porcelain")

	move, err := ToTask(ctx, clone, Worker{SessionID: "s-1", Path: worker, Branch: "refunds"})
	if err != nil {
		t.Fatal(err)
	}
	if move.To.Files != 2 {
		t.Fatalf("files = %d, want 2", move.To.Files)
	}
	if err := Switch(ctx, clone, move); err == nil {
		t.Fatal("switched over unfinished files")
	}
	aside, err := PutAside(ctx, clone, domain.LocalSource{Branch: "main"}, time.Now())
	if err != nil || aside == nil {
		t.Fatalf("put aside = %v, %v", aside, err)
	}
	if left := run(t, clone, "stash", "list"); left != "" {
		t.Fatalf("the shared stash still holds %q", left)
	}
	if err := Switch(ctx, clone, move); err != nil {
		t.Fatal(err)
	}
	if read(t, clone, "app.txt") != "worker, not committed\n" || read(t, clone, "new.txt") != "new file\n" {
		t.Fatal("the clone does not hold the worker's files")
	}
	if read(t, clone, "node_modules/pkg/index.js") != "installed" {
		t.Fatal("the installed packages are gone")
	}
	if now := run(t, worker, "status", "--porcelain"); now != workerStatus {
		t.Fatalf("the worker's folder changed: %q, was %q", now, workerStatus)
	}

	home, err := ToBranch(ctx, clone, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := Switch(ctx, clone, home); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(ctx, clone, *aside); err != nil {
		t.Fatal(err)
	}
	if got := run(t, clone, "status", "--porcelain"); got != "MM app.txt\n?? draft.txt" {
		t.Fatalf("status = %q", got)
	}
	if read(t, clone, "app.txt") != "mine, twice\n" || read(t, clone, "draft.txt") != "mine too\n" {
		t.Fatal("the unfinished files did not come back")
	}
}

func TestPutBackThatNoLongerFitsLosesNothing(t *testing.T) {
	ctx := context.Background()
	clone, _ := cloneWithWorker(t)
	write(t, clone, "app.txt", "mine\n")
	write(t, clone, "draft.txt", "draft\n")
	aside, err := PutAside(ctx, clone, domain.LocalSource{Branch: "main"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	write(t, clone, "app.txt", "someone else's\n")
	run(t, clone, "commit", "-qam", "other")
	if err := PutBack(ctx, clone, *aside); err == nil {
		t.Fatal("put back over a conflicting change")
	}
	if got := run(t, clone, "status", "--porcelain"); got != "" {
		t.Fatalf("the clone was left with %q", got)
	}
	if got := run(t, clone, "show", asideRefs+aside.Commit+":app.txt"); got != "mine" {
		t.Fatalf("put-aside app.txt = %q", got)
	}
}

func TestIgnoredFileInTheWayIsNamedAndKept(t *testing.T) {
	ctx := context.Background()
	clone, worker := cloneWithWorker(t)
	write(t, clone, ".env", "SECRET=mine")
	write(t, worker, ".env", "SECRET=theirs")
	run(t, worker, "add", "-f", ".env")
	move, err := ToTask(ctx, clone, Worker{SessionID: "s-1", Path: worker, Branch: "refunds"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := InTheWay(ctx, clone, move)
	if err != nil || len(files) != 1 || files[0] != ".env" {
		t.Fatalf("in the way = %v, %v", files, err)
	}
	if err := Switch(ctx, clone, move); err == nil {
		t.Fatal("replaced an ignored file")
	}
	if read(t, clone, ".env") != "SECRET=mine" {
		t.Fatal("the ignored file changed")
	}
}

func TestInstallOnlyWhenPackagesChange(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "package.json", `{"scripts":{"dev":"a"},"dependencies":{"x":"1"}}`)
	write(t, dir, "package-lock.json", `{"x":"1"}`)
	write(t, dir, "apps/web/package.json", `{"dependencies":{"y":"1"}}`)
	service := domain.LocalServiceConfig{Folder: filepath.Join(dir, "apps/web")}
	install, ok := FindInstall(service, dir)
	if !ok || install.Folder != dir || install.Command != "npm install" {
		t.Fatalf("install = %+v, %v", install, ok)
	}
	before := install.Wants()
	write(t, dir, "package.json", `{"scripts":{"dev":"b"},"dependencies":{"x":"1"}}`)
	if install.Wants() != before {
		t.Fatal("a changed script asks for an install")
	}
	write(t, dir, "package-lock.json", `{"x":"2"}`)
	if install.Wants() == before {
		t.Fatal("a changed lockfile asks for no install")
	}
}

func TestServeHelper(t *testing.T) {
	port := os.Getenv("SERVE_HELPER_PORT")
	if port == "" {
		t.Skip("only a service of TestStopEndsTheWholeService")
	}
	http.HandleFunc("/live", func(http.ResponseWriter, *http.Request) {})
	t.Fatal(http.ListenAndServe("127.0.0.1:"+port, nil))
}

// The shell is the service's first process and the server its child, as with npm.
func TestStopEndsTheWholeService(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	log := &Log{}
	command := `"` + os.Args[0] + `" -test.run=^TestServeHelper$ && echo ended`
	service, err := Start("stop-test", t.TempDir(), command, map[string]string{"SERVE_HELPER_PORT": strconv.Itoa(port)}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Stop() })
	path := domain.WebPath("C:/Program Files/Git/live")
	for deadline := time.Now().Add(20 * time.Second); !Answers(t.Context(), port, path); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no answer at %s: %+v", path, log.After(0))
		}
	}
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	if service.Alive() || Answers(t.Context(), port, "") {
		t.Fatal("the service still runs")
	}
}
