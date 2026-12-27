package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// The worker limit (ProjectConfig.MaxWorkers): work that does not fit waits in worker_queue, and messages a person sends never wait.

const (
	workerQueueTick = 2 * time.Second
	// A place is held for these long until the worker's own activity shows it working.
	workerStartGrace = 2 * time.Minute
	workerInputGrace = time.Minute
	// Covers the ask to continue, which the resume sweep sends a minute after the start.
	workerResumeGrace = 3 * time.Minute
	// How long a worker stays idle after a turn too short to observe before its place is free.
	workerSettleGrace     = 20 * time.Second
	workerQueueRetryDelay = 10 * time.Second
)

type workerQueueStore interface {
	EnqueueWorker(ctx context.Context, item domain.WorkerQueueItem) (bool, error)
	UpdateWorkerQueueItem(ctx context.Context, item domain.WorkerQueueItem) error
	DeleteWorkerQueueItem(ctx context.Context, id domain.SessionID) error
	GetWorkerQueueItem(ctx context.Context, id domain.SessionID) (domain.WorkerQueueItem, bool, error)
	ListWorkerQueue(ctx context.Context) ([]domain.WorkerQueueItem, error)
	ListBusyWorkers(ctx context.Context, project domain.ProjectID) ([]domain.SessionID, error)
}

type queuedWorkerStart struct {
	Config ports.SpawnConfig
	// Messages were sent to a terminal worker while it waited; they follow its prompt.
	Messages []string `json:",omitempty"`
}

type queuedWorkerInput struct {
	// Release starts a turn with the messages parked in the Chat queue.
	Release  bool               `json:",omitempty"`
	Messages []heldWorkerPrompt `json:",omitempty"`
}

type heldWorkerPrompt struct {
	Text            string
	ClientMessageID string
	Options         ports.MessageDeliveryOptions
}

// workerPlaces holds places promised to sessions whose own row does not show them working yet.
type workerPlaces struct {
	mu      sync.Mutex
	grants  map[domain.SessionID]*workerGrant
	unbound map[domain.ProjectID]int
	retryAt map[domain.SessionID]time.Time
	// resumeHeld is when the limit last held a resume after a quit; a resumeFailed one no longer holds a place.
	resumeHeld   map[domain.SessionID]time.Time
	resumeFailed map[domain.SessionID]bool
	wake         chan struct{}
	flush        func(context.Context, domain.SessionID) error
}

type workerGrant struct {
	project domain.ProjectID
	at      time.Time
	until   time.Time
	// inFlight has no deadline: a launch or delivery is running.
	inFlight bool
	// touched keeps the queue entry after an in-flight delivery: more was added.
	touched bool
}

func newWorkerPlaces() *workerPlaces {
	return &workerPlaces{
		grants:       make(map[domain.SessionID]*workerGrant),
		unbound:      make(map[domain.ProjectID]int),
		retryAt:      make(map[domain.SessionID]time.Time),
		resumeHeld:   make(map[domain.SessionID]time.Time),
		resumeFailed: make(map[domain.SessionID]bool),
		wake:         make(chan struct{}, 1),
	}
}

type queuedStartKey struct{}

// queuedStartFrom returns the existing row a queued worker is launched into.
func queuedStartFrom(ctx context.Context) *domain.SessionRecord {
	rec, _ := ctx.Value(queuedStartKey{}).(*domain.SessionRecord)
	return rec
}

type workerPlaceHeldKey struct{}

// SetWorkerFeedbackFlush wires how lifecycle feedback the limit held is sent.
func (m *Manager) SetWorkerFeedbackFlush(flush func(context.Context, domain.SessionID) error) {
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	m.places.flush = flush
}

