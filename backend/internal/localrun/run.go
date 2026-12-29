// Package localrun runs a project's services from the user's own clones: it
// starts and stops their processes, keeps their output, puts a branch or a
// worker's files into a clone, and knows when packages must be installed.
package localrun

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/previewserver"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/sessionenv"
)

const (
	maxLogLines     = 3000
	maxLogLineBytes = 4000
	stopGrace       = 10 * time.Second
	killGrace       = 3 * time.Second
	probeTimeout    = 2 * time.Second
	// ownerEnv marks every process a service starts, so one that left the group is still found.
	ownerEnv = "AO_LOCAL_SERVICE"
)

var terminalCodes = regexp.MustCompile(`\x1b(?:\[[\x30-\x3f]*[\x20-\x2f]*[\x40-\x7e]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[\x40-\x5a\x5c-\x5f])`)

// Line is one line of a service's output.
type Line struct {
	Seq  int64
	Text string
}

// Log keeps the newest lines of a service's output.
type Log struct {
	mu      sync.Mutex
	lines   []Line
	last    int64
	partial []byte
}

// Write adds output to the log.
func (l *Log) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.partial = append(l.partial, data...)
	for {
		end := strings.IndexByte(string(l.partial), '\n')
		if end < 0 {
			break
		}
		l.add(string(l.partial[:end]))
		l.partial = l.partial[end+1:]
	}
	if len(l.partial) > maxLogLineBytes {
		l.add(string(l.partial))
		l.partial = nil
	}
	return len(data), nil
}

func (l *Log) add(text string) {
	text = strings.TrimRight(terminalCodes.ReplaceAllString(text, ""), "\r")
	// A progress bar redraws its line; only its last state is worth keeping.
	text = strings.ToValidUTF8(text[strings.LastIndexByte(text, '\r')+1:], "")
	if len(text) > maxLogLineBytes {
		text = strings.ToValidUTF8(text[:maxLogLineBytes], "") + "…"
	}
	l.last++
	l.lines = append(l.lines, Line{Seq: l.last, Text: text})
	if len(l.lines) > maxLogLines {
		l.lines = append([]Line(nil), l.lines[len(l.lines)-maxLogLines:]...)
	}
}

// Say adds a line of Orchestrator's own.
func (l *Log) Say(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.partial) > 0 {
		l.add(string(l.partial))
		l.partial = nil
	}
	l.add(text)
}

// After returns the lines that came after seq.
func (l *Log) After(seq int64) []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, line := range l.lines {
		if line.Seq > seq {
			return append([]Line(nil), l.lines[i:]...)
		}
	}
	return nil
}

// Mark is the number of the newest line.
func (l *Log) Mark() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// Process is one running service.
type Process struct {
	Started time.Time
	Done    chan struct{}

	owner  string
	launch *previewserver.Launched
	code   int
}

// Environment is what a service's commands see: the user's environment without
// Orchestrator's own variables, then the service's settings.
func Environment(owner string, settings map[string]string) []string {
	var env []string
	for _, entry := range sessionenv.ScrubForDaemon(os.Environ()) {
		if name, _, _ := strings.Cut(entry, "="); !strings.HasPrefix(sessionenv.NormalizeKey(name), "AO_") {
			env = append(env, entry)
		}
	}
	for name, value := range settings {
		env = append(env, name+"="+value)
	}
	return append(env, ownerEnv+"="+owner)
}

// Start runs command in folder and writes its output to log.
func Start(owner, folder, command string, settings map[string]string, log *Log) (*Process, error) {
	cmd := aoprocess.ShellCommandContext(context.Background(), command)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = folder, Environment(owner, settings), log, log
	// A child that left the group can keep the output open after the service ended.
	cmd.WaitDelay = time.Second
	launch, err := previewserver.Launch(cmd)
	if err != nil {
		return nil, err
	}
	p := &Process{Started: time.Now(), Done: make(chan struct{}), owner: owner, launch: launch}
	go func() {
		defer close(p.Done)
		err := launch.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			p.code = exit.ExitCode()
		}
	}()
	return p, nil
}

// Alive reports whether the service's first process still runs.
func (p *Process) Alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.Done:
		return false
	default:
		return true
	}
}

// ExitCode is the code the service ended with, once Done is closed.
func (p *Process) ExitCode() int { return p.code }

// Stop ends the service and everything it started.
func (p *Process) Stop() error {
	if p.Alive() {
		if err := p.launch.Terminate(); err != nil {
			return errors.Errorf("stop service: %w", err)
		}
		if !waitFor(p.Done, stopGrace) {
			if err := p.launch.Kill(); err != nil {
				return errors.Errorf("end service: %w", err)
			}
			if !waitFor(p.Done, killGrace) {
				return errors.New("the service did not stop")
			}
		}
	}
	EndLeftovers(context.Background(), p.owner)
	return nil
}

