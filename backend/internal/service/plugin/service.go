// Package plugin manages user-written plugins: which ones exist, what the user
// approved, and the process of each one that is on.
package plugin

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// Store keeps what the user decided and what plugins saved.
type Store interface {
	ListPlugins(ctx context.Context) ([]domain.PluginRecord, error)
	GetPlugin(ctx context.Context, id domain.PluginID) (domain.PluginRecord, bool, error)
	PutPlugin(ctx context.Context, rec domain.PluginRecord) error
	DeletePlugin(ctx context.Context, id domain.PluginID) error
	PluginValue(ctx context.Context, id domain.PluginID, key string) (json.RawMessage, bool, error)
	PluginKeys(ctx context.Context, id domain.PluginID) ([]string, error)
	SetPluginValue(ctx context.Context, id domain.PluginID, key string, value json.RawMessage) error
	DeletePluginValue(ctx context.Context, id domain.PluginID, key string) error
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ListPRsBySession(ctx context.Context, id domain.SessionID) ([]domain.PullRequest, error)
	ListWorkerTurns(ctx context.Context) (map[domain.SessionID]domain.WorkerTurn, error)

	PluginFacts(ctx context.Context) (domain.PluginFacts, error)
	PluginSeen(ctx context.Context, id domain.PluginID) (map[string]string, error)
	ResetPluginSeen(ctx context.Context, id domain.PluginID, seen []domain.PluginSeen) error
	RecordPluginEvent(ctx context.Context, id domain.PluginID, seen domain.PluginSeen, workflow *domain.PluginWorkflow) error
	GetPluginWorkflow(ctx context.Context, id string) (domain.PluginWorkflow, bool, error)
	ListOpenPluginWorkflows(ctx context.Context) ([]domain.PluginWorkflow, error)
	ListPluginWorkflows(ctx context.Context, session domain.SessionID) ([]domain.PluginWorkflow, error)
	EndPluginWorkflow(ctx context.Context, id string, state domain.PluginWorkflowState, reason string, at time.Time) (bool, error)
	ReopenPluginWorkflow(ctx context.Context, id, codeHash string, newCode bool, at time.Time) (bool, error)
	GetPluginStep(ctx context.Context, workflow, name string) (domain.PluginStep, bool, error)
	StartPluginStep(ctx context.Context, step domain.PluginStep) error
	EndPluginStep(ctx context.Context, step domain.PluginStep) (bool, error)
	CountPluginSendBacks(ctx context.Context, workflow domain.PluginWorkflow, since time.Time) (int, error)
}

// Workers reaches the user's workers and projects.
type Workers interface {
	// Send messages a worker under the plugin's name. A message that was handed
	// over but not confirmed counts as sent.
	Send(ctx context.Context, id domain.SessionID, message, deliveryID, plugin string) error
	// Sent reports whether a worker got a message whose sending was cut off, and
	// if not, whether sending it again can't deliver it twice.
	Sent(ctx context.Context, worker domain.SessionRecord, deliveryID string) (sent, repeatable bool, err error)
	// Start starts one worker for a request id, however often it is called.
	Start(ctx context.Context, in pluginhost.StartWorkerInput, requestID string) (domain.SessionID, error)
	// Running counts the workers started for request ids with a prefix that are
	// starting, queued or working.
	Running(ctx context.Context, requestPrefix string) (int, error)
	Projects(ctx context.Context) ([]pluginhost.Project, error)
	// List returns the open workers of a project, or of all with "".
	List(ctx context.Context, project domain.ProjectID) ([]pluginhost.Worker, error)
	Get(ctx context.Context, id domain.SessionID) (pluginhost.Worker, error)
}