func (m *Manager) wakeWorkerQueue() {
	select {
	case m.places.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) workerLimit(ctx context.Context, project domain.ProjectID) (workerQueueStore, int, error) {
	store, ok := m.store.(workerQueueStore)
	if !ok || project == "" {
		return nil, 0, nil
	}
	rec, found, err := m.store.GetProject(ctx, string(project))
	if err != nil || !found {
		return store, 0, err
	}
	return store, rec.Config.MaxWorkers, nil
}

// freeWorkerPlaces requires places.mu.
func (m *Manager) freeWorkerPlaces(ctx context.Context, store workerQueueStore, project domain.ProjectID, limit int) (int, map[domain.SessionID]bool, error) {
	ids, err := store.ListBusyWorkers(ctx, project)
	if err != nil {
		return 0, nil, err
	}
	busy := make(map[domain.SessionID]bool, len(ids))
	for _, id := range ids {
		busy[id] = true
	}
	now := m.clock()
	for id, grant := range m.places.grants {
		if grant.project != project {
			continue
		}
		if !grant.inFlight {
			if busy[id] || now.After(grant.until) {
				delete(m.places.grants, id)
				continue
			}
			rec, found, err := m.store.GetSession(ctx, id)
			if err != nil {
				return 0, nil, err
			}
			settled := rec.Activity.State != domain.ActivityActive && rec.Activity.LastActivityAt.After(grant.at) &&
				now.Sub(rec.Activity.LastActivityAt) > workerSettleGrace
			if !found || rec.IsTerminated || settled {
				delete(m.places.grants, id)
				continue
			}
		}
		busy[id] = true
	}
	return limit - len(busy) - m.places.unbound[project], busy, nil
}

// grantWorkerPlace requires places.mu; grace 0 holds the place until the caller settles it.
func (m *Manager) grantWorkerPlace(id domain.SessionID, project domain.ProjectID, grace time.Duration) {
	now := m.clock()
	m.places.grants[id] = &workerGrant{project: project, at: now, until: now.Add(grace), inFlight: grace == 0}
}

func (m *Manager) projectHasWaiting(ctx context.Context, store workerQueueStore, project domain.ProjectID) (bool, error) {
	items, err := store.ListWorkerQueue(ctx)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if item.ProjectID == project && !m.dockerStartHeld(ctx, item.SessionID) {
			return true, nil
		}
	}
	return false, nil
}

// workerPlaceOpen requires places.mu. New work goes after everything waiting and after pending resumes.
func (m *Manager) workerPlaceOpen(ctx context.Context, store workerQueueStore, project domain.ProjectID, limit int) (bool, error) {
	if waiting, err := m.projectHasWaiting(ctx, store, project); err != nil || waiting {
		return false, err
	}
	free, busy, err := m.freeWorkerPlaces(ctx, store, project, limit)
	if err != nil {
		return false, err
	}
	return free-m.pendingWorkerResumes(ctx, project, busy) > 0, nil
}

type workerStartPlace struct {
	m       *Manager
	project domain.ProjectID
	id      domain.SessionID
}

// canQueueStart is false for starts that continue existing work.
func (m *Manager) canQueueStart(cfg ports.SpawnConfig) bool {
	_, ok := m.store.(workerQueueStore)
	return ok && cfg.Kind == domain.KindWorker && cfg.ProjectID != "" && cfg.Fork == nil && cfg.Transfer == nil && cfg.BeforeStart == nil
}

// admitWorkerStart returns a nil place with hold false when no limit applies.
func (m *Manager) admitWorkerStart(ctx context.Context, cfg ports.SpawnConfig, limit int) (place *workerStartPlace, hold bool, err error) {
	if limit <= 0 || !m.canQueueStart(cfg) {
		return nil, false, nil
	}
	store, _ := m.store.(workerQueueStore)
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	open, err := m.workerPlaceOpen(ctx, store, cfg.ProjectID, limit)
	if err != nil {
		return nil, false, err
	}
	if !open {
		return nil, true, nil
	}
	m.places.unbound[cfg.ProjectID]++
	return &workerStartPlace{m: m, project: cfg.ProjectID}, false, nil
}

func (p *workerStartPlace) bind(id domain.SessionID) {
	if p == nil || p.id != "" {
		return
	}
	p.m.places.mu.Lock()
	defer p.m.places.mu.Unlock()
	p.id = id
	p.m.places.unbound[p.project]--
	p.m.grantWorkerPlace(id, p.project, 0)
}

