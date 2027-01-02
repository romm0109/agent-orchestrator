package sessionmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// A Docker worker whose container cannot run, or has nothing to do, is recorded in docker_wait.

const (
	dockerWatchTick = 3 * time.Second
	dockerProbeGap  = 6 * time.Second
	// How long the Docker app gets to start before the user hears that it did not.
	dockerOpenGrace  = 2 * time.Minute
	dockerSetupRetry = 15 * time.Minute
	dockerSweepGap   = time.Hour
	dockerIdleCheck  = 30 * time.Second
	dockerStopLimit  = 90 * time.Second
	// A terminal agent has to be up before anything is typed into it.
	dockerTerminalSettle = 10 * time.Second
	dockerDetailLimit    = 2000
)

// dockerIdleAfter is how long a worker has nothing to do before its container stops.
const dockerIdleAfter = 15 * time.Minute

type dockerWaitStore interface {
	SetDockerWait(ctx context.Context, wait domain.DockerWait) error
	DeleteDockerWait(ctx context.Context, id domain.SessionID) error
	GetDockerWait(ctx context.Context, id domain.SessionID) (domain.DockerWait, bool, error)
	ListDockerWaits(ctx context.Context) ([]domain.DockerWait, error)
}

// DockerHooks is what the rest of the daemon does for Docker workers.
type DockerHooks struct {
	Chat   ChatContainers
	Notify func(context.Context, ports.NotificationIntent) error
	// InUse reports a container that has to stay on without agent work.
	InUse func(context.Context, domain.SessionID) bool
}

// ChatContainers is what Chat does for a worker whose container stops and starts.
type ChatContainers interface {
	HibernateChatForContainer(ctx context.Context, id domain.SessionID, minIdle time.Duration) (bool, error)
	SettleStoppedChat(ctx context.Context, id domain.SessionID) error
	WakeChat(id domain.SessionID)
	HasQueuedTurn(ctx context.Context, id domain.SessionID) bool
	ParkSides(ctx context.Context, id domain.SessionID) bool
}

type dockerWatch struct {
	mu    sync.Mutex
	hooks DockerHooks
	// seen is each live worker's activity at the last look.
	seen map[domain.SessionID]domain.ActivityState
	// retry lets a waiting worker try once.
	retry map[domain.SessionID]bool
	// wantOpen is set when somebody needs Docker, not when it only stopped.
	wantOpen  bool
	downSince time.Time
	opened    time.Time
	notified  bool
	probedAt  time.Time
	sweptAt   time.Time
	idleAt    time.Time
	retriedAt time.Time
	stopping  map[domain.SessionID]bool
}

func newDockerWatch() *dockerWatch {
	return &dockerWatch{
		seen: map[domain.SessionID]domain.ActivityState{}, retry: map[domain.SessionID]bool{},
		stopping: map[domain.SessionID]bool{},
	}
}

// SetDockerHooks connects Docker workers to the rest of the daemon. Call it before RunDockerWatch.
func (m *Manager) SetDockerHooks(hooks DockerHooks) { m.dockerWatch.hooks = hooks }

func (m *Manager) dockerWaits() dockerWaitStore {
	store, _ := m.store.(dockerWaitStore)
	return store
}

func (m *Manager) dockerWait(ctx context.Context, id domain.SessionID) (domain.DockerWait, bool) {
	store := m.dockerWaits()
	if store == nil || !m.usesDocker(id) {
		return domain.DockerWait{}, false
	}
	wait, found, err := store.GetDockerWait(ctx, id)
	if err != nil {
		m.logger.Warn("read why a Docker worker waits", "sessionID", id, "error", err)
	}
	return wait, found
}

// DockerContainerStopped reports a worker that only a message starts again.
func (m *Manager) DockerContainerStopped(ctx context.Context, id domain.SessionID) bool {
	_, found := m.dockerWait(ctx, id)
	return found
}

func (m *Manager) endDockerWait(ctx context.Context, id domain.SessionID) {
	m.dockerWatch.mu.Lock()
	delete(m.dockerWatch.retry, id)
	m.dockerWatch.mu.Unlock()
	if store := m.dockerWaits(); store != nil {
		if err := store.DeleteDockerWait(context.WithoutCancel(ctx), id); err != nil {
			m.logger.Warn("end the wait of a Docker worker", "sessionID", id, "error", err)
		}
	}
}

const dockerCleanHint = "Clean up under Settings > Docker, or with `ao docker clean`"

func capitalize(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

func cutText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) > limit {
		text = strings.ToValidUTF8(text[len(text)-limit:], "")
	}
	return text
}