// Rounds holds a worker's feedback back until its reviews, and the plugins that
// joined them, are done.
type Rounds interface {
	JoinPlugin(ctx context.Context, workflow domain.PluginWorkflow, name, prURL string, again bool) error
	// PluginSendsBack returns false when the message has to be sent on its own.
	PluginSendsBack(ctx context.Context, workflow domain.PluginWorkflow, name, prURL string, open bool) (bool, error)
	ReleasePlugin(ctx context.Context, workflow domain.PluginWorkflow) error
	PluginReview(ctx context.Context, worker domain.SessionID, reviewer, prURL string, since time.Time) (domain.PluginReviewerFact, error)
	WakeRounds()
}

// Deps are what the service needs.
type Deps struct {
	Store Store
	// Dir holds one folder per plugin.
	Dir string
	// RunDir holds the running copies, the host scripts and the logs.
	RunDir     string
	AppVersion string
	// Node finds the Node that ships with the app.
	Node   func(ctx context.Context) (string, error)
	Notify func(ctx context.Context, intent ports.NotificationIntent) error
	// ResolveNotification closes notifications whose question was settled.
	ResolveNotification func(ctx context.Context, resolution ports.NotificationResolution) error
	Workers             Workers
	Rounds              Rounds
	Log                 *slog.Logger
}

// State is what a plugin is doing.
type State string

// The states of a plugin.
const (
	StateOff      State = "off"
	StateStarting State = "starting"
	StateOn       State = "on"
	// StateChanged is a plugin that is on but waits for the user to approve its new code.
	StateChanged State = "changed"
	// StatePaused is a plugin that crashed too often.
	StatePaused State = "paused"
	// StateNeedsUpdate is a plugin that needs a newer app.
	StateNeedsUpdate State = "needs_update"
	// StateBroken is a folder that holds no usable plugin.
	StateBroken State = "broken"
)

// Plugin is one plugin as the user sees it.
type Plugin struct {
	Manifest pluginhost.Manifest
	Record   domain.PluginRecord
	State    State
	// Reason explains any state but on, starting and off.
	Reason string
	Hash   string
	Path   string
}

// Service runs the user's plugins.
type Service struct {
	deps    Deps
	hostDir string

	// changeMu lets one change at a time start, stop or replace plugins.
	changeMu sync.Mutex
	mu       sync.Mutex
	running  map[domain.PluginID]*instance
	closed   bool
	// startMu counts and starts one plugin worker at a time.
	startMu sync.Mutex

	// flowMu guards flows. Take mu first when both are needed.
	flowMu      sync.Mutex
	flows       map[string]*flow
	wake        chan struct{}
	changesMu   sync.Mutex
	subscribers map[chan domain.PluginChange]struct{}

	ctx    context.Context
	cancel context.CancelFunc
	done   sync.WaitGroup
}

// New builds the service. Nothing runs until Start.
func New(deps Deps) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		deps: deps, hostDir: filepath.Join(deps.RunDir, "host"),
		running: map[domain.PluginID]*instance{}, flows: map[string]*flow{}, wake: make(chan struct{}, 1),
		subscribers: map[chan domain.PluginChange]struct{}{}, ctx: ctx, cancel: cancel,
	}
	return s
}

// Start runs the plugins that are on and watches their folders for changes.
func (s *Service) Start() error {
	if err := os.MkdirAll(s.deps.Dir, 0o700); err != nil {
		return errors.Errorf("create plugins folder: %w", err)
	}
	if err := pluginhost.WriteHost(s.hostDir); err != nil {
		return err
	}
	if err := s.cancelOrphans(s.ctx); err != nil {
		return err
	}
	s.done.Go(func() { s.watch(s.ctx) })
	s.done.Go(func() { s.scanWorkflows(s.ctx) })
	return nil
}

// Close stops every plugin.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.done.Wait()
}

// Call asks a running plugin's host for something.
func (s *Service) Call(ctx context.Context, id domain.PluginID, method string, params, out any) error {
	s.mu.Lock()
	inst := s.running[id]
	var process *pluginhost.Process
	if inst != nil {
		process = inst.process
	}
	s.mu.Unlock()
	if process == nil {
		return apierr.Conflict("PLUGIN_NOT_RUNNING", "This plugin is not running", nil)
	}
	return process.Call(ctx, method, params, out)
}

