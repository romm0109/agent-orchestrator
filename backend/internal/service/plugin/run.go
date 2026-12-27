package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// Timings of a running plugin. Variables so tests can shorten them.
var (
	watchEvery   = time.Second
	pingEvery    = time.Minute
	hangLimit    = 10 * time.Minute
	restartDelay = time.Second
)

const (
	maxCrashes  = 3
	crashWindow = 10 * time.Minute
)

// instance is one plugin that is on. Its fields below cancel are guarded by
// Service.mu.
type instance struct {
	rec    domain.PluginRecord
	folder pluginhost.Folder
	log    *logFile
	cancel context.CancelFunc
	done   chan struct{}

	state   State
	reason  string
	process *pluginhost.Process
	parts   []domain.PluginUIPart
}

// sync makes a plugin's process match its folder and what the user approved.
func (s *Service) sync(ctx context.Context, id domain.PluginID, restart bool) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	defer s.changed(domain.PluginChange{Plugin: id})
	rec, ok, err := s.deps.Store.GetPlugin(ctx, id)
	if err != nil {
		return err
	}
	var e entry
	run := false
	if ok && rec.Enabled {
		if e, err = s.find(id); err == nil {
			_, why := s.unusable(e)
			run = why == ""
		}
	}
	if run && rec.ApprovedHash != e.folder.Hash {
		run = rec.ReloadOnSave && rec.ApprovedUses.Covers(e.folder.Manifest.Uses)
		if run {
			rec.ApprovedHash, rec.UpdatedAt = e.folder.Hash, time.Now().UTC()
			if err := s.deps.Store.PutPlugin(ctx, rec); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	current := s.running[id]
	keep := current != nil && run && !restart && current.folder.Hash == e.folder.Hash
	if current != nil && !keep {
		delete(s.running, id)
	}
	s.mu.Unlock()
	if keep {
		return nil
	}
	if current != nil {
		current.cancel()
		<-current.done
	}
	if !run {
		return nil
	}
	log, err := openLog(s.logPath(id))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return log.Close()
	}
	runCtx, cancel := context.WithCancel(s.ctx)
	inst := &instance{rec: rec, folder: e.folder, log: log, cancel: cancel, done: make(chan struct{}), state: StateStarting}
	s.running[id] = inst
	s.done.Go(func() {
		defer close(inst.done)
		defer cancel()
		defer func() { _ = log.Close() }()
		s.supervise(runCtx, inst)
	})
	return nil
}

// supervise keeps one plugin's process running until ctx ends or it crashes
// too often.
func (s *Service) supervise(ctx context.Context, inst *instance) {
	var crashes []time.Time
	for {
		err := s.runOnce(ctx, inst)
		if ctx.Err() != nil {
			inst.log.note("stopped")
			return
		}
		inst.log.note("crashed: %v", err)
		now := time.Now()
		crashes = append(slices.DeleteFunc(crashes, func(at time.Time) bool { return now.Sub(at) > crashWindow }), now)
		if len(crashes) >= maxCrashes {
			inst.log.note("paused after %d crashes", maxCrashes)
			s.set(inst, StatePaused, fmt.Sprintf("it crashed %d times in %d minutes: %s", maxCrashes, int(crashWindow.Minutes()), firstLine(err)), nil)
			return
		}
		s.set(inst, StateStarting, "it crashed: "+firstLine(err), nil)
		select {
		case <-ctx.Done():
		case <-time.After(restartDelay):
		}
	}
}

func firstLine(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

func (s *Service) set(inst *instance, state State, reason string, process *pluginhost.Process) {
	s.mu.Lock()
	inst.state, inst.reason, inst.process = state, reason, process
	s.mu.Unlock()
	s.changed(domain.PluginChange{Plugin: inst.rec.ID})
}

// runOnce runs the approved code from a private copy, so an edit made while it
// runs is never loaded.
func (s *Service) runOnce(ctx context.Context, inst *instance) error {
	node, err := s.deps.Node(ctx)
	if err != nil {
		return err
	}
	code := filepath.Join(s.runDir(inst.rec.ID), "code")
	if err := os.RemoveAll(code); err != nil {
		return errors.Errorf("copy plugin: %w", err)
	}
	if err := inst.folder.Write(code); err != nil {
		return err
	}
	process, err := pluginhost.Start(ctx, pluginhost.Config{
		Node: node, HostDir: s.hostDir, Dir: code, Manifest: inst.folder.Manifest, Uses: inst.rec.ApprovedUses, Log: inst.log,
		Handle: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if strings.HasPrefix(method, "ui.") {
				return s.handleUI(inst, method, params)
			}
			return s.handle(ctx, inst.rec, method, params)
		},
	})
	if err != nil {
		return err
	}
	inst.log.note("started version %s", inst.folder.Manifest.Version)
	s.set(inst, StateOn, "", process)
	defer func() {
		s.mu.Lock()
		inst.parts = nil
		s.mu.Unlock()
		s.set(inst, StateStarting, "", nil)
	}()
	defer process.Stop()
	return watchProcess(ctx, process)
}