// dockerWaitFor says what a failed start of a Docker worker waits for, if waiting helps.
func (m *Manager) dockerWaitFor(ctx context.Context, rec domain.SessionRecord, cause error) (domain.DockerWait, bool) {
	wait := domain.DockerWait{SessionID: rec.ID, Since: m.clock()}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var setup *ports.DockerSetupError
	switch {
	case errors.Is(cause, ports.ErrDockerUnavailable):
		wait.Reason = domain.DockerWaitDocker
		wait.Detail = ports.ErrDockerUnavailable.Error()
		if errors.Is(cause, ports.ErrDockerNotInstalled) {
			wait.Detail = ports.ErrDockerNotInstalled.Error()
		}
	case errors.Is(cause, ports.ErrDockerDiskFull):
		wait.Reason = domain.DockerWaitDisk
		wait.Detail = "The disk is nearly full. " + dockerCleanHint
		if err := m.docker.DiskFull(ctx); err != nil {
			wait.Detail = err.Error() + ". " + dockerCleanHint
		}
	case errors.As(cause, &setup):
		wait.Reason, wait.Detail = domain.DockerWaitSetup, cutText(setup.Error(), dockerDetailLimit)
		if approved, err := m.docker.Setup(ctx, rec.ProjectID); err == nil && approved != nil {
			wait.Setup = approved.Digest()
		}
	default:
		// An agent that ends together with Docker reports only its own end.
		if err := m.docker.Check(ctx); err == nil || !errors.Is(err, ports.ErrDockerUnavailable) {
			return wait, false
		}
		wait.Reason, wait.Detail = domain.DockerWaitDocker, ports.ErrDockerUnavailable.Error()
	}
	return wait, true
}

// holdDocker records the wait. Messages for a chat queue while it is asleep.
func (m *Manager) holdDocker(ctx context.Context, wait domain.DockerWait) error {
	store := m.dockerWaits()
	if store == nil {
		return errors.New("Docker waits are unavailable")
	}
	ctx = context.WithoutCancel(ctx)
	if before, found, err := store.GetDockerWait(ctx, wait.SessionID); err == nil && found && before.Resume == domain.DockerResumeContinue && wait.Reason.Waiting() {
		wait.Resume = before.Resume
	}
	if err := store.SetDockerWait(ctx, wait); err != nil {
		return err
	}
	m.dockerWatch.mu.Lock()
	delete(m.dockerWatch.retry, wait.SessionID)
	if wait.Reason == domain.DockerWaitDocker && wait.Resume == domain.DockerResumeStart {
		m.dockerWatch.wantOpen = true
	}
	m.dockerWatch.mu.Unlock()
	if err := m.sleepChat(ctx, wait.SessionID); err != nil {
		m.logger.Warn("put the chat of a stopped container to sleep", "sessionID", wait.SessionID, "error", err)
	}
	m.logger.Info("Docker worker waits", "sessionID", wait.SessionID, "reason", wait.Reason, "resume", wait.Resume)
	m.notifyDocker(ctx, wait)
	return nil
}

func (m *Manager) sleepChat(ctx context.Context, id domain.SessionID) error {
	store, ok := m.store.(interface {
		SetSessionHibernated(context.Context, domain.SessionID, int64, *time.Time) (bool, error)
	})
	if !ok || m.chat == nil {
		return nil
	}
	for range 3 {
		rec, found, err := m.store.GetSession(ctx, id)
		if err != nil || !found {
			return err
		}
		if domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeChat || rec.IsTerminated || rec.HibernatedAt != nil ||
			rec.ProvisionState.WithDefault() != domain.SessionProvisionReady || strings.TrimSpace(rec.Metadata.ProviderConversationID) == "" ||
			m.chat.HasLiveChatController(id) {
			return nil
		}
		if chat := m.dockerWatch.hooks.Chat; chat != nil {
			if err := chat.SettleStoppedChat(ctx, id); err != nil {
				return err
			}
		}
		at := m.clock()
		if done, err := store.SetSessionHibernated(ctx, id, rec.Revision, &at); err != nil || done {
			return err
		}
	}
	return errors.New("the session changed at the same time")
}

// asleepRecord puts a chat back to sleep first, because a restart of Orchestrator ends that and only a wake keeps its queued messages.
func (m *Manager) asleepRecord(ctx context.Context, id domain.SessionID) (domain.SessionRecord, error) {
	if err := m.sleepChat(ctx, id); err != nil {
		return domain.SessionRecord{}, err
	}
	return m.getRecord(ctx, id)
}

func (m *Manager) notifyDocker(ctx context.Context, wait domain.DockerWait) {
	intent := ports.NotificationIntent{Type: domain.NotificationDockerWaiting, SessionID: wait.SessionID, CreatedAt: m.clock(), Body: capitalize(wait.Detail)}
	rec, err := m.getRecord(ctx, wait.SessionID)
	if err != nil || m.dockerWatch.hooks.Notify == nil {
		return
	}
	intent.ProjectID, intent.SessionDisplayName = rec.ProjectID, rec.DisplayName
	name := rec.DisplayName
	if name == "" {
		name = string(rec.ID)
	}
	switch wait.Reason {
	case domain.DockerWaitSetup:
		intent.Title = "The Docker setup of " + string(rec.ProjectID) + " no longer builds"
		intent.Body += "\n\nNew workers wait. In the project's settings, under Docker mode, an agent can suggest a fix for you to approve."
		intent.SourceKey = "docker_setup:" + string(rec.ProjectID) + ":" + wait.Setup
	case domain.DockerWaitDisk:
		intent.Title = "The disk is too full for a new container"
		intent.SourceKey = "docker_disk:" + wait.Since.UTC().Format("2006-01-02")
	case domain.DockerStoppedMemory:
		intent.Title = name + " ran out of memory"
		intent.SourceKey = "docker_memory:" + string(rec.ID) + ":" + wait.Since.UTC().Format(time.RFC3339)
	default:
		return
	}
	m.sendDockerNotice(ctx, intent)
}