type entry struct {
	path   string
	folder pluginhost.Folder
	err    error
}

func (e entry) id() domain.PluginID {
	if pluginhost.ValidID(e.folder.Manifest.ID) {
		return e.folder.Manifest.ID
	}
	return domain.PluginID(filepath.Base(e.path))
}

func (s *Service) entries() ([]entry, error) {
	dirs, err := os.ReadDir(s.deps.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Errorf("list plugins: %w", err)
	}
	var out []entry
	for _, dir := range dirs {
		if strings.HasPrefix(dir.Name(), ".") {
			continue
		}
		path := filepath.Join(s.deps.Dir, dir.Name())
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			continue
		}
		e := entry{path: path}
		e.folder, e.err = pluginhost.ReadFolder(path)
		if i := slices.IndexFunc(out, func(other entry) bool { return other.id() == e.id() }); i >= 0 {
			out[i].err = errors.Errorf("%s and %s have the same id", filepath.Base(out[i].path), filepath.Base(path))
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Service) find(id domain.PluginID) (entry, error) {
	entries, err := s.entries()
	if err != nil {
		return entry{}, err
	}
	i := slices.IndexFunc(entries, func(e entry) bool { return e.id() == id })
	if i < 0 {
		return entry{}, apierr.NotFound("PLUGIN_NOT_FOUND", fmt.Sprintf("There is no plugin %q", id))
	}
	return entries[i], nil
}

// unusable says why a plugin's folder can't run, or "".
func (s *Service) unusable(e entry) (State, string) {
	if e.err != nil {
		return StateBroken, e.err.Error()
	}
	if why := e.folder.Manifest.NeedsNewerApp(s.deps.AppVersion); why != "" {
		return StateNeedsUpdate, why
	}
	if len(e.folder.Problems) > 0 {
		return StateBroken, e.folder.Problems[0].String()
	}
	return "", ""
}

func (s *Service) view(e entry, rec domain.PluginRecord) Plugin {
	rec.ID = e.id()
	p := Plugin{Manifest: e.folder.Manifest, Record: rec, State: StateOff, Hash: e.folder.Hash, Path: e.path}
	if state, why := s.unusable(e); state != "" {
		p.State, p.Reason = state, why
		return p
	}
	if !rec.Enabled {
		return p
	}
	if rec.ApprovedHash != e.folder.Hash && !rec.ReloadOnSave {
		p.State, p.Reason = StateChanged, "its code changed since you approved it"
		return p
	}
	if !rec.ApprovedUses.Covers(e.folder.Manifest.Uses) {
		p.State, p.Reason = StateChanged, "it now uses more than you approved"
		return p
	}
	p.State = StateStarting
	s.mu.Lock()
	defer s.mu.Unlock()
	if inst := s.running[rec.ID]; inst != nil {
		p.State, p.Reason = inst.state, inst.reason
	}
	return p
}

// List returns every plugin in the plugins folder.
func (s *Service) List(ctx context.Context) ([]Plugin, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	records, err := s.deps.Store.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Plugin, 0, len(entries))
	for _, e := range entries {
		var rec domain.PluginRecord
		if i := slices.IndexFunc(records, func(r domain.PluginRecord) bool { return r.ID == e.id() }); i >= 0 {
			rec = records[i]
		}
		out = append(out, s.view(e, rec))
	}
	return out, nil
}

// Get returns one plugin.
func (s *Service) Get(ctx context.Context, id domain.PluginID) (Plugin, error) {
	e, err := s.find(id)
	if err != nil {
		return Plugin{}, err
	}
	rec, _, err := s.deps.Store.GetPlugin(ctx, id)
	if err != nil {
		return Plugin{}, err
	}
	return s.view(e, rec), nil
}

