//go:build !windows

package localservice

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

type memory struct {
	mu       sync.Mutex
	services []domain.LocalService
	folders  map[string]domain.LocalFolderState
	sessions []domain.SessionRecord
	clones   map[domain.SessionID][]domain.LocalClone
}

func (m *memory) GetProject(context.Context, string) (domain.ProjectRecord, bool, error) {
	return domain.ProjectRecord{ID: "p"}, true, nil
}

func (m *memory) ListLocalServices(context.Context) ([]domain.LocalService, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.LocalService(nil), m.services...), nil
}

func (m *memory) AddLocalService(_ context.Context, service domain.LocalService) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.services = append(m.services, service)
	return nil
}

func (m *memory) UpdateLocalService(_ context.Context, service domain.LocalService) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.services {
		if m.services[i].ID == service.ID {
			m.services[i] = service
		}
	}
	return true, nil
}

func (m *memory) DeleteLocalService(context.Context, string) error { return nil }

func (m *memory) GetLocalFolder(_ context.Context, folder string) (domain.LocalFolderState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.folders[folder], nil
}

func (m *memory) PutLocalFolder(_ context.Context, folder string, state domain.LocalFolderState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.folders[folder] = state
	return nil
}

func (m *memory) ListSessions(context.Context, domain.ProjectID) ([]domain.SessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.SessionRecord(nil), m.sessions...), nil
}

func (m *memory) ListSessionLocalClones(context.Context) (map[domain.SessionID][]domain.LocalClone, error) {
	return m.clones, nil
}

func (m *memory) ListLiveSessions(ctx context.Context) ([]domain.SessionRecord, error) {
	return m.ListSessions(ctx, "")
}

func (m *memory) ListSessionWorktrees(context.Context, domain.SessionID) ([]domain.SessionWorktreeRecord, error) {
	return nil, nil
}

type fixture struct {
	t             *testing.T
	s             *Service
	store         *memory
	clone, worker string
	service       domain.LocalService
	notified      chan ports.NotificationIntent
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(dir, name, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) status() (ServiceStatus, Clone) {
	f.t.Helper()
	status, err := f.s.Get(context.Background(), "p")
	if err != nil {
		f.t.Fatal(err)
	}
	return status.Services[0], status.Clones[0]
}

func (f *fixture) wait(what string, ok func(ServiceStatus, Clone) bool) (ServiceStatus, Clone) {
	f.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if service, clone := f.status(); ok(service, clone) {
			return service, clone
		}
	}
	service, clone := f.status()
	f.t.Fatalf("no %s: %+v %+v %+v", what, service, clone, clone.Switch)
	return service, clone
}

func running(service ServiceStatus, clone Clone) bool {
	return service.State == StateRunning && clone.Switch == nil
}