func (m *Manager) sendDockerNotice(ctx context.Context, intent ports.NotificationIntent) {
	if err := m.dockerWatch.hooks.Notify(ctx, intent); err != nil {
		m.logger.Warn("notify about a Docker worker", "sessionID", intent.SessionID, "error", err)
	}
}

// holdDockerStart turns a failed start of a Docker worker into a wait. It reports false for a start that has really failed.
func (m *Manager) holdDockerStart(ctx context.Context, id domain.SessionID, cause error) bool {
	if m.docker == nil || !m.usesDocker(id) || m.dockerWaits() == nil {
		return false
	}
	rec, err := m.getRecord(context.WithoutCancel(ctx), id)
	if err != nil || rec.IsTerminated {
		return false
	}
	wait, ok := m.dockerWaitFor(ctx, rec, cause)
	if !ok {
		return false
	}
	wait.Resume = domain.DockerResumeStart
	if err := m.holdDocker(ctx, wait); err != nil {
		m.logger.Error("hold the start of a Docker worker", "sessionID", id, "error", err)
		return false
	}
	queue, ok := m.store.(workerQueueStore)
	if !ok {
		return false
	}
	item, found, err := queue.GetWorkerQueueItem(context.WithoutCancel(ctx), id)
	if err != nil || !found || item.Failed || item.Kind != domain.WorkerQueueStart {
		return false
	}
	m.dropWorkerPlace(id)
	return true
}

// settleDockerResume records how a start of an existing Docker worker went.
func (m *Manager) settleDockerResume(ctx context.Context, id domain.SessionID, cause error) error {
	if m.docker == nil || !m.usesDocker(id) || m.dockerWaits() == nil {
		return cause
	}
	if cause == nil {
		m.endDockerWait(ctx, id)
		return nil
	}
	for _, other := range []error{ErrResumeInProgress, ErrAgentNotExited, ErrTerminated, ErrNotFound, ErrInterfaceTransitionInProgress, errAgentOperationInProgress} {
		if errors.Is(cause, other) {
			return cause
		}
	}
	rec, err := m.getRecord(context.WithoutCancel(ctx), id)
	if err != nil || rec.IsTerminated {
		return cause
	}
	wait, ok := m.dockerWaitFor(ctx, rec, cause)
	if !ok {
		return cause
	}
	wait.Resume = domain.DockerResumeStart
	if err := m.holdDocker(ctx, wait); err != nil {
		return errors.Join(cause, err)
	}
	return errors.Errorf("%w: %w", ports.ErrDockerWaiting, cause)
}

// continueWithDocker makes a waiting worker go on with its interrupted turn once it can.
func (m *Manager) continueWithDocker(ctx context.Context, id domain.SessionID) error {
	wait, found := m.dockerWait(ctx, id)
	if !found {
		return nil
	}
	wait.Resume = domain.DockerResumeContinue
	return m.dockerWaits().SetDockerWait(ctx, wait)
}

// dockerStartHeld reports a queued start that waits for its container.
func (m *Manager) dockerStartHeld(ctx context.Context, id domain.SessionID) bool {
	wait, found := m.dockerWait(ctx, id)
	if !found || !wait.Reason.Waiting() {
		return false
	}
	m.dockerWatch.mu.Lock()
	defer m.dockerWatch.mu.Unlock()
	return !m.dockerWatch.retry[id]
}

// holdDockerMessage keeps a message for a terminal worker whose container is stopped, and starts it.
func (m *Manager) holdDockerMessage(ctx context.Context, id domain.SessionID, message, clientMessageID string, options ports.MessageDeliveryOptions) (bool, error) {
	if ctx.Value(workerPlaceHeldKey{}) != nil || strings.TrimSpace(message) == "" {
		return false, nil
	}
	wait, found := m.dockerWait(ctx, id)
	if !found {
		return false, nil
	}
	rec, found, err := m.store.GetSession(ctx, id)
	if err != nil || !found || rec.IsTerminated || domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeTUI ||
		rec.ProvisionState.IsProvisioning() || rec.Activity.State != domain.ActivityExited {
		return false, err
	}
	if err := m.queueWorkerInput(ctx, rec, func(in *queuedWorkerInput) {
		in.Messages = append(in.Messages, heldWorkerPrompt{Text: message, ClientMessageID: clientMessageID, Options: options})
	}); err != nil {
		return false, err
	}
	if wait.Resume == "" {
		wait.Resume = domain.DockerResumeStart
		if err := m.dockerWaits().SetDockerWait(ctx, wait); err != nil {
			return true, err
		}
	}
	m.runInBackground(func() { m.startDockerWorker(m.backgroundContext, id) })
	return true, nil
}