func waitFor(done <-chan struct{}, limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// EndLeftovers ends the processes of a service that left its group or outlived
// an earlier daemon. It finds none on Windows.
func EndLeftovers(ctx context.Context, owner string) {
	// TaggedPIDs also matches by folder; a service's processes are only known by their mark.
	nowhere := filepath.Join(os.TempDir(), "ao-local-service", owner)
	for _, force := range []bool{false, true} {
		pids, _ := aoprocess.TaggedPIDs(ctx, ownerEnv+"="+owner, nowhere)
		if len(pids) == 0 {
			return
		}
		for _, pid := range pids {
			_ = aoprocess.End(pid, force)
		}
		for range 20 {
			time.Sleep(100 * time.Millisecond)
			if pids, _ = aoprocess.TaggedPIDs(ctx, ownerEnv+"="+owner, nowhere); len(pids) == 0 {
				return
			}
		}
	}
}

// RunOnce runs command to its end, such as an install.
func RunOnce(ctx context.Context, owner, folder, command string, settings map[string]string, log *Log) error {
	cmd := aoprocess.ShellCommandContext(ctx, command)
	aoprocess.ConfigureTreeCancellation(cmd)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = folder, Environment(owner, settings), log, log
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		return nil
	}
	return err
}

var probeClient = &http.Client{
	Timeout:       probeTimeout,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Answers reports whether a service answers on port, at path when one is given.
func Answers(ctx context.Context, port int, path string) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		address := net.JoinHostPort(host, strconv.Itoa(port))
		if path == "" {
			dialer := net.Dialer{Timeout: probeTimeout}
			if conn, err := dialer.DialContext(ctx, "tcp", address); err == nil {
				_ = conn.Close()
				return true
			}
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, http.NoBody)
		if err != nil {
			return false
		}
		req.Host = "localhost:" + strconv.Itoa(port)
		if resp, err := probeClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < http.StatusBadRequest {
				return true
			}
		}
	}
	return false
}

// Reason says in a few words why a service failed, when its output makes it clear.
type Reason struct {
	Code   string
	Detail string
	// Seq is the line that says so.
	Seq int64
}

var reasons = []struct {
	code    string
	pattern *regexp.Regexp
}{
	{"address_taken", regexp.MustCompile(`(?i)EADDRINUSE[^\n]*?:(\d{2,5})\b`)},
	{"address_taken", regexp.MustCompile(`(?i)(?:address already in use|port (\d{2,5}) is (?:already )?in use)`)},
	{"package_missing", regexp.MustCompile(`Cannot find (?:module|package) '([^'./][^']*)'`)},
	{"package_missing", regexp.MustCompile(`No module named '?([\w.]+)'?`)},
	{"package_missing", regexp.MustCompile(`Could not find gem '([^']+)'`)},
	{"file_missing", regexp.MustCompile(`ENOENT: no such file or directory, \w+ '([^']+)'`)},
	{"file_missing", regexp.MustCompile(`No such file or directory: '([^']+)'`)},
	{"setting_missing", regexp.MustCompile(`(?i)(?:missing|required) (?:required )?(?:environment variable|env(?:ironment)? var(?:iable)?)s?:? ['"\x60]?([A-Z][A-Z0-9_]+)`)},
	{"setting_missing", regexp.MustCompile(`(?i:environment variable) ['"\x60]?([A-Z][A-Z0-9_]+)['"\x60]? (?i:is )?(?i:not set|required|missing|not defined)`)},
	{"command_missing", regexp.MustCompile(`(?:sh|bash|zsh)(?:: line)?:? ?\d*: ([^\s:]+): (?:command )?not found`)},
	{"command_missing", regexp.MustCompile(`'([^']+)' is not recognized as an internal or external command`)},
}

// Explain looks for a known reason in a service's output, newest line first.
func Explain(lines []Line) Reason {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-200; i-- {
		for _, reason := range reasons {
			if match := reason.pattern.FindStringSubmatch(lines[i].Text); match != nil {
				return Reason{Code: reason.code, Detail: match[1], Seq: lines[i].Seq}
			}
		}
	}
	return Reason{}
}

// Listeners returns the process on each listening port of this computer.
func Listeners(ctx context.Context) (map[int]int, error) { return aoprocess.Listeners(ctx) }

// FolderOf is the folder a process runs in, or "" when it can't be read.
func FolderOf(ctx context.Context, pid int) string {
	if pid <= 0 {
		return ""
	}
	folder, err := aoprocess.WorkingDir(ctx, pid)
	if err != nil {
		return ""
	}
	return folder
}

// End asks a process the user named to stop.
func End(pid int, force bool) error { return aoprocess.End(pid, force) }