func (f *fixture) run(req Request) Result {
	f.t.Helper()
	result, err := f.s.Run(context.Background(), "p", req)
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

func (f *fixture) output() string {
	f.t.Helper()
	lines, err := f.s.Logs(context.Background(), "p", f.service.ID, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var text strings.Builder
	for _, line := range lines {
		text.WriteString(line.Text + "\n")
	}
	return text.String()
}

func setUp(t *testing.T, cfg domain.LocalServiceConfig) *fixture {
	t.Helper()
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@t")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, clone: filepath.Join(root, "clone"), worker: filepath.Join(root, "worker"), notified: make(chan ports.NotificationIntent, 4)}
	f.git(root, "init", "-q", "-b", "main", f.clone)
	f.write(f.clone, "app.txt", "main")
	f.write(f.clone, "deps.lock", "1")
	f.git(f.clone, "add", ".")
	f.git(f.clone, "commit", "-qm", "first")
	f.git(f.clone, "worktree", "add", "-q", "-b", "refunds", f.worker)
	f.write(f.worker, "app.txt", "refunds")
	f.store = &memory{folders: map[string]domain.LocalFolderState{}, sessions: []domain.SessionRecord{
		{ID: "orch", ProjectID: "p", Kind: domain.KindOrchestrator},
		{ID: "w-1", ProjectID: "p", Kind: domain.KindWorker, DisplayName: "Refunds", Metadata: domain.SessionMetadata{WorkspacePath: f.worker, WorkspaceRepoPath: f.clone, Branch: "refunds"}},
	}}
	f.s = New(Deps{Store: f.store, Notify: func(_ context.Context, intent ports.NotificationIntent) error {
		f.notified <- intent
		return nil
	}})
	t.Cleanup(f.s.Close)
	cfg.Name, cfg.Folder = "web", f.clone
	if f.service, err = f.s.Add(context.Background(), "p", cfg); err != nil {
		t.Fatal(err)
	}
	return f
}

const serve = "echo serving $(cat app.txt); exec sleep 60"

func TestRunATaskAskAndComeBack(t *testing.T) {
	f := setUp(t, domain.LocalServiceConfig{Command: serve})
	f.run(Request{})
	f.wait("start", running)
	f.write(f.clone, "draft.txt", "mine")

	result := f.run(Request{Target: TargetTask, SessionID: "w-1"})
	if len(result.Needs) != 1 || result.Needs[0].Kind != NeedUnfinished || f.git(f.clone, "branch", "--show-current") != "main" {
		t.Fatalf("needs = %+v", result.Needs)
	}
	if service, _ := f.status(); service.State != StateRunning {
		t.Fatalf("asking stopped the service: %s", service.State)
	}
	f.run(Request{Target: TargetTask, SessionID: "w-1", PutAside: true})
	_, clone := f.wait("task", running)
	if clone.Now.SessionID != "w-1" || clone.Now.Files != 1 || clone.Home == nil || clone.Home.Branch != "main" || len(clone.PutAside) != 1 {
		t.Fatalf("clone = %+v", clone)
	}
	if out := f.output(); !strings.Contains(out, "serving refunds") {
		t.Fatalf("output = %s", out)
	}

	f.write(f.worker, "app.txt", "refunds, newer")
	f.s.forgetSeen("w-1")
	if _, clone = f.status(); !clone.Newer {
		t.Fatal("the worker's newer code was not noticed")
	}
	f.run(Request{Target: TargetUpdate})
	if _, clone = f.wait("update", running); clone.Newer || !strings.Contains(f.output(), "serving refunds, newer") {
		t.Fatalf("not updated: %+v", clone)
	}

	f.run(Request{Target: TargetHome})
	_, clone = f.wait("home", running)
	if clone.Now.Branch != "main" || clone.Home != nil || len(clone.PutAside) != 0 || clone.Unfinished != 1 {
		t.Fatalf("clone = %+v", clone)
	}
	if got := f.git(f.clone, "status", "--porcelain"); got != "?? draft.txt" {
		t.Fatalf("status = %q", got)
	}
}

func TestCancelGoesBackAndInstallRunsOnlyForChangedPackages(t *testing.T) {
	f := setUp(t, domain.LocalServiceConfig{Command: serve, InstallCommand: "echo installing; sleep $(cat wait 2>/dev/null || echo 0)"})
	f.write(f.clone, "package.json", `{"dependencies":{"a":"1"}}`)
	f.git(f.clone, "add", ".")
	f.git(f.clone, "commit", "-qm", "packages")
	f.git(f.worker, "merge", "-q", "main")
	f.run(Request{})
	f.wait("start", running)
	f.run(Request{Target: TargetTask, SessionID: "w-1"})
	f.wait("task", running)
	if strings.Contains(f.output(), "installing") {
		t.Fatal("installed although the packages are the same")
	}
	f.run(Request{Target: TargetHome})
	f.wait("home", running)

	f.write(f.worker, "package.json", `{"dependencies":{"a":"2"}}`)
	f.write(f.worker, "wait", "60")
	f.run(Request{Target: TargetTask, SessionID: "w-1"})
	f.wait("install", func(ServiceStatus, Clone) bool { return strings.Contains(f.output(), "\ninstalling") })
	if err := f.s.Cancel(context.Background(), "p", nil); err != nil {
		t.Fatal(err)
	}
	if _, clone := f.wait("cancel", running); clone.Now.Branch != "main" || clone.Home != nil {
		t.Fatalf("clone = %+v", clone)
	}
	if got := f.git(f.clone, "status", "--porcelain"); got != "" {
		t.Fatalf("status = %q", got)
	}
}

func TestServicesOfOneFolderStartSideBySide(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	f := setUp(t, domain.LocalServiceConfig{Command: serve, Port: port, Install: domain.LocalInstallAlways, InstallCommand: "echo installing; while [ ! -e ../go ]; do sleep 0.1; done"})
	f.write(f.clone, "package.json", `{"dependencies":{"a":"1"}}`)
	api, err := f.s.Add(context.Background(), "p", domain.LocalServiceConfig{Name: "api", Folder: f.clone, Command: serve, Install: domain.LocalInstallNever})
	if err != nil {
		t.Fatal(err)
	}
	state := func(i int) State {
		status, err := f.s.Get(context.Background(), "p")
		if err != nil {
			t.Fatal(err)
		}
		return status.Services[i].State
	}
	f.run(Request{Services: []string{f.service.ID}})
	f.run(Request{Services: []string{api.ID}})
	f.run(Request{})
	f.write(filepath.Dir(f.clone), "go", "")
	f.wait("second service", func(ServiceStatus, Clone) bool { return state(1) == StateRunning })
	if got := state(0); got != StateStarting {
		t.Fatalf("the first service is %s", got)
	}
	if err := f.s.Stop(context.Background(), "p", []string{f.service.ID}, false); err != nil {
		t.Fatal(err)
	}
	if state(0) != StateStopped || state(1) != StateRunning {
		t.Fatalf("after stopping the first: %s, %s", state(0), state(1))
	}

	f.run(Request{Services: []string{api.ID}, Target: TargetTask, SessionID: "w-1", PutAside: true})
	f.run(Request{Services: []string{f.service.ID}})
	f.wait("switch", func(_ ServiceStatus, clone Clone) bool {
		return clone.Now.SessionID == "w-1" && state(0) == StateStarting && state(1) == StateRunning
	})
	if err := f.s.Cancel(context.Background(), "p", nil); err != nil {
		t.Fatal(err)
	}
	f.wait("cancel", func(_ ServiceStatus, clone Clone) bool {
		return clone.Switch == nil && clone.Now.Branch == "main" && state(1) == StateRunning
	})
	if got := state(0); got != StateStopped {
		t.Fatalf("the first service is %s after the cancel", got)
	}
}

func TestStopsLaterTellsTheUser(t *testing.T) {
	f := setUp(t, domain.LocalServiceConfig{Command: "sleep 3; echo \"Error: Cannot find module 'stripe'\"; exit 7"})
	f.run(Request{})
	f.wait("start", running)
	service, _ := f.wait("failure", func(service ServiceStatus, _ Clone) bool { return service.State == StateFailed })
	if p := service.Problem; p.Code != "package_missing" || p.Detail != "stripe" || p.ExitCode != 7 || !p.Later {
		t.Fatalf("problem = %+v", service.Problem)
	}
	select {
	case intent := <-f.notified:
		if intent.SessionID != "orch" || intent.Title != "web stopped" {
			t.Fatalf("intent = %+v", intent)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
}

func TestTakenAddressIsAskedAbout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	f := setUp(t, domain.LocalServiceConfig{Command: serve, Port: port})
	if service, _ := f.status(); service.State != StateOutside || service.Outside.Port != port {
		t.Fatalf("service = %+v", service)
	}
	result := f.run(Request{})
	if len(result.Needs) != 1 || result.Needs[0].Kind != NeedAddress {
		t.Fatalf("needs = %+v", result.Needs)
	}
	if _, err := f.s.Run(context.Background(), "p", Request{StopOther: true}); err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Fatalf("stopping the daemon itself: %v", err)
	}
}

func TestWorkerInTheCloneIsNamedBeforeASwitch(t *testing.T) {
	f := setUp(t, domain.LocalServiceConfig{Command: serve})
	f.store.sessions = append(f.store.sessions, domain.SessionRecord{ID: "w-2", ProjectID: "p", Kind: domain.KindWorker, DisplayName: "Direct"})
	f.store.clones = map[domain.SessionID][]domain.LocalClone{"w-2": {{Path: f.clone, LastUsedAt: time.Now().Add(-2 * time.Hour)}}}
	if _, clone := f.status(); len(clone.Workers) != 0 {
		t.Fatalf("a worker that left the clone long ago is named: %+v", clone.Workers)
	}
	f.store.clones["w-2"][0].LastUsedAt = time.Now()
	result := f.run(Request{Target: TargetTask, SessionID: "w-1"})
	if len(result.Needs) != 1 || result.Needs[0].Kind != NeedWorker || result.Needs[0].Workers[0].Title != "Direct" {
		t.Fatalf("needs = %+v", result.Needs)
	}
}

func TestCommandsFromAnAgentWaitForTheUser(t *testing.T) {
	f := setUp(t, domain.LocalServiceConfig{Command: serve})
	agent := caller.With(context.Background(), "orch")
	cfg := f.service.LocalServiceConfig
	cfg.Port = 0
	cfg.ReadySeconds = 5
	if service, err := f.s.Update(agent, "p", f.service.ID, cfg); err != nil || service.AskedBy != "" {
		t.Fatalf("a change that runs nothing new must not ask: %+v %v", service, err)
	}
	cfg.Command = "echo other; exec sleep 60"
	service, err := f.s.Update(agent, "p", f.service.ID, cfg)
	if err != nil || service.AskedBy != "orch" {
		t.Fatalf("%+v %v", service, err)
	}
	result, err := f.s.Run(agent, "p", Request{Allow: []string{service.Commands()}})
	if err != nil || len(result.Needs) != 1 || result.Needs[0].Kind != NeedAllow {
		t.Fatalf("an agent allowed its own command: %+v %v", result, err)
	}
	if result = f.run(Request{Allow: []string{"something else"}}); len(result.Needs) != 1 {
		t.Fatalf("other commands were allowed: %+v", result)
	}
	if state, _ := f.status(); state.State != StateStopped {
		t.Fatalf("it ran before the user allowed it: %+v", state)
	}
	if result = f.run(Request{Allow: []string{service.Commands()}}); len(result.Needs) != 0 {
		t.Fatalf("%+v", result)
	}
	if state, _ := f.wait("start", running); state.Service.AskedBy != "" {
		t.Fatalf("still asks: %+v", state)
	}
}