func (p *workerStartPlace) finish(started bool) {
	if p == nil {
		return
	}
	p.m.places.mu.Lock()
	defer p.m.places.mu.Unlock()
	switch {
	case p.id == "":
		p.m.places.unbound[p.project]--
	case started:
		p.m.grantWorkerPlace(p.id, p.project, workerStartGrace)
	default:
		delete(p.m.places.grants, p.id)
	}
	p.m.wakeWorkerQueue()
}

// holdWorkerStart stores a Chat worker's opening prompt now, so its conversation already shows it.
func (m *Manager) holdWorkerStart(ctx context.Context, cfg ports.SpawnConfig, rec domain.SessionRecord, prompt string) error {
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return errors.New("worker queue is unavailable")
	}
	for i, attachment := range cfg.Attachments {
		if err := m.attachments.PutCanonicalSource(ctx, rec.ID, spawnAttachmentName(i, attachment), attachmentSource(attachment)); err != nil {
			return err
		}
	}
	if m.provisionObserver != nil {
		m.provisionObserver(ctx, rec, domain.SessionProvisionProvisioning, nil)
	}
	if cfg.RequestedMode == domain.SessionModeChat && prompt != "" {
		if _, err := m.chat.QueueChatPrompt(ctx, rec.ID, prompt, automationPromptSender(cfg)); err != nil {
			return err
		}
	}
	if cfg.AutomationRunID != nil {
		if err := m.markAutomationLaunchCompleted(ctx, rec.ID); err != nil {
			return err
		}
	}
	if cfg.ClientRequestID != "" {
		if err := m.store.CommitClientRequestSession(ctx, rec.ID); err != nil {
			return err
		}
	}
	cfg.ClientRequestID, cfg.ClientRequestHash, cfg.TaskPreparation = "", "", ""
	files := make([]ports.SpawnAttachment, len(cfg.Attachments))
	for i, attachment := range cfg.Attachments {
		files[i].Ext = attachment.Ext
	}
	cfg.Attachments = files
	payload, err := json.Marshal(queuedWorkerStart{Config: cfg})
	if err != nil {
		return errors.Errorf("save waiting worker: %w", err)
	}
	if _, err := store.EnqueueWorker(ctx, domain.WorkerQueueItem{
		SessionID: rec.ID, ProjectID: rec.ProjectID, Kind: domain.WorkerQueueStart,
		Payload: string(payload), EnqueuedAt: m.clock(),
	}); err != nil {
		return err
	}
	m.logger.Info("the new worker's start is queued", "sessionID", rec.ID, "project", rec.ProjectID)
	m.wakeWorkerQueue()
	return nil
}

// AdmitAutomaticInput queues the session when it reports false; the input is asked for again once it has a place.
func (m *Manager) AdmitAutomaticInput(ctx context.Context, id domain.SessionID, release bool) bool {
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil {
		return false
	}
	if !found {
		return true
	}
	admitted, err := m.tryWorkerPlace(ctx, rec)
	if err == nil && !admitted {
		err = m.queueWorkerInput(ctx, rec, func(in *queuedWorkerInput) { in.Release = in.Release || release })
	}
	if err != nil {
		m.logger.Warn("worker limit: automatic input held back", "sessionID", id, "error", err)
		return false
	}
	return admitted
}