func watchProcess(ctx context.Context, process *pluginhost.Process) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-process.Done():
			return process.Err()
		case <-time.After(pingEvery):
		}
		pingCtx, cancel := context.WithTimeout(ctx, hangLimit)
		err := process.Call(pingCtx, "ping", nil, nil)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.Errorf("it did not respond for %s", hangLimit)
		}
	}
}

func (s *Service) handle(ctx context.Context, rec domain.PluginRecord, method string, params json.RawMessage) (any, error) {
	if method == "action" {
		var call pluginhost.ActionCall
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, errors.Errorf("read action: %w", err)
		}
		if err := pluginhost.Allowed(rec.ApprovedUses, call.Name); err != nil {
			return nil, err
		}
		handler := s.actions[call.Name]
		if handler == nil {
			return nil, &pluginhost.CallError{Code: "UNKNOWN_ACTION", Message: fmt.Sprintf("this version of Orchestrator has no action %q", call.Name)}
		}
		return handler(ctx, rec, call.Input)
	}
	return pluginhost.HandleStorage(ctx, storage{s.deps.Store, rec.ID}, method, params)
}

type storage struct {
	store Store
	id    domain.PluginID
}

func (s storage) Get(ctx context.Context, key string) (json.RawMessage, error) {
	value, _, err := s.store.PluginValue(ctx, s.id, key)
	return value, err
}

func (s storage) Set(ctx context.Context, key string, value json.RawMessage) error {
	return s.store.SetPluginValue(ctx, s.id, key, value)
}

func (s storage) Delete(ctx context.Context, key string) error {
	return s.store.DeletePluginValue(ctx, s.id, key)
}

func (s storage) Keys(ctx context.Context) ([]string, error) { return s.store.PluginKeys(ctx, s.id) }

func (s *Service) notifyAction(ctx context.Context, caller domain.PluginRecord, input json.RawMessage) (any, error) {
	in, err := pluginhost.ReadNotify(input)
	if err != nil {
		return nil, err
	}
	session, ok, err := s.deps.Store.GetSession(ctx, in.WorkerID)
	if err != nil {
		return nil, err
	}
	if !ok || !caller.OnFor(session.ProjectID) {
		return nil, &pluginhost.CallError{Code: "WORKER_NOT_FOUND", Message: fmt.Sprintf("there is no worker %q in this plugin's projects", in.WorkerID)}
	}
	return nil, s.deps.Notify(ctx, ports.NotificationIntent{
		Type: domain.NotificationOrchestratorMessage, SessionID: session.ID, ProjectID: session.ProjectID, SessionDisplayName: session.DisplayName,
		SourceKey: "plugin:" + string(caller.ID) + ":notify:" + uuid.NewString(), Title: in.Title, Body: in.Body,
	})
}

// watch starts the plugins that are on, then syncs each one whose folder was
// saved and has settled.
func (s *Service) watch(ctx context.Context) {
	synced, last := map[domain.PluginID]string{}, map[domain.PluginID]string{}
	seenFolders := map[string]savedFolder{}
	for {
		records, err := s.deps.Store.ListPlugins(ctx)
		if err != nil && ctx.Err() == nil {
			s.deps.Log.Warn("list plugins", "err", err)
		}
		paths := map[domain.PluginID]string{}
		if slices.ContainsFunc(records, func(rec domain.PluginRecord) bool { return rec.Enabled }) {
			paths = s.fingerprints(seenFolders)
		}
		for _, rec := range records {
			now, before := paths[rec.ID], last[rec.ID]
			last[rec.ID] = now
			if _, seen := synced[rec.ID]; !rec.Enabled || (seen && (now == synced[rec.ID] || now != before)) {
				continue
			}
			synced[rec.ID] = now
			if err := s.sync(ctx, rec.ID, false); err != nil && ctx.Err() == nil {
				s.deps.Log.Warn("run plugin", "plugin", rec.ID, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(watchEvery):
		}
	}
}

type savedFolder struct {
	fingerprint string
	id          domain.PluginID
}

// fingerprints returns each plugin's fingerprint. It reads a folder's contents
// only when that folder was saved since the last call.
func (s *Service) fingerprints(seen map[string]savedFolder) map[domain.PluginID]string {
	out := map[domain.PluginID]string{}
	dirs, err := os.ReadDir(s.deps.Dir)
	if err != nil {
		return out
	}
	for _, dir := range dirs {
		if strings.HasPrefix(dir.Name(), ".") {
			continue
		}
		path := filepath.Join(s.deps.Dir, dir.Name())
		fingerprint, err := pluginhost.Fingerprint(path)
		if err != nil {
			fingerprint = err.Error()
		}
		saved, ok := seen[path]
		if !ok || saved.fingerprint != fingerprint {
			e := entry{path: path}
			e.folder, e.err = pluginhost.ReadFolder(path)
			saved = savedFolder{fingerprint: fingerprint, id: e.id()}
			seen[path] = saved
		}
		out[saved.id] = fingerprint
	}
	return out
}