// Runtime is what running a plugin outside the daemon needs.
type Runtime struct {
	Node    string
	HostDir string
}

// Runtime finds the Node and the host scripts, for `ao plugin test`.
func (s *Service) Runtime(ctx context.Context) (Runtime, error) {
	node, err := s.deps.Node(ctx)
	if err != nil {
		return Runtime{}, apierr.Unavailable("PLUGIN_RUNTIME_MISSING", "The Node that ships with PullCrew was not found: "+err.Error())
	}
	return Runtime{Node: node, HostDir: s.hostDir}, nil
}

// Check finds mistakes in the plugin at path without running it.
func (s *Service) Check(ctx context.Context, path string) (pluginhost.Manifest, []pluginhost.Problem, error) {
	folder, err := readFolder(path)
	if err != nil {
		return pluginhost.Manifest{}, nil, err
	}
	problems, err := s.check(ctx, path, folder)
	return folder.Manifest, problems, err
}

func (s *Service) check(ctx context.Context, path string, folder pluginhost.Folder) ([]pluginhost.Problem, error) {
	runtime, err := s.Runtime(ctx)
	if err != nil {
		return nil, err
	}
	problems, err := pluginhost.Check(ctx, runtime.Node, runtime.HostDir, path, folder)
	if err != nil {
		return nil, err
	}
	if why := folder.Manifest.NeedsNewerApp(s.deps.AppVersion); why != "" {
		problems = append(problems, pluginhost.Problem{File: pluginhost.ManifestFile, Message: why})
	}
	return problems, nil
}

func readFolder(path string) (pluginhost.Folder, error) {
	if !filepath.IsAbs(path) {
		return pluginhost.Folder{}, apierr.Invalid("PLUGIN_PATH_INVALID", "The plugin's folder must be a full path", nil)
	}
	folder, err := pluginhost.ReadFolder(path)
	if err != nil {
		return pluginhost.Folder{}, apierr.Invalid("PLUGIN_UNREADABLE", err.Error(), nil)
	}
	return folder, nil
}

// Add copies the plugin at path into the plugins folder. A new plugin is off,
// and new code of one that is on waits for approval. asker is the agent session
// that adds it, or "" for the user.
func (s *Service) Add(ctx context.Context, path string, asker domain.SessionID) (Plugin, error) {
	folder, err := readFolder(path)
	if err != nil {
		return Plugin{}, err
	}
	problems, err := s.check(ctx, path, folder)
	if err != nil {
		return Plugin{}, err
	}
	if len(problems) > 0 {
		lines := make([]string, len(problems))
		for i, problem := range problems {
			lines[i] = problem.String()
		}
		return Plugin{}, apierr.Invalid("PLUGIN_HAS_PROBLEMS", "Fix these problems first:\n"+strings.Join(lines, "\n"), nil)
	}
	id := folder.Manifest.ID
	if err := s.replace(id, folder); err != nil {
		return Plugin{}, err
	}
	if err := s.sync(ctx, id, false); err != nil {
		return Plugin{}, err
	}
	s.changed(domain.PluginChange{Plugin: id})
	plugin, err := s.Get(ctx, id)
	if err != nil {
		return Plugin{}, err
	}
	if asker != "" && (plugin.State == StateOff || plugin.State == StateChanged) {
		s.tell(ctx, asker, plugin, "added", "New plugin: ", "New code for plugin: ")
	}
	return plugin, nil
}