func (m *Manager) tryWorkerPlace(ctx context.Context, rec domain.SessionRecord) (bool, error) {
	if ctx.Value(workerPlaceHeldKey{}) != nil || rec.Kind != domain.KindWorker || rec.IsTerminated ||
		rec.IsTaskPreparation || rec.ProvisionState.WithDefault() != domain.SessionProvisionReady ||
		rec.Activity.State == domain.ActivityActive || rec.Activity.State == domain.ActivityExited {
		return true, nil
	}
	store, limit, err := m.workerLimit(ctx, rec.ProjectID)
	if err != nil || limit <= 0 {
		return err == nil, err
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	if grant := m.places.grants[rec.ID]; grant != nil && (grant.inFlight || !m.clock().After(grant.until)) {
		return true, nil
	}
	open, err := m.workerPlaceOpen(ctx, store, rec.ProjectID, limit)
	if err != nil || !open {
		return false, err
	}
	m.grantWorkerPlace(rec.ID, rec.ProjectID, workerInputGrace)
	return true, nil
}

func (m *Manager) queueWorkerInput(ctx context.Context, rec domain.SessionRecord, add func(*queuedWorkerInput)) error {
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return errors.New("worker queue is unavailable")
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	item, found, err := store.GetWorkerQueueItem(ctx, rec.ID)
	if err != nil {
		return err
	}
	if found && item.Kind != domain.WorkerQueueMessage {
		return errors.Errorf("hold input for %s: %w", rec.ID, ErrStartupPending)
	}
	var input queuedWorkerInput
	if found {
		if err := json.Unmarshal([]byte(item.Payload), &input); err != nil {
			return errors.Errorf("read held input for %s: %w", rec.ID, err)
		}
	}
	add(&input)
	payload, err := json.Marshal(input)
	if err != nil {
		return errors.Errorf("save held input for %s: %w", rec.ID, err)
	}
	if grant := m.places.grants[rec.ID]; grant != nil {
		grant.touched = true
	}
	if found {
		if item.Payload == string(payload) {
			return nil
		}
		item.Payload = string(payload)
		return store.UpdateWorkerQueueItem(ctx, item)
	}
	_, err = store.EnqueueWorker(ctx, domain.WorkerQueueItem{
		SessionID: rec.ID, ProjectID: rec.ProjectID, Kind: domain.WorkerQueueMessage,
		Payload: string(payload), EnqueuedAt: m.clock(),
	})
	m.wakeWorkerQueue()
	return err
}

// automaticInput reports a message no person sent themselves.
func automaticInput(ctx context.Context, options ports.MessageDeliveryOptions) bool {
	return !options.AuthoredByUser && (options.Automatic || options.SenderSessionID != "" || caller.From(ctx) != "")
}

// holdWorkerMessage reports held when the message is saved and needs no further delivery.
func (m *Manager) holdWorkerMessage(ctx context.Context, id domain.SessionID, message, clientMessageID string, options ports.MessageDeliveryOptions) (held bool, err error) {
	// A parked message only joins the Chat queue; its release is admitted instead.
	if _, ok := m.store.(workerQueueStore); !ok || ctx.Value(workerPlaceHeldKey{}) != nil || ports.ParkedFromContext(ctx) || strings.TrimSpace(message) == "" {
		return false, nil
	}
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil || !found || rec.Kind != domain.KindWorker || rec.IsTerminated {
		return false, err
	}
	chat := domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeChat
	automatic := automaticInput(ctx, options)
	if rec.ProvisionState.IsProvisioning() {
		waiting, err := m.addToWaitingStart(ctx, id, message, chat)
		if err != nil || !waiting {
			return false, err
		}
		if chat {
			if _, _, err := m.sendChat(ctx, id, message, clientMessageID, options); err != nil {
				return false, err
			}
		}
		if !automatic {
			m.StartWaitingWorker(id)
		}
		return true, nil
	}
	if !automatic {
		return false, nil
	}
	admitted, err := m.tryWorkerPlace(ctx, rec)
	if err != nil || admitted {
		return false, err
	}
	if chat {
		// Parked first: a place could free before the release is owed.
		if _, _, err := m.sendChat(ports.WithParked(ctx), id, message, clientMessageID, options); err != nil {
			return false, err
		}
		return true, m.queueWorkerInput(ctx, rec, func(in *queuedWorkerInput) { in.Release = true })
	}
	return true, m.queueWorkerInput(ctx, rec, func(in *queuedWorkerInput) {
		in.Messages = append(in.Messages, heldWorkerPrompt{Text: message, ClientMessageID: clientMessageID, Options: options})
	})
}

// addToWaitingStart reports whether id still waits, and adds the message to a terminal worker's first prompt.
func (m *Manager) addToWaitingStart(ctx context.Context, id domain.SessionID, message string, chat bool) (bool, error) {
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return false, nil
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	item, found, err := store.GetWorkerQueueItem(ctx, id)
	if err != nil || !found || item.Failed || item.Kind != domain.WorkerQueueStart || m.places.grants[id] != nil {
		return false, err
	}
	if chat {
		return true, nil
	}
	var start queuedWorkerStart
	if err := json.Unmarshal([]byte(item.Payload), &start); err != nil {
		return false, errors.Errorf("read waiting worker %s: %w", id, err)
	}
	start.Messages = append(start.Messages, message)
	payload, err := json.Marshal(start)
	if err != nil {
		return false, errors.Errorf("save waiting worker %s: %w", id, err)
	}
	item.Payload = string(payload)
	return true, store.UpdateWorkerQueueItem(ctx, item)
}

// StartWaitingWorker launches a waiting worker whatever the limit: a person wrote to it.
func (m *Manager) StartWaitingWorker(id domain.SessionID) {
	ctx := m.backgroundContext
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return
	}
	m.places.mu.Lock()
	item, found, err := store.GetWorkerQueueItem(ctx, id)
	if err != nil || !found || item.Failed || item.Kind != domain.WorkerQueueStart || m.places.grants[id] != nil {
		m.places.mu.Unlock()
		if err != nil {
			m.logger.Warn("worker queue: start now", "sessionID", id, "error", err)
		}
		return
	}
	m.grantWorkerPlace(id, item.ProjectID, 0)
	m.places.mu.Unlock()
	m.runInBackground(func() { m.launchQueuedWorker(ctx, store, item) })
}

