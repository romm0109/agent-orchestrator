//go:build !windows

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const workerHoldTrigger = "AO_HOLD_TURN"

// holdFixtureTurn records that a turn began and keeps it running until its
// test creates <name>.done.
func holdFixtureTurn(name string) error {
	dir := os.Getenv("AO_E2E_WORKER_HOLDS")
	log, err := os.OpenFile(filepath.Join(dir, "started"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = log.WriteString(name + "\n")
	_ = log.Close()
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, name+".done")); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type workerLimitSession struct {
	ID             string `json:"id"`
	ProvisionState string `json:"provisionState"`
	Activity       struct {
		State string `json:"state"`
	} `json:"activity"`
	WorkerQueue *struct {
		Kind     string `json:"kind"`
		Position int    `json:"position"`
	} `json:"workerQueue"`
}

type workerLimitFixture struct {
	t       *testing.T
	d       *daemon
	holds   string
	project string
	sender  string
}

func newWorkerLimitFixture(t *testing.T) *workerLimitFixture {
	holds := t.TempDir()
	t.Setenv("AO_E2E_WORKER_HOLDS", holds)
	provider := newUsageLimitDaemonFixture(t)
	f := &workerLimitFixture{t: t, d: provider.daemon, holds: holds, sender: provider.sessions["codex"]}
	f.project = seedProject(t, f.d, "worker-limit")
	f.d.mustCall("PUT", "/projects/"+f.project+"/config", http.StatusOK, map[string]any{"config": map[string]any{"maxWorkers": 1}}, nil)
	return f
}

func (f *workerLimitFixture) started() []string {
	data, err := os.ReadFile(filepath.Join(f.holds, "started"))
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return strings.Fields(string(data))
}

func (f *workerLimitFixture) finish(name string) {
	if err := os.WriteFile(filepath.Join(f.holds, name+".done"), nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *workerLimitFixture) get(id string) workerLimitSession {
	var out struct {
		Session workerLimitSession `json:"session"`
	}
	f.d.mustCall("GET", "/sessions/"+id, http.StatusOK, nil, &out)
	return out.Session
}

func (f *workerLimitFixture) waits(id, kind string, position int) bool {
	queue := f.get(id).WorkerQueue
	return queue != nil && queue.Kind == kind && queue.Position == position
}

func (f *workerLimitFixture) await(what string, timeout time.Duration, done func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(timeout); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("%s: started=%v\n%s", what, f.started(), f.d.tailLog())
		}
	}
}

func (f *workerLimitFixture) spawn(name string) string {
	return spawn(f.t, f.d, map[string]any{
		"projectId": f.project, "kind": "worker", "harness": "claude-code", "mode": "chat", "async": true,
		"prompt": workerHoldTrigger + " " + name,
	}).Session.ID
}

func (f *workerLimitFixture) sendAutomatic(id, name string) {
	f.d.mustCall("POST", "/sessions/"+id+"/send", http.StatusOK, map[string]any{"message": workerHoldTrigger + " " + name, "senderSessionId": f.sender}, nil)
}

func (f *workerLimitFixture) sendPersonal(id, name string) {
	f.d.mustCall("POST", "/sessions/"+id+"/conversation/messages", http.StatusAccepted, map[string]any{"text": workerHoldTrigger + " " + name, "clientMessageId": name}, nil)
}

// TestWorkerLimitDaemon drives the project worker limit through the real
// daemon: starts and automatic messages wait in order, a person's message does
// not, and the queue survives a restart.
func TestWorkerLimitDaemon(t *testing.T) {
	f := newWorkerLimitFixture(t)
	first, second, third := f.spawn("first"), f.spawn("second"), f.spawn("third")
	f.await("first worker works while two wait", 30*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"first"}) && f.waits(second, "start", 1) && f.waits(third, "start", 2)
	})
	f.finish("first")
	f.await("second worker takes the free place", 30*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"first", "second"}) && f.waits(third, "start", 1) && f.get(first).Activity.State == "idle"
	})
	f.sendAutomatic(first, "automatic")
	f.await("automatic message waits behind the third worker", 10*time.Second, func() bool { return f.waits(first, "message", 2) })

	f.d.stop()
	f.d = startDaemon(t, f.d.dataDir)
	if !f.waits(third, "start", 1) || !f.waits(first, "message", 2) {
		t.Fatalf("queue was not kept: %+v %+v", f.get(third), f.get(first))
	}
	f.finish("second")
	f.await("third worker goes before the later message", 30*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"first", "second", "third"}) && f.waits(first, "message", 1)
	})
	f.sendPersonal(second, "personal")
	f.await("a person's message goes through at once", 10*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"first", "second", "third", "personal"})
	})
	f.finish("personal")
	f.finish("third")
	f.await("the held message is delivered last", 30*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"first", "second", "third", "personal", "automatic"})
	})
	f.finish("automatic")
}

// TestWorkerLimitDaemonFullQuit takes minutes: the daemon looks for stopped
// workers to resume once a minute.
func TestWorkerLimitDaemonFullQuit(t *testing.T) {
	if os.Getenv(gateEnv) != "1" {
		t.Skipf("set %s=1 to run the full-quit scenario", gateEnv)
	}
	t.Setenv("AO_OWNER", "app")
	t.Setenv("AO_APP_RUN_ID", "worker-limit-first")
	f := newWorkerLimitFixture(t)
	stopped, waiting := f.spawn("stopped"), f.spawn("waiting")
	f.await("one works, one waits", 30*time.Second, func() bool {
		return slices.Equal(f.started(), []string{"stopped"}) && f.waits(waiting, "start", 1)
	})
	response, err := httpClient.Post(strings.TrimSuffix(f.d.baseURL, "/api/v1")+"/shutdown", "application/json", strings.NewReader(`{"stopAgents":true,"appRunId":"worker-limit-first"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("shutdown status %d", response.StatusCode)
	}
	_, _ = f.d.cmd.Process.Wait()
	f.d.cmd = nil
	t.Setenv("AO_APP_RUN_ID", "worker-limit-second")
	f.d = startDaemon(t, f.d.dataDir)
	f.finish("stopped")
	f.await("the stopped worker resumes, then the waiting one starts", 4*time.Minute, func() bool {
		resumed := f.get(stopped).Activity.State != "exited"
		done := slices.Contains(f.started(), "waiting")
		if done && !resumed {
			t.Fatalf("waiting work went before the stopped worker\n%s", f.d.tailLog())
		}
		return done && f.get(waiting).WorkerQueue == nil
	})
	asked := false
	log, err := os.ReadFile(f.d.logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(log), "\n") {
		asked = asked || strings.Contains(line, "asked the resumed agent to pick up")
		if strings.Contains(line, "sessionID="+waiting) && !asked {
			t.Fatalf("the waiting worker started before the stopped one continued: %s", line)
		}
	}
	f.finish("waiting")
}