func (s *Service) replace(id domain.PluginID, folder pluginhost.Folder) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	target := filepath.Join(s.deps.Dir, string(id))
	if old, err := s.find(id); err == nil {
		if old.folder.Hash == folder.Hash {
			return nil
		}
		target = old.path
	}
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return apierr.Conflict("PLUGIN_LINKED", "This plugin's folder is a link. Edit the files it points to instead.", nil)
	}
	staging, err := os.MkdirTemp(s.deps.Dir, ".add-")
	if err != nil {
		return errors.Errorf("add plugin: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := folder.Write(filepath.Join(staging, "new")); err != nil {
		return err
	}
	if err := os.Rename(target, filepath.Join(staging, "old")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Errorf("replace plugin: %w", err)
	}
	if err := os.Rename(filepath.Join(staging, "new"), target); err != nil {
		_ = os.Rename(filepath.Join(staging, "old"), target)
		return errors.Errorf("add plugin: %w", err)
	}
	return nil
}

// Approval is what the user chose when turning a plugin on.
type Approval struct {
	// Hash is the code the user was shown.
	Hash         string
	AllProjects  bool
	ProjectIDs   []domain.ProjectID
	ReloadOnSave bool
}

// TurnOn approves a plugin's current code and runs it.
func (s *Service) TurnOn(ctx context.Context, id domain.PluginID, approval Approval) (Plugin, error) {
	e, err := s.find(id)
	if err != nil {
		return Plugin{}, err
	}
	if _, why := s.unusable(e); why != "" {
		return Plugin{}, apierr.Conflict("PLUGIN_UNUSABLE", "This plugin can't run: "+why, nil)
	}
	if approval.Hash != e.folder.Hash {
		return Plugin{}, apierr.Conflict("PLUGIN_CHANGED", "This plugin's code changed while you were looking at it. Check it again.", nil)
	}
	if !approval.AllProjects && len(approval.ProjectIDs) == 0 {
		return Plugin{}, apierr.Invalid("PLUGIN_PROJECTS_REQUIRED", "Choose all projects or at least one", nil)
	}
	for _, project := range approval.ProjectIDs {
		if _, ok, err := s.deps.Store.GetProject(ctx, string(project)); err != nil {
			return Plugin{}, err
		} else if !ok {
			return Plugin{}, apierr.NotFound("PROJECT_NOT_FOUND", fmt.Sprintf("There is no project %q", project))
		}
	}
	rec := domain.PluginRecord{
		ID: id, Enabled: true, ApprovedHash: e.folder.Hash, ApprovedUses: e.folder.Manifest.Uses,
		AllProjects: approval.AllProjects, ProjectIDs: approval.ProjectIDs, ReloadOnSave: approval.ReloadOnSave, UpdatedAt: time.Now().UTC(),
	}
	before, _, err := s.deps.Store.GetPlugin(ctx, id)
	if err != nil {
		return Plugin{}, err
	}
	if !before.Enabled || !sameProjects(before, rec) {
		if err := s.baseline(ctx, id); err != nil {
			return Plugin{}, err
		}
	}
	if err := s.deps.Store.PutPlugin(ctx, rec); err != nil {
		return Plugin{}, err
	}
	if err := s.sync(ctx, id, true); err != nil {
		return Plugin{}, err
	}
	return s.Get(ctx, id)
}

func sameProjects(a, b domain.PluginRecord) bool {
	return a.AllProjects == b.AllProjects && (a.AllProjects || slices.Equal(slices.Sorted(slices.Values(a.ProjectIDs)), slices.Sorted(slices.Values(b.ProjectIDs))))
}

// AskToTurnOn tells the user that an agent wants a plugin turned on.
func (s *Service) AskToTurnOn(ctx context.Context, id domain.PluginID, asker domain.SessionID) (Plugin, error) {
	plugin, err := s.Get(ctx, id)
	if err != nil {
		return Plugin{}, err
	}
	switch plugin.State {
	case StateOff, StateChanged, StatePaused:
		s.tell(ctx, asker, plugin, "ask", "Turn on plugin: ", "Approve new code for plugin: ")
	case StateBroken, StateNeedsUpdate:
		return Plugin{}, apierr.Conflict("PLUGIN_UNUSABLE", "This plugin can't run: "+plugin.Reason, nil)
	}
	return plugin, nil
}