// RunWorkerQueue must run after the startup reconcile, which settles who is still working.
func (m *Manager) RunWorkerQueue(ctx context.Context) {
	m.backgroundWorkers.Add(1)
	defer m.backgroundWorkers.Done()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.places.wake:
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		waiting, err := m.dispatchWorkerQueue(ctx)
		if err != nil && ctx.Err() == nil {
			m.logger.Warn("worker queue", "error", err)
		}
		if waiting || err != nil {
			timer.Reset(workerQueueTick)
		} else {
			timer.Stop()
		}
	}
}

// dispatchWorkerQueue reports whether anything is still queued.
func (m *Manager) dispatchWorkerQueue(ctx context.Context) (bool, error) {
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return false, nil
	}
	items, err := store.ListWorkerQueue(ctx)
	if err != nil {
		return true, err
	}
	var errs []error
	// A place that frees during this pass belongs to the older item that just found none.
	full := make(map[domain.ProjectID]bool)
	for _, item := range items {
		if ready, err := m.claimQueuedPlace(ctx, store, item, full); err != nil {
			errs = append(errs, err)
		} else if ready {
			m.runInBackground(func() {
				if item.Kind == domain.WorkerQueueStart {
					m.launchQueuedWorker(m.backgroundContext, store, item)
				} else {
					m.deliverQueuedInput(m.backgroundContext, store, item)
				}
			})
		}
	}
	return len(items) > 0, errors.Join(errs...)
}