func (m *Manager) startDockerWorker(ctx context.Context, id domain.SessionID) {
	rec, err := m.asleepRecord(ctx, id)
	if err != nil {
		m.logger.Warn("start a Docker worker again", "sessionID", id, "error", err)
		return
	}
	if chat := m.dockerWatch.hooks.Chat; chat != nil && rec.HibernatedAt != nil {
		chat.WakeChat(id)
		return
	}
	m.places.mu.Lock()
	m.places.retryAt[id] = m.clock().Add(ports.ChatStartLimit)
	m.places.mu.Unlock()
	_, err = m.ResumeAgentWithMode(ctx, id)
	m.places.mu.Lock()
	m.places.retryAt[id] = m.clock().Add(dockerTerminalSettle)
	m.places.mu.Unlock()
	m.wakeWorkerQueue()
	if err != nil && !errors.Is(err, ports.ErrDockerWaiting) && !errors.Is(err, ErrResumeInProgress) {
		m.logger.Warn("start a Docker worker again", "sessionID", id, "error", err)
	}
}

// RunDockerWatch keeps Docker workers in step with Docker until ctx ends. Start it after the startup reconcile.
func (m *Manager) RunDockerWatch(ctx context.Context) {
	if m.docker == nil || m.dockerWaits() == nil {
		return
	}
	ticker := time.NewTicker(dockerWatchTick)
	defer ticker.Stop()
	for {
		if err := m.watchDocker(ctx); err != nil && ctx.Err() == nil {
			m.logger.Warn("watch Docker workers", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type lostWorker struct {
	rec     domain.SessionRecord
	working bool
	// alive means that only its turn ended.
	alive bool
}

func (m *Manager) watchDocker(ctx context.Context) error {
	ids := box.DockerSessions(m.dataDir)
	if len(ids) == 0 {
		return nil
	}
	waits, err := m.dockerWaits().ListDockerWaits(ctx)
	if err != nil {
		return err
	}
	waiting := map[domain.SessionID]domain.DockerWait{}
	for _, wait := range waits {
		waiting[wait.SessionID] = wait
	}
	live, lost, err := m.lookAtDockerWorkers(ctx, ids, waiting)
	if err != nil || len(live) == 0 && !m.dockerSweepDue() {
		return err
	}
	watch := m.dockerWatch
	now := m.clock()
	watch.mu.Lock()
	due := len(lost) > 0 || watch.wantOpen || now.Sub(watch.probedAt) >= dockerProbeGap
	watch.mu.Unlock()
	if !due {
		return nil
	}
	probeErr := m.docker.Check(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	watch.mu.Lock()
	watch.probedAt = now
	wasDown := !watch.downSince.IsZero()
	switch {
	case probeErr == nil:
		watch.downSince, watch.opened, watch.notified, watch.wantOpen = time.Time{}, time.Time{}, false, false
	case !wasDown:
		watch.downSince = now
	}
	watch.mu.Unlock()
	var errs []error
	for _, worker := range lost {
		errs = append(errs, m.settleLostWorker(ctx, worker, probeErr))
	}
	if probeErr != nil {
		m.askForDocker(ctx, waits)
		return errors.Join(errs...)
	}
	for _, wait := range waits {
		errs = append(errs, m.releaseDockerWait(ctx, wait))
	}
	if wasDown || m.dockerSweepDue() {
		errs = append(errs, m.sweepDocker(ctx))
	}
	if now.Sub(watch.idleAt) >= dockerIdleCheck {
		watch.idleAt = now
		errs = append(errs, m.stopIdleContainers(ctx, live, waiting))
	}
	return errors.Join(errs...)
}

func (m *Manager) dockerSweepDue() bool {
	return m.clock().Sub(m.dockerWatch.sweptAt) >= dockerSweepGap
}

// lookAtDockerWorkers returns the live workers, and those whose agent ended since the last look.
func (m *Manager) lookAtDockerWorkers(ctx context.Context, ids []string, waiting map[domain.SessionID]domain.DockerWait) (live []domain.SessionRecord, lost []lostWorker, err error) {
	watch := m.dockerWatch
	for _, name := range ids {
		id := domain.SessionID(name)
		rec, found, err := m.store.GetSession(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if !found || rec.IsTerminated {
			watch.mu.Lock()
			delete(watch.seen, id)
			watch.mu.Unlock()
			continue
		}
		live = append(live, rec)
		if rec.ProvisionState.WithDefault() != domain.SessionProvisionReady || m.agentOperationRunning(id) {
			continue
		}
		wait, held := waiting[id]
		watch.mu.Lock()
		before, seen := watch.seen[id]
		watch.seen[id] = rec.Activity.State
		watch.mu.Unlock()
		switch {
		case held && wait.Resume == "" && rec.HibernatedAt == nil && rec.Activity.State != domain.ActivityExited:
			m.endDockerWait(ctx, id)
		case !held && seen && rec.Activity.State == domain.ActivityExited && before != domain.ActivityExited:
			lost = append(lost, lostWorker{rec: rec, working: before == domain.ActivityActive})
		case !held && before == domain.ActivityActive && rec.Activity.State == domain.ActivityIdle && m.lastTurnFailed(ctx, id):
			lost = append(lost, lostWorker{rec: rec, alive: true})
		}
	}
	return live, lost, nil
}

func (m *Manager) lastTurnFailed(ctx context.Context, id domain.SessionID) bool {
	store, ok := m.store.(interface {
		ListFailedLatestTurns(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]string, error)
	})
	if !ok {
		return false
	}
	failed, err := store.ListFailedLatestTurns(ctx, []domain.SessionID{id})
	_, found := failed[id]
	return err == nil && found
}

func (m *Manager) agentOperationRunning(id domain.SessionID) bool {
	m.agentOpMu.Lock()
	defer m.agentOpMu.Unlock()
	return m.agentOperationActiveLocked(id)
}

// settleLostWorker finds out whether an agent ended by itself, with its container, or for its memory.
func (m *Manager) settleLostWorker(ctx context.Context, worker lostWorker, probeErr error) error {
	id := worker.rec.ID
	resume := domain.DockerResume("")
	if worker.working {
		resume = domain.DockerResumeContinue
	}
	wait := domain.DockerWait{SessionID: id, Reason: domain.DockerWaitDocker, Detail: ports.ErrDockerUnavailable.Error(), Resume: resume, Since: m.clock()}
	if probeErr != nil {
		if worker.alive {
			return nil
		}
		return m.holdDocker(ctx, wait)
	}
	outOfMemory, err := m.docker.OutOfMemory(ctx, id)
	if err != nil {
		m.logger.Warn("read the memory of a container", "sessionID", id, "error", err)
	}
	if outOfMemory {
		wait.Reason, wait.Resume = domain.DockerStoppedMemory, ""
		if worker.alive {
			// What is left of the agent cannot answer. Its next message starts it anew.
			if _, err := m.exitAgent(ctx, id, false, false); err != nil {
				m.logger.Warn("stop an agent that ran out of memory", "sessionID", id, "error", err)
			}
		}
		wait.Detail = "The container ran out of memory, so its agent stopped. Its files are kept. Send a message to continue, or give Docker more memory first"
		if project, err := m.loadProject(ctx, worker.rec.ProjectID); err == nil && project.Config.DockerMemoryGB > 0 {
			wait.Detail = fmt.Sprintf("The container reached the project's memory limit of %d GB, so its agent stopped. Its files are kept. Send a message to continue, or raise the limit first in the project's settings, under How to run your workspace", project.Config.DockerMemoryGB)
		}
		return m.holdDocker(ctx, wait)
	}
	if worker.alive {
		return nil
	}
	running, err := m.docker.Running(ctx, id)
	if err != nil || running {
		return err
	}
	if err := m.holdDocker(ctx, wait); err != nil {
		return err
	}
	return m.releaseDockerWait(ctx, wait)
}

// askForDocker opens Docker once for the workers that need it, and tells the user when that did not help.
func (m *Manager) askForDocker(ctx context.Context, waits []domain.DockerWait) {
	watch := m.dockerWatch
	watch.mu.Lock()
	open := watch.wantOpen && watch.opened.IsZero()
	watch.wantOpen = false
	if open {
		watch.opened = m.clock()
	}
	watch.mu.Unlock()
	if open {
		if err := m.docker.Open(ctx); err != nil {
			m.logger.Info("cannot open Docker", "error", err)
			watch.mu.Lock()
			watch.opened = m.clock().Add(-dockerOpenGrace)
			watch.mu.Unlock()
		} else {
			m.logger.Info("opened Docker for the workers that wait for it")
		}
	}
	watch.mu.Lock()
	tell := !watch.notified && !watch.opened.IsZero() && m.clock().Sub(watch.opened) >= dockerOpenGrace
	since := watch.downSince
	watch.mu.Unlock()
	if !tell || watch.hooks.Notify == nil {
		return
	}
	for _, wait := range waits {
		if wait.Reason != domain.DockerWaitDocker || wait.Resume == "" {
			continue
		}
		rec, err := m.getRecord(ctx, wait.SessionID)
		if err != nil {
			continue
		}
		watch.mu.Lock()
		watch.notified = true
		watch.mu.Unlock()
		m.sendDockerNotice(ctx, ports.NotificationIntent{
			Type: domain.NotificationDockerWaiting, SessionID: rec.ID, ProjectID: rec.ProjectID, SessionDisplayName: rec.DisplayName, CreatedAt: m.clock(),
			Title: "Workers wait for Docker", Body: "Docker is not running and PullCrew could not open it. Start Docker, and the workers that wait start by themselves.",
			SourceKey: "docker_closed:" + since.UTC().Format(time.RFC3339Nano),
		})
		return
	}
}

// releaseDockerWait starts a waiting worker once what it waited for is gone. Docker runs.
func (m *Manager) releaseDockerWait(ctx context.Context, wait domain.DockerWait) error {
	id := wait.SessionID
	quiet := false
	switch wait.Reason {
	case domain.DockerWaitDocker:
	case domain.DockerWaitDisk:
		if full := m.docker.DiskFull(ctx); full != nil {
			return nil //nolint:nilerr // It still waits.
		}
	case domain.DockerWaitSetup:
		rec, err := m.getRecord(ctx, id)
		if err != nil {
			return err
		}
		approved, err := m.docker.Setup(ctx, rec.ProjectID)
		if err != nil {
			return err
		}
		current := ""
		if approved != nil {
			current = approved.Digest()
		}
		if current == wait.Setup {
			if !m.dockerRetryDue(wait) {
				return nil
			}
			quiet = true
		}
	default:
		return nil
	}
	if m.queuedStartWaits(ctx, id) {
		if quiet {
			m.dockerWatch.mu.Lock()
			m.dockerWatch.retry[id] = true
			m.dockerWatch.mu.Unlock()
		} else {
			m.endDockerWait(ctx, id)
		}
		m.wakeWorkerQueue()
		return nil
	}
	m.logger.Info("Docker worker can run again", "sessionID", id, "reason", wait.Reason, "resume", wait.Resume)
	switch wait.Resume {
	case domain.DockerResumeContinue:
		if m.agentOperationRunning(id) {
			return nil
		}
		if rec, err := m.asleepRecord(ctx, id); err != nil {
			return err
		} else if chat := m.dockerWatch.hooks.Chat; chat != nil && rec.HibernatedAt != nil {
			// A message starts the agent and waits in its queue until then. One from the user already asks it to go on.
			if chat.HasQueuedTurn(ctx, id) {
				chat.WakeChat(id)
				return nil
			}
			return m.Send(ctx, id, resumeAfterQuitMessage, nil)
		}
		if err := m.noteResumeAfterQuit(id); err != nil {
			return err
		}
		m.endDockerWait(ctx, id)
		m.runInBackground(func() {
			// The first call starts the agent, the second asks it to continue.
			for range 2 {
				if err := m.resumeAfterQuitSession(m.backgroundContext, id); err != nil {
					m.logger.Warn("continue a Docker worker", "sessionID", id, "error", err)
				}
				select {
				case <-m.backgroundContext.Done():
				case <-time.After(dockerTerminalSettle):
				}
			}
		})
	case domain.DockerResumeStart:
		if m.agentOperationRunning(id) {
			return nil
		}
		m.runInBackground(func() { m.startDockerWorker(m.backgroundContext, id) })
	default:
		wait.Reason, wait.Detail, wait.Setup = domain.DockerStoppedIdle, "", ""
		return m.dockerWaits().SetDockerWait(ctx, wait)
	}
	return nil
}

func (m *Manager) dockerRetryDue(wait domain.DockerWait) bool {
	m.dockerWatch.mu.Lock()
	defer m.dockerWatch.mu.Unlock()
	if m.dockerWatch.retriedAt.IsZero() {
		m.dockerWatch.retriedAt = wait.Since
	}
	now := m.clock()
	if now.Sub(m.dockerWatch.retriedAt) < dockerSetupRetry {
		return false
	}
	m.dockerWatch.retriedAt = now
	return true
}

func (m *Manager) queuedStartWaits(ctx context.Context, id domain.SessionID) bool {
	queue, ok := m.store.(workerQueueStore)
	if !ok {
		return false
	}
	item, found, err := queue.GetWorkerQueueItem(ctx, id)
	return err == nil && found && !item.Failed && item.Kind == domain.WorkerQueueStart
}

// sweepDocker removes the containers and data of workers that are gone.
func (m *Manager) sweepDocker(ctx context.Context) error {
	keep, err := m.dockerKeep(ctx)
	if err != nil {
		return err
	}
	m.dockerWatch.sweptAt = m.clock()
	_, err = m.docker.RemoveLeftovers(ctx, keep)
	return err
}

func (m *Manager) dockerKeep(ctx context.Context) (func(domain.SessionID) bool, error) {
	records, err := m.store.ListAllSessions(ctx)
	if err != nil {
		return nil, errors.Errorf("list the sessions that keep their container: %w", err)
	}
	live := make(map[domain.SessionID]bool, len(records))
	for _, rec := range records {
		live[rec.ID] = !rec.IsTerminated || m.agentOperationRunning(rec.ID)
	}
	return func(id domain.SessionID) bool {
		// The end of its review removes a reviewer's container.
		return live[id] || box.DockerReview(string(id)) && m.usesDocker(id) || m.startedSince(ctx, id)
	}, nil
}

// startedSince covers a session made after the list was read.
func (m *Manager) startedSince(ctx context.Context, id domain.SessionID) bool {
	rec, found, err := m.store.GetSession(ctx, id)
	return err != nil || found && !rec.IsTerminated
}

func (m *Manager) stopIdleContainers(ctx context.Context, live []domain.SessionRecord, waiting map[domain.SessionID]domain.DockerWait) error {
	running, err := m.docker.RunningSessions(ctx)
	if err != nil {
		return err
	}
	on := map[domain.SessionID]bool{}
	for _, id := range running {
		on[id] = true
	}
	watch := m.dockerWatch
	for _, rec := range live {
		wait, held := waiting[rec.ID]
		if !on[rec.ID] || held && wait.Resume != "" {
			continue
		}
		idleFor := dockerIdleAfter
		if !m.dockerIdle(rec) {
			if missing, err := m.docker.MissesSetup(ctx, rec.ID); err != nil || !missing || !dockerAtRest(rec) {
				continue
			}
			idleFor = 0
		}
		watch.mu.Lock()
		busy := watch.stopping[rec.ID]
		watch.stopping[rec.ID] = true
		watch.mu.Unlock()
		if busy {
			continue
		}
		m.runInBackground(func() {
			defer watch.stopped(rec.ID)
			stopCtx, cancel := context.WithTimeout(m.backgroundContext, dockerStopLimit)
			defer cancel()
			if err := m.stopIdleContainer(stopCtx, rec, idleFor); err != nil {
				m.logger.Warn("stop an idle container", "sessionID", rec.ID, "error", err)
			}
		})
	}
	return nil
}

func (w *dockerWatch) stopped(id domain.SessionID) {
	w.mu.Lock()
	delete(w.stopping, id)
	w.mu.Unlock()
}

func dockerAtRest(rec domain.SessionRecord) bool {
	return rec.ProvisionState.WithDefault() == domain.SessionProvisionReady &&
		(rec.Activity.State == domain.ActivityIdle || rec.Activity.State == domain.ActivityExited)
}

// TakeApprovedSetup stops a worker's container that has no setup, so that its next start has the approved one.
func (m *Manager) TakeApprovedSetup(ctx context.Context, id domain.SessionID) error {
	missing, err := m.docker.MissesSetup(ctx, id)
	if err != nil || !missing {
		return err
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return err
	}
	watch := m.dockerWatch
	watch.mu.Lock()
	busy := watch.stopping[id] || !dockerAtRest(rec)
	if !busy {
		watch.stopping[id] = true
	}
	watch.mu.Unlock()
	if busy {
		return ports.ErrDockerSetupLater
	}
	defer watch.stopped(id)
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerStopLimit)
	defer cancel()
	if err := m.stopIdleContainer(stopCtx, rec, 0); err != nil {
		return err
	}
	if missing, err = m.docker.MissesSetup(stopCtx, id); err == nil && missing {
		return ports.ErrDockerSetupLater
	}
	return err
}

func (m *Manager) dockerIdle(rec domain.SessionRecord) bool {
	since := m.clock().Add(-dockerIdleAfter)
	return dockerAtRest(rec) && !rec.Activity.LastActivityAt.IsZero() && rec.Activity.LastActivityAt.Before(since) && m.docker.UsedAt(rec.ID).Before(since)
}

// stopIdleContainer stops the agent first, so its next message continues the same conversation.
func (m *Manager) stopIdleContainer(ctx context.Context, rec domain.SessionRecord, idleFor time.Duration) error {
	id := rec.ID
	if idleFor > 0 && m.dockerWatch.hooks.InUse != nil && m.dockerWatch.hooks.InUse(ctx, id) {
		return nil
	}
	if chat := m.dockerWatch.hooks.Chat; chat != nil && !chat.ParkSides(ctx, id) {
		return nil
	}
	userStopped := rec.Activity.State == domain.ActivityExited
	if !userStopped && rec.HibernatedAt == nil {
		stopped, err := m.stopIdleAgent(ctx, rec, idleFor)
		if err != nil || !stopped {
			return err
		}
	}
	current, err := m.getRecord(ctx, id)
	if err != nil {
		return err
	}
	if domain.NormalizeSessionMode(current.Mode) == domain.SessionModeChat && !userStopped && current.HibernatedAt == nil {
		return nil // a message woke it
	}
	release, err := m.suspendShellTerminals(ctx, id)
	if release != nil {
		defer release()
	}
	if err != nil {
		return err
	}
	if _, held := m.dockerWait(ctx, id); !held && !userStopped {
		if err := m.dockerWaits().SetDockerWait(ctx, domain.DockerWait{SessionID: id, Reason: domain.DockerStoppedIdle, Since: m.clock()}); err != nil {
			return err
		}
	}
	m.logger.Info("stopping the container of an idle worker", "sessionID", id)
	return m.docker.Stop(ctx, id)
}

func (m *Manager) stopIdleAgent(ctx context.Context, rec domain.SessionRecord, idleFor time.Duration) (bool, error) {
	if domain.NormalizeSessionMode(rec.Mode) != domain.SessionModeChat {
		_, err := m.exitAgent(ctx, rec.ID, false, false)
		if errors.Is(err, ErrTransferAgentBusy) || errors.Is(err, ErrAgentExitInProgress) || errors.Is(err, ErrInterfaceTransitionInProgress) {
			return false, nil
		}
		return err == nil || errors.Is(err, ErrAgentExited), err
	}
	chat := m.dockerWatch.hooks.Chat
	if chat == nil {
		return false, nil
	}
	if err := m.beginAgentOperation(ctx, rec.ID, agentOperationHibernate); err != nil {
		if errors.Is(err, errAgentOperationInProgress) {
			return false, nil
		}
		return false, err
	}
	defer m.endAgentOperation(rec.ID, agentOperationHibernate)
	if active, err := m.hasActiveInterfaceTransition(ctx, rec.ID); err != nil || active {
		return false, err
	}
	return chat.HibernateChatForContainer(ctx, rec.ID, idleFor)
}

// removeContainer deletes the container of a closed worker with its database. The sweep does it later when Docker is not running.
func (m *Manager) removeContainer(ctx context.Context, id domain.SessionID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerStopLimit)
	defer cancel()
	if rec, found, err := m.store.GetSession(ctx, id); err != nil || found && !rec.IsTerminated {
		return
	}
	m.endDockerWait(ctx, id)
	if err := m.docker.Remove(ctx, id); err != nil {
		m.logger.Warn("remove the container of a closed worker", "sessionID", id, "error", err)
	}
}

// stopContainerForQuit stops the container of an agent that has just stopped.
func (m *Manager) stopContainerForQuit(ctx context.Context, rec domain.SessionRecord) error {
	if m.docker == nil || !m.usesDocker(rec.ID) || rec.ProvisionState.IsProvisioning() {
		return nil
	}
	if store := m.dockerWaits(); store != nil && rec.Activity.State != domain.ActivityExited {
		if _, held := m.dockerWait(ctx, rec.ID); !held {
			if err := store.SetDockerWait(ctx, domain.DockerWait{SessionID: rec.ID, Reason: domain.DockerStoppedIdle, Since: m.clock()}); err != nil {
				return err
			}
			if err := m.sleepChat(ctx, rec.ID); err != nil {
				return err
			}
		}
	}
	err := m.docker.Stop(ctx, rec.ID)
	if errors.Is(err, ports.ErrDockerUnavailable) {
		return nil
	}
	return err
}

// UseWorktreeInstead starts a worker that waits for its container in a worktree on this computer.
func (m *Manager) UseWorktreeInstead(ctx context.Context, id domain.SessionID) error {
	queue, ok := m.store.(workerQueueStore)
	if !ok {
		return ErrNotFound
	}
	m.places.mu.Lock()
	defer m.places.mu.Unlock()
	item, found, err := queue.GetWorkerQueueItem(ctx, id)
	if err != nil {
		return err
	}
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return err
	}
	if grant := m.places.grants[id]; !found || item.Failed || item.Kind != domain.WorkerQueueStart || !m.usesDocker(id) ||
		rec.IsTerminated || rec.Metadata.WorkspacePath != "" || grant != nil && grant.inFlight {
		return ErrNoDockerStart
	}
	var start queuedWorkerStart
	if err := json.Unmarshal([]byte(item.Payload), &start); err != nil {
		return errors.Errorf("read waiting worker %s: %w", id, err)
	}
	start.Config.Docker, start.Config.Worktree = false, true
	payload, err := json.Marshal(start)
	if err != nil {
		return errors.Errorf("save waiting worker %s: %w", id, err)
	}
	item.Payload = string(payload)
	if err := queue.UpdateWorkerQueueItem(ctx, item); err != nil {
		return err
	}
	m.endDockerWait(ctx, id)
	box.UnmarkDocker(m.dataDir, string(id))
	m.wakeWorkerQueue()
	return nil
}

// ErrNoDockerStart reports that a session does not wait to start in a container.
var ErrNoDockerStart = errors.New("this session does not wait to start in a container")

// DockerStatus reports what Docker mode uses on this computer.
func (m *Manager) DockerStatus(ctx context.Context) (ports.DockerStatus, error) {
	if m.docker == nil {
		return ports.DockerStatus{}, ports.ErrDockerUnsupported
	}
	keep, err := m.dockerKeep(ctx)
	if err != nil {
		return ports.DockerStatus{}, err
	}
	return m.docker.Status(ctx, keep)
}

// CleanDocker removes what no worker uses any more.
func (m *Manager) CleanDocker(ctx context.Context, clean ports.DockerClean) ([]ports.DockerRemovable, error) {
	if m.docker == nil {
		return nil, ports.ErrDockerUnsupported
	}
	keep, err := m.dockerKeep(ctx)
	if err != nil {
		return nil, err
	}
	return m.docker.Clean(ctx, clean, keep)
}