func (s *Service) tell(ctx context.Context, asker domain.SessionID, plugin Plugin, why, title, changedTitle string) {
	if plugin.State == StateChanged {
		title = changedTitle
	}
	session, ok, err := s.deps.Store.GetSession(ctx, asker)
	if err != nil || !ok {
		s.deps.Log.Warn("plugin notification has no session", "plugin", plugin.Record.ID, "session", asker, "err", err)
		return
	}
	m := plugin.Manifest
	body := strings.TrimSpace(cmp.Or(m.Description, "It has no description.")) + " Uses: " + UsesText(m.Uses) +
		". To turn it on, run this in your own terminal: ao plugin on " + string(m.ID)
	if err := s.deps.Notify(ctx, ports.NotificationIntent{
		Type: domain.NotificationOrchestratorMessage, SessionID: asker, ProjectID: session.ProjectID, SessionDisplayName: session.DisplayName,
		SourceKey: strings.Join([]string{"plugin", string(m.ID), why, plugin.Hash}, ":"), Title: title + m.Name, Body: body,
	}); err != nil {
		s.deps.Log.Warn("plugin notification failed", "plugin", m.ID, "err", err)
	}
}

// UsesText lists what a plugin uses in one line.
func UsesText(uses domain.PluginUses) string {
	all := slices.Concat(uses.Events, uses.Actions, uses.UI)
	if len(all) == 0 {
		return "nothing"
	}
	return strings.Join(all, ", ")
}

// TurnOff stops a plugin and keeps its data.
func (s *Service) TurnOff(ctx context.Context, id domain.PluginID) (Plugin, error) {
	plugin, err := s.Get(ctx, id)
	if err != nil {
		return Plugin{}, err
	}
	if plugin.Record.Enabled {
		if err := s.disable(ctx, plugin.Record); err != nil {
			return Plugin{}, err
		}
	}
	return s.Get(ctx, id)
}

// TurnOffAll stops every plugin.
func (s *Service) TurnOffAll(ctx context.Context) error {
	records, err := s.deps.Store.ListPlugins(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, rec := range records {
		if rec.Enabled {
			failed = append(failed, s.disable(ctx, rec))
		}
	}
	return errors.Join(failed...)
}

func (s *Service) disable(ctx context.Context, rec domain.PluginRecord) error {
	rec.Enabled, rec.UpdatedAt = false, time.Now().UTC()
	if err := s.deps.Store.PutPlugin(ctx, rec); err != nil {
		return err
	}
	return s.sync(ctx, rec.ID, false)
}

// Reload restarts a plugin that is on, from its approved code. It never
// approves changed code.
func (s *Service) Reload(ctx context.Context, id domain.PluginID) (Plugin, error) {
	if err := s.sync(ctx, id, true); err != nil {
		return Plugin{}, err
	}
	return s.Get(ctx, id)
}

// Remove deletes a plugin with its data and log.
func (s *Service) Remove(ctx context.Context, id domain.PluginID) error {
	e, err := s.find(id)
	if err != nil {
		return err
	}
	rec, ok, err := s.deps.Store.GetPlugin(ctx, id)
	if err != nil {
		return err
	}
	if ok && rec.Enabled {
		if err := s.disable(ctx, rec); err != nil {
			return err
		}
	}
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	if err := os.RemoveAll(e.path); err != nil {
		return errors.Errorf("remove plugin: %w", err)
	}
	if err := s.deps.Store.DeletePlugin(ctx, id); err != nil {
		return err
	}
	if err := os.RemoveAll(s.runDir(id)); err != nil {
		return errors.Errorf("remove plugin: %w", err)
	}
	s.changed(domain.PluginChange{Plugin: id})
	return nil
}

func (s *Service) runDir(id domain.PluginID) string {
	return filepath.Join(s.deps.RunDir, "plugins", string(id))
}