func (m *Manager) claimQueuedPlace(ctx context.Context, store workerQueueStore, item domain.WorkerQueueItem, full map[domain.ProjectID]bool) (bool, error) {
	_, limit, err := m.workerLimit(ctx, item.ProjectID)
	if err != nil {
		return false, err
	}
	rec, found, err := m.store.GetSession(ctx, item.SessionID)
	if err != nil || !found {
		return false, err
	}
	if item.Kind == domain.WorkerQueueStart && m.dockerStartHeld(ctx, item.SessionID) {
		return false, nil
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	if grant := m.places.grants[item.SessionID]; grant != nil && grant.inFlight {
		return false, nil
	}
	if m.places.retryAt[item.SessionID].After(m.clock()) {
		return false, nil
	}
	working := item.Kind == domain.WorkerQueueMessage && rec.Activity.State == domain.ActivityActive
	if item.Kind == domain.WorkerQueueMessage && rec.Activity.State == domain.ActivityExited {
		return false, nil
	}
	if limit > 0 && !working && m.places.grants[item.SessionID] == nil {
		if full[item.ProjectID] {
			return false, nil
		}
		free, busy, err := m.freeWorkerPlaces(ctx, store, item.ProjectID, limit)
		if err != nil || free-m.pendingWorkerResumes(ctx, item.ProjectID, busy) <= 0 {
			full[item.ProjectID] = true
			return false, err
		}
	}
	m.grantWorkerPlace(item.SessionID, item.ProjectID, 0)
	return true, nil
}

// launchQueuedWorker keeps the queue entry until the start settles, so a daemon that stops midway starts it again.
func (m *Manager) launchQueuedWorker(ctx context.Context, store workerQueueStore, item domain.WorkerQueueItem) {
	id := item.SessionID
	fail := func(err error) { m.failAsyncChatSpawn(ctx, id, err) }
	// Read again: a message may have joined the request since it was listed.
	item, found, err := store.GetWorkerQueueItem(ctx, id)
	if err != nil || !found {
		m.dropWorkerPlace(id)
		return
	}
	var start queuedWorkerStart
	if err := json.Unmarshal([]byte(item.Payload), &start); err != nil {
		fail(errors.Errorf("read waiting worker: %w", err))
		return
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil || rec.IsTerminated || !rec.ProvisionState.IsProvisioning() {
		m.dropWorkerPlace(id)
		return
	}
	cfg := start.Config
	for _, message := range start.Messages {
		cfg.Prompt = strings.TrimSpace(cfg.Prompt + "\n\n" + message)
	}
	project, err := m.loadProject(ctx, cfg.ProjectID)
	if err != nil {
		fail(err)
		return
	}
	spawnCtx, cancel := context.WithTimeout(context.WithValue(ctx, queuedStartKey{}, &rec), postCreateBudget(asyncChatSpawnBudget, m.setupSteps(ctx, project)))
	defer cancel()
	if cfg.RequestedMode == domain.SessionModeChat {
		// beginAsyncChatSpawn settles the start.
		if _, _, _, err := m.Spawn(spawnCtx, cfg); err != nil {
			fail(err)
		}
		return
	}
	// Registered like a Chat start, so ending the session cancels the launch.
	run := &asyncChatSpawnRun{cancel: cancel, done: make(chan struct{})}
	m.asyncChatSpawnsMu.Lock()
	m.asyncChatSpawns[id] = run
	m.asyncChatSpawnsMu.Unlock()
	defer func() {
		m.asyncChatSpawnsMu.Lock()
		if m.asyncChatSpawns[id] == run {
			delete(m.asyncChatSpawns, id)
		}
		close(run.done)
		m.asyncChatSpawnsMu.Unlock()
	}()
	if _, _, _, err := m.Spawn(spawnCtx, cfg); err != nil {
		m.failAsyncChatSpawn(spawnCtx, id, err)
		return
	}
	if _, err := m.setProvisionState(ctx, id, domain.SessionProvisionReady, ""); err != nil {
		fail(err)
	}
}

// keepsQueuedStart reports a start the daemon's own shutdown cut off.
func (m *Manager) keepsQueuedStart(ctx context.Context, id domain.SessionID, state domain.SessionProvisionState) bool {
	store, ok := m.store.(workerQueueStore)
	if !ok || state != domain.SessionProvisionFailed || m.backgroundContext.Err() == nil {
		return false
	}
	item, found, err := store.GetWorkerQueueItem(ctx, id)
	return err == nil && found && item.Kind == domain.WorkerQueueStart && !item.Failed
}

// settleQueuedStart keeps a failed terminal start's request: unlike Chat, a retry has nothing else to start from.
func (m *Manager) settleQueuedStart(ctx context.Context, rec domain.SessionRecord, state domain.SessionProvisionState) {
	store, ok := m.store.(workerQueueStore)
	if !ok || rec.Kind != domain.KindWorker || state == domain.SessionProvisionProvisioning {
		return
	}
	ready := state == domain.SessionProvisionReady
	if ready && m.usesDocker(rec.ID) {
		m.endDockerWait(ctx, rec.ID)
	}
	_, limit, limitErr := m.workerLimit(ctx, rec.ProjectID)
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	if ready && (limit > 0 || limitErr != nil) {
		m.grantWorkerPlace(rec.ID, rec.ProjectID, workerStartGrace)
	} else {
		delete(m.places.grants, rec.ID)
	}
	item, found, err := store.GetWorkerQueueItem(ctx, rec.ID)
	if err == nil && found && item.Kind == domain.WorkerQueueStart {
		if !ready && domain.NormalizeSessionMode(rec.Mode) == domain.SessionModeTUI {
			item.Failed = true
			err = store.UpdateWorkerQueueItem(ctx, item)
		} else {
			err = store.DeleteWorkerQueueItem(ctx, rec.ID)
		}
	}
	if err != nil {
		m.logger.Warn("worker queue: settle start", "sessionID", rec.ID, "error", err)
	}
	m.wakeWorkerQueue()
}

// retryQueuedStart does not wait for a place: a person asked for it.
func (m *Manager) retryQueuedStart(ctx context.Context, rec domain.SessionRecord) (RestoreResult, bool, error) {
	store, ok := m.store.(workerQueueStore)
	if !ok || domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeTUI {
		return RestoreResult{}, false, nil
	}
	item, found, err := store.GetWorkerQueueItem(ctx, rec.ID)
	if err != nil || !found || !item.Failed {
		return RestoreResult{}, false, err
	}
	item.Failed = false
	if err := store.UpdateWorkerQueueItem(ctx, item); err != nil {
		return RestoreResult{}, true, err
	}
	rec, err = m.setProvisionState(ctx, rec.ID, domain.SessionProvisionProvisioning, "")
	if err != nil {
		return RestoreResult{}, true, err
	}
	m.StartWaitingWorker(rec.ID)
	return RestoreResult{Session: rec, Mode: RestoreModeSavedPrompt}, true, nil
}

func (m *Manager) queuedStarts(ctx context.Context) (map[domain.SessionID]bool, error) {
	store, ok := m.store.(workerQueueStore)
	if !ok {
		return nil, nil
	}
	items, err := store.ListWorkerQueue(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[domain.SessionID]bool)
	for _, item := range items {
		if item.Kind == domain.WorkerQueueStart {
			out[item.SessionID] = true
		}
	}
	return out, nil
}

func (m *Manager) dropWorkerPlace(id domain.SessionID) {
	m.places.mu.Lock()
	delete(m.places.grants, id)
	m.places.mu.Unlock()
	m.wakeWorkerQueue()
}

func (m *Manager) deliverQueuedInput(ctx context.Context, store workerQueueStore, item domain.WorkerQueueItem) {
	id := item.SessionID
	err := m.sendQueuedInput(context.WithValue(ctx, workerPlaceHeldKey{}, true), store, id)
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	defer m.wakeWorkerQueue()
	grant := m.places.grants[id]
	if err != nil {
		m.logger.Info("worker queue: held input not delivered yet", "sessionID", id, "error", err)
		delete(m.places.grants, id)
		m.places.retryAt[id] = m.clock().Add(workerQueueRetryDelay)
		return
	}
	delete(m.places.retryAt, id)
	m.grantWorkerPlace(id, item.ProjectID, workerInputGrace)
	if grant != nil && grant.touched {
		return
	}
	if err := store.DeleteWorkerQueueItem(ctx, id); err != nil {
		m.logger.Warn("worker queue: remove delivered input", "sessionID", id, "error", err)
	}
}

func (m *Manager) sendQueuedInput(ctx context.Context, store workerQueueStore, id domain.SessionID) error {
	for {
		item, found, err := store.GetWorkerQueueItem(ctx, id)
		if err != nil || !found {
			return err
		}
		var input queuedWorkerInput
		if err := json.Unmarshal([]byte(item.Payload), &input); err != nil {
			return errors.Errorf("read held input: %w", err)
		}
		if len(input.Messages) == 0 {
			m.places.mu.Lock()
			flush := m.places.flush
			m.places.mu.Unlock()
			if flush != nil {
				if err := flush(ctx, id); err != nil {
					return err
				}
			}
			if releaser, ok := m.chat.(interface {
				ReleaseQueued(context.Context, domain.SessionID) error
			}); ok && input.Release {
				return releaser.ReleaseQueued(ctx, id)
			}
			return nil
		}
		next := input.Messages[0]
		// An unconfirmed delivery reached the agent: sending it again would repeat it.
		if err := m.send(ctx, id, next.Text, next.ClientMessageID, next.Options); err != nil && !errors.Is(err, ErrDeliveryUnconfirmed) {
			return err
		}
		if err := m.dropDeliveredPrompt(ctx, store, id); err != nil {
			return err
		}
	}
}

func (m *Manager) dropDeliveredPrompt(ctx context.Context, store workerQueueStore, id domain.SessionID) error {
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	item, found, err := store.GetWorkerQueueItem(ctx, id)
	if err != nil || !found {
		return err
	}
	var input queuedWorkerInput
	if err := json.Unmarshal([]byte(item.Payload), &input); err != nil {
		return errors.Errorf("read held input: %w", err)
	}
	input.Messages = input.Messages[1:]
	payload, err := json.Marshal(input)
	if err != nil {
		return errors.Errorf("save held input: %w", err)
	}
	item.Payload = string(payload)
	return store.UpdateWorkerQueueItem(ctx, item)
}

// pendingWorkerResumes counts workers a quit stopped mid-task that still have to come back. It requires places.mu.
func (m *Manager) pendingWorkerResumes(ctx context.Context, project domain.ProjectID, busy map[domain.SessionID]bool) int {
	dir := m.resumeAfterQuitDir()
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	pending := 0
	for _, entry := range entries {
		id := domain.SessionID(entry.Name())
		if entry.IsDir() || busy[id] || m.places.resumeFailed[id] || m.resumeAfterQuitPath(id) == "" {
			continue
		}
		info, err := entry.Info()
		if err != nil || m.resumeExpired(m.places.resumeHeld[id], info.ModTime()) {
			continue
		}
		rec, found, err := m.store.GetSession(ctx, id)
		if err != nil || !found || rec.IsTerminated || rec.Kind != domain.KindWorker || rec.ProjectID != project {
			continue
		}
		// One already started is still owed the ask to continue.
		if _, resumed := m.resumedAfterQuitAt(id); resumed || rec.Activity.State == domain.ActivityExited {
			pending++
		}
	}
	return pending
}

// resumeExpired is markerExpired, except that waiting for a place does not use up the hour.
func (m *Manager) resumeExpired(heldAt, written time.Time) bool {
	if heldAt.IsZero() {
		return m.markerExpired(written)
	}
	launched := time.Unix(0, m.launchedAt.Load())
	return launched.Sub(written) > interruptedFor || m.clock().Sub(heldAt) > resumeAfterQuitFor
}

func (m *Manager) resumeAfterQuitExpired(id domain.SessionID, written time.Time) bool {
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	return m.resumeExpired(m.places.resumeHeld[id], written)
}

// admitWorkerResume goes before waiting work, so only the limit itself can hold it.
func (m *Manager) admitWorkerResume(ctx context.Context, rec domain.SessionRecord) (bool, error) {
	if rec.Kind != domain.KindWorker {
		return true, nil
	}
	store, limit, err := m.workerLimit(ctx, rec.ProjectID)
	if err != nil || limit <= 0 {
		return err == nil, err
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	free, busy, err := m.freeWorkerPlaces(ctx, store, rec.ProjectID, limit)
	if err != nil {
		return false, err
	}
	if !busy[rec.ID] && free <= 0 {
		m.places.resumeHeld[rec.ID] = m.clock()
		return false, nil
	}
	m.grantWorkerPlace(rec.ID, rec.ProjectID, workerResumeGrace)
	return true, nil
}

func (m *Manager) workerResumeFailed(id domain.SessionID) {
	m.places.mu.Lock()
	delete(m.places.grants, id)
	m.places.resumeFailed[id] = true
	m.places.mu.Unlock()
	m.wakeWorkerQueue()
}
