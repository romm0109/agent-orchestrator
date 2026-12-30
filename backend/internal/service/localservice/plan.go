package localservice

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/localrun"
)

// TargetKind says what a run puts into the clones first.
type TargetKind string

const (
	// TargetBranch switches to a branch.
	TargetBranch TargetKind = "branch"
	// TargetTask switches to a worker's files.
	TargetTask TargetKind = "task"
	// TargetHome goes back to what the user had before the panel switched.
	TargetHome TargetKind = "home"
	// TargetUpdate takes the worker's newest files.
	TargetUpdate TargetKind = "update"
)

// Request asks to start services, after switching their clones when Target is set.
type Request struct {
	// Services are the services meant; none means all of the project's.
	Services  []string
	Target    TargetKind
	Branch    string
	SessionID domain.SessionID
	// Restart also restarts services that already run.
	Restart bool

	// The answers to a Need.
	PutAside     bool
	StopOther    bool
	EvenIfWorker bool
	// Allow holds the Commands of the services an agent added that the user allows.
	Allow []string
}

// NeedKind says what a run must ask first.
type NeedKind string

const (
	// NeedUnfinished asks to put the user's unfinished files aside.
	NeedUnfinished NeedKind = "unfinished"
	// NeedWorker warns that a worker works directly in the clone.
	NeedWorker NeedKind = "worker"
	// NeedAddress asks to stop what uses a service's port.
	NeedAddress NeedKind = "address"
	// NeedAllow asks to allow the commands an agent wrote.
	NeedAllow NeedKind = "allow"
)

// Need is a question that must be answered before anything changes.
type Need struct {
	Kind    NeedKind
	Folder  string
	Now     domain.LocalSource
	Files   []string
	Total   int
	Workers []domain.LocalSource
	Service *domain.LocalService
	User    *Outside
}

// Result says what a run started, or what it must ask first.
type Result struct {
	Needs []Need
	// Switched are the clones that change.
	Switched []string
	// Unchanged are the services whose clone does not have the branch, or in
	// which the task changed nothing.
	Unchanged []string
}

type group struct {
	folder   string
	clone    bool
	services []domain.LocalService
	start    []domain.LocalService
	stop     []*run
	others   map[int]int

	move  *localrun.Move
	now   domain.LocalSource
	home  *domain.LocalSource
	state domain.LocalFolderState
}

// Run starts services and switches their clones. It checks everything first:
// when a clone can't switch or a question is open, nothing changes.
func (s *Service) Run(ctx context.Context, project domain.ProjectID, req Request) (Result, error) {
	services, err := s.pick(ctx, project, req.Services)
	if err != nil {
		return Result{}, err
	}
	if len(services) == 0 {
		return Result{}, apierr.Conflict("LOCAL_SERVICES_NONE", "This project has no services yet. Add one first", nil)
	}
	s.planning.Lock()
	defer s.planning.Unlock()

	var groups []*group
	for _, service := range services {
		folder, clone := top(ctx, service)
		i := slices.IndexFunc(groups, func(g *group) bool { return g.folder == folder })
		if i < 0 {
			i = len(groups)
			groups = append(groups, &group{folder: folder, clone: clone, others: map[int]int{}})
		}
		groups[i].services = append(groups[i].services, service)
	}
	var result Result
	for _, g := range groups {
		s.mu.Lock()
		j := s.jobs[g.folder]
		s.mu.Unlock()
		if j != nil && !j.done() && req.Target != "" {
			return Result{}, apierr.Conflict("LOCAL_SERVICE_BUSY", "This folder is still switching or starting. Wait for it, or cancel it", nil)
		}
		if err := s.plan(ctx, project, req, g, &result); err != nil {
			return Result{}, err
		}
	}
	if req.Target != "" && len(result.Switched) == 0 && len(result.Needs) == 0 && len(result.Unchanged) == len(services) {
		return Result{}, apierr.Conflict("LOCAL_TARGET_NOTHING", nothing(req), nil)
	}
	allowed := askAllowed(ctx, req, groups, &result)
	if err := s.askAddresses(ctx, req, groups, &result); err != nil {
		return Result{}, err
	}
	if len(result.Needs) > 0 {
		result.Switched, result.Unchanged = nil, nil
		return result, nil
	}
	for _, service := range allowed {
		service.AskedBy = ""
		if ok, err := s.deps.Store.UpdateLocalService(ctx, service); err != nil || !ok {
			return Result{}, errors.Join(err, ctx.Err())
		}
	}
	for _, g := range groups {
		if g.move != nil || len(g.start) > 0 && !s.join(g) {
			s.begin(g)
		}
	}
	return result, nil
}

func nothing(req Request) string {
	switch req.Target {
	case TargetTask, TargetUpdate:
		return "This task changed nothing in the folders of these services"
	case TargetBranch:
		return "None of these services' folders has the branch " + req.Branch
	default:
		return "These folders are already on your own branch"
	}
}

func (s *Service) plan(ctx context.Context, project domain.ProjectID, req Request, g *group, result *Result) error {
	if g.clone {
		if err := s.planMove(ctx, project, req, g, result); err != nil {
			return err
		}
	}
	if req.Target != "" && g.move == nil {
		for _, service := range g.services {
			result.Unchanged = append(result.Unchanged, service.ID)
		}
		if len(req.Services) > 0 {
			return nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[g.folder]
	for _, service := range g.services {
		if j != nil && !j.done() && slices.Contains(j.services, service.ID) {
			continue
		}
		if r := s.runs[service.ID]; !r.alive() || req.Restart || g.move != nil {
			g.start = append(g.start, service)
		}
	}
	for id, r := range s.runs {
		if !r.alive() || r.folder != g.folder {
			continue
		}
		restarts := slices.ContainsFunc(g.start, func(service domain.LocalService) bool { return service.ID == id })
		if g.move != nil && !restarts {
			g.start = append(g.start, r.service)
			restarts = true
		}
		if restarts {
			g.stop = append(g.stop, r)
		}
	}
	return nil
}

// planMove decides whether and how the clone switches.
func (s *Service) planMove(ctx context.Context, project domain.ProjectID, req Request, g *group, result *Result) error {
	checkout, err := s.checkout(ctx, g.folder, true)
	if err != nil {
		if req.Target == "" {
			return nil
		}
		return apierr.Conflict("LOCAL_SWITCH_REFUSED", "This folder could not be read: "+err.Error(), nil)
	}
	if g.state, err = s.deps.Store.GetLocalFolder(ctx, g.folder); err != nil {
		return err
	}
	now, source, home, stranded := holds(g.state, checkout)
	g.now, g.home = now, home
	if req.Target == "" {
		return nil
	}
	move, err := s.target(ctx, project, req, g, source)
	if err != nil || move == nil {
		return err
	}
	if move.To.Same(now) && localrun.SameFiles(ctx, g.folder, move.To.Commit) {
		if source != nil && source.Seen != move.To.Seen {
			g.state.Source.Seen = move.To.Seen
			s.forgetSeen(move.To.SessionID)
			if err := s.deps.Store.PutLocalFolder(ctx, g.folder, g.state); err != nil {
				return err
			}
		}
		return nil
	}
	if checkout.Busy != "" {
		return apierr.Conflict("LOCAL_SWITCH_REFUSED", "You have an unfinished "+checkout.Busy+" in "+g.folder+". Finish it first", nil)
	}
	if checkout.Branch == "" && (stranded || source == nil) && localrun.OnNoBranch(ctx, g.folder, checkout.Head) {
		return apierr.Conflict("LOCAL_SWITCH_REFUSED", "You made commits in "+g.folder+" that are on no branch. Make a branch for them first, so they are not lost", nil)
	}
	inTheWay, err := localrun.InTheWay(ctx, g.folder, *move)
	if err != nil {
		return err
	}
	if len(inTheWay) > 0 {
		return apierr.Conflict("LOCAL_SWITCH_REFUSED", "This would replace files that git ignores in "+g.folder+": "+strings.Join(inTheWay[:min(len(inTheWay), 5)], ", ")+". Move them away first", nil)
	}
	if !req.EvenIfWorker {
		workers, err := s.workersIn(ctx, g.folder)
		if err != nil {
			return err
		}
		if len(workers) > 0 {
			need := Need{Kind: NeedWorker, Folder: g.folder, Now: now}
			for _, worker := range workers {
				need.Workers = append(need.Workers, domain.LocalSource{SessionID: worker.ID, Title: title(worker)})
			}
			result.Needs = append(result.Needs, need)
		}
	}
	if files := checkout.Unfinished; len(files) > 0 && !req.PutAside {
		result.Needs = append(result.Needs, Need{Kind: NeedUnfinished, Folder: g.folder, Now: now, Files: files[:min(len(files), maxNeedFiles)], Total: len(files)})
	}
	g.move = move
	result.Switched = append(result.Switched, g.folder)
	return nil
}

func (s *Service) target(ctx context.Context, project domain.ProjectID, req Request, g *group, source *domain.LocalSource) (*localrun.Move, error) {
	switch req.Target {
	case TargetHome:
		if g.home == nil {
			return nil, nil
		}
		move, err := comeBack(ctx, g.folder, *g.home)
		if errors.Is(err, localrun.ErrNoBranch) {
			return nil, apierr.Conflict("LOCAL_SWITCH_REFUSED", "Your branch "+g.home.Branch+" is no longer in "+g.folder, nil)
		}
		return &move, err
	case TargetBranch:
		move, err := localrun.ToBranch(ctx, g.folder, req.Branch)
		if errors.Is(err, localrun.ErrNoBranch) {
			return nil, nil
		}
		return &move, err
	case TargetTask, TargetUpdate:
		id := req.SessionID
		if req.Target == TargetUpdate {
			if source == nil || source.SessionID == "" {
				return nil, nil
			}
			id = source.SessionID
		}
		session, err := s.task(ctx, project, id)
		if err != nil {
			return nil, err
		}
		worker, ok, err := s.workerFor(ctx, session, g.folder)
		if err != nil || !ok {
			return nil, err
		}
		move, err := localrun.ToTask(ctx, g.folder, worker)
		if err != nil {
			return nil, apierr.Conflict("LOCAL_SWITCH_REFUSED", "The code of "+title(session)+" could not be read: "+err.Error(), nil)
		}
		if move.To.Files == 0 && len(req.Services) == 0 && req.Target == TargetTask {
			return nil, nil
		}
		return &move, nil
	default:
		return nil, apierr.Invalid("LOCAL_TARGET_INVALID", "Choose a branch, a task, home or update", nil)
	}
}

func comeBack(ctx context.Context, folder string, to domain.LocalSource) (localrun.Move, error) {
	if to.SessionID == "" && to.Branch != "" {
		return localrun.ToBranch(ctx, folder, to.Branch)
	}
	return localrun.ToCommit(to), nil
}

func (s *Service) task(ctx context.Context, project domain.ProjectID, id domain.SessionID) (domain.SessionRecord, error) {
	sessions, err := s.deps.Store.ListSessions(ctx, project)
	if err != nil {
		return domain.SessionRecord{}, err
	}
	for _, session := range sessions {
		if session.ID == id && session.Kind == domain.KindWorker {
			return session, nil
		}
	}
	return domain.SessionRecord{}, apierr.NotFound("LOCAL_TASK_NOT_FOUND", "This project has no worker "+string(id))
}

// askAllowed asks about commands an agent wrote and returns the services the
// user allows now. An agent can't allow them.
func askAllowed(ctx context.Context, req Request, groups []*group, result *Result) []domain.LocalService {
	var allowed []domain.LocalService
	for _, g := range groups {
		for _, service := range g.start {
			switch {
			case service.AskedBy == "":
			case caller.From(ctx) == "" && slices.Contains(req.Allow, service.Commands()):
				allowed = append(allowed, service)
			default:
				result.Needs = append(result.Needs, Need{Kind: NeedAllow, Folder: g.folder, Now: g.now, Service: &service})
			}
		}
	}
	return allowed
}

func (s *Service) askAddresses(ctx context.Context, req Request, groups []*group, result *Result) error {
	listeners := s.listeners(ctx, true)
	for _, g := range groups {
		for _, service := range g.start {
			pid, taken := listeners[service.Port]
			if service.Port == 0 || !taken || s.stopsWith(groups, service.Port) {
				continue
			}
			user := s.outside(ctx, service.Port, pid)
			switch {
			case !req.StopOther:
				result.Needs = append(result.Needs, Need{Kind: NeedAddress, Folder: g.folder, Service: &service, User: &user})
			case user.Service != nil:
				s.mu.Lock()
				g.stop = append(g.stop, s.runs[user.Service.ID])
				s.mu.Unlock()
			case !user.Stoppable():
				return s.endOther(ctx, service.Port, pid)
			default:
				g.others[service.Port] = pid
			}
		}
	}
	return nil
}

// stopsWith reports whether the port's user is a service this run stops anyway.
func (s *Service) stopsWith(groups []*group, port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range groups {
		if slices.ContainsFunc(g.stop, func(r *run) bool { return r.alive() && r.service.Port == port }) {
			return true
		}
	}
	return false
}

// StepKind names a step the user sees while a clone switches.
type StepKind string

const (
	stepCheck   StepKind = "check"
	stepStop    StepKind = "stop"
	stepSwitch  StepKind = "switch"
	stepInstall StepKind = "install"
	stepStart   StepKind = "start"
	stepAnswer  StepKind = "answer"
)

// Step is one step of a switch or a start.
type Step struct {
	Kind      StepKind
	ServiceID string
	Name      string
	// State is waiting, running, done, skipped or failed.
	State      string
	StartedAt  time.Time
	FinishedAt time.Time
}

type job struct {
	folder string
	// services are those the job still works on. Without a switch, one leaves as soon as it is started.
	services []string
	from, to *domain.LocalSource
	steps    []Step
	problem  *Problem
	started  time.Time

	cancel   context.CancelFunc
	finished chan struct{}
	// keep leaves the clone where it is when the job is cancelled.
	keep bool

	// joined are starts asked for while the job runs; wake says there is one.
	joined []*group
	wake   chan struct{}
	// closed is set once the job takes no more starts.
	closed bool
}

func (j *job) done() bool {
	select {
	case <-j.finished:
		return true
	default:
		return false
	}
}

func (j *job) add(kind StepKind, service domain.LocalService) {
	j.steps = append(j.steps, Step{Kind: kind, ServiceID: service.ID, Name: service.Name, State: "waiting"})
}

// addServices adds services with their steps. Only a switch waits for the
// answers, because cancelling it goes back to the old code.
func (j *job) addServices(services []domain.LocalService) {
	for _, service := range services {
		j.services = append(j.services, service.ID)
		j.add(stepStart, service)
	}
	if j.to == nil {
		return
	}
	for _, service := range services {
		j.add(stepAnswer, service)
	}
}

// join hands a start to the job that already works in the clone, if it still takes one.
func (s *Service) join(g *group) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[g.folder]
	if j == nil || j.closed || j.done() {
		return false
	}
	j.addServices(g.start)
	j.joined = append(j.joined, g)
	select {
	case j.wake <- struct{}{}:
	default:
	}
	return true
}

func (s *Service) begin(g *group) {
	ctx, cancel := context.WithCancel(s.ctx)
	now := time.Now()
	j := &job{folder: g.folder, started: now, cancel: cancel, finished: make(chan struct{}), wake: make(chan struct{}, 1)}
	none := domain.LocalService{}
	if g.move != nil {
		from, to := g.now, g.move.To
		j.from, j.to = &from, &to
		j.add(stepCheck, none)
		j.steps[0].State, j.steps[0].StartedAt, j.steps[0].FinishedAt = "done", now, now
	}
	if len(g.stop)+len(g.others) > 0 {
		j.add(stepStop, none)
	}
	if g.move != nil {
		j.add(stepSwitch, none)
	}
	if slices.ContainsFunc(g.start, func(service domain.LocalService) bool { return service.Install != domain.LocalInstallNever }) {
		j.add(stepInstall, none)
	}
	j.addServices(g.start)
	s.mu.Lock()
	before := s.jobs[g.folder]
	s.jobs[g.folder] = j
	s.mu.Unlock()
	s.work.Go(func() {
		defer cancel()
		if before != nil {
			<-before.finished
		}
		problem := s.perform(ctx, g, j)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.looks, g.folder)
		s.ports = portLook{}
		j.closed = true
		if j.problem = problem; problem == nil && s.jobs[g.folder] == j {
			delete(s.jobs, g.folder)
		}
		close(j.finished)
	})
}

func (s *Service) step(j *job, kind StepKind, service, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range j.steps {
		if step := &j.steps[i]; step.Kind == kind && step.ServiceID == service {
			if step.State = state; state == "running" {
				step.StartedAt = time.Now()
			} else {
				step.FinishedAt = time.Now()
			}
		}
	}
}

// clear stops what a group replaces.
func (s *Service) clear(ctx context.Context, g *group, j *job) *Problem {
	s.step(j, stepStop, "", "running")
	for _, r := range g.stop {
		if err := s.stopRun(r); err != nil {
			s.step(j, stepStop, "", "failed")
			return &Problem{Code: "not_stopped", Detail: r.service.Name + ": " + err.Error()}
		}
	}
	for port, pid := range g.others {
		if err := s.endOther(ctx, port, pid); err != nil {
			s.step(j, stepStop, "", "failed")
			return &Problem{Code: "address_taken", Detail: strconv.Itoa(port)}
		}
	}
	s.step(j, stepStop, "", "done")
	return nil
}

func (g *group) ran() []domain.LocalService {
	ran := make([]domain.LocalService, 0, len(g.stop))
	for _, r := range g.stop {
		ran = append(ran, r.service)
	}
	return ran
}

func (s *Service) perform(ctx context.Context, g *group, j *job) *Problem {
	ran := g.ran()
	if g.move == nil {
		state, err := s.deps.Store.GetLocalFolder(context.WithoutCancel(ctx), g.folder)
		if err != nil {
			return &Problem{Code: "start_failed", Detail: err.Error()}
		}
		g.state = state
	}
	if problem := s.clear(ctx, g, j); problem != nil {
		return problem
	}
	s.rememberInstalls(ctx, g, g.start)
	if g.move != nil {
		s.step(j, stepSwitch, "", "running")
		if ctx.Err() == nil {
			if err := s.move(context.WithoutCancel(ctx), g, *g.move); err != nil {
				s.restart(ran, g.folder)
				s.step(j, stepSwitch, "", "failed")
				return &Problem{Code: "switch_failed", Detail: err.Error()}
			}
		}
		s.step(j, stepSwitch, "", "done")
	}
	if ctx.Err() == nil {
		if problem := s.install(ctx, g, g.start, j); problem != nil && ctx.Err() == nil {
			return problem
		}
	}
	if ctx.Err() == nil {
		ran = append(ran, s.startAll(ctx, g, j)...)
	}
	if ctx.Err() != nil && s.ctx.Err() == nil {
		s.undo(g, j, ran)
	}
	return nil
}

// move switches the clone, puts unfinished files aside and brings back those
// that belong to where it goes.
func (s *Service) move(ctx context.Context, g *group, move localrun.Move) error {
	aside, err := localrun.PutAside(ctx, g.folder, g.now, time.Now().UTC())
	if aside != nil {
		g.state.PutAside = append(g.state.PutAside, *aside)
	}
	to, home := move.To, g.home
	if home == nil {
		from := g.now
		home = &from
	}
	before := g.state
	if g.state.Source, g.state.Home = &to, home; to.Same(*home) {
		g.state.Source, g.state.Home = nil, nil
	}
	if saveErr := s.deps.Store.PutLocalFolder(ctx, g.folder, g.state); err == nil {
		err = saveErr
	}
	if err == nil {
		err = localrun.Switch(ctx, g.folder, move)
	}
	if err != nil {
		g.state.Source, g.state.Home = before.Source, before.Home
		s.putBack(ctx, g.folder, &g.state, g.now)
		return errors.Join(err, s.deps.Store.PutLocalFolder(ctx, g.folder, g.state))
	}
	s.putBack(ctx, g.folder, &g.state, to)
	s.forgetSeen(to.SessionID)
	g.now, g.home = to, g.state.Home
	return s.deps.Store.PutLocalFolder(ctx, g.folder, g.state)
}

// putBack returns the unfinished files of where the clone is. What no longer
// fits stays put aside, where the user still sees it.
func (s *Service) putBack(ctx context.Context, folder string, state *domain.LocalFolderState, now domain.LocalSource) {
	for i, aside := range slices.Backward(state.PutAside) {
		if !aside.From.Same(now) {
			continue
		}
		if err := localrun.PutBack(ctx, folder, aside); err != nil {
			s.deps.Logger.Warn("put unfinished files back", "folder", folder, "err", err)
			return
		}
		state.PutAside = slices.Delete(state.PutAside, i, i+1)
		return
	}
}

// PutBack brings files that are still put aside back into the clone.
func (s *Service) PutBack(ctx context.Context, project domain.ProjectID, commit string) error {
	services, err := s.services(ctx, project)
	if err != nil {
		return err
	}
	s.planning.Lock()
	defer s.planning.Unlock()
	for _, service := range services {
		folder, clone := top(ctx, service)
		if !clone {
			continue
		}
		state, err := s.deps.Store.GetLocalFolder(ctx, folder)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(state.PutAside, func(aside domain.LocalPutAside) bool { return aside.Commit == commit })
		if i < 0 {
			continue
		}
		s.mu.Lock()
		busy := s.jobs[folder] != nil && !s.jobs[folder].done()
		s.mu.Unlock()
		if busy {
			return apierr.Conflict("LOCAL_SERVICE_BUSY", "This folder is still switching or starting. Wait for it, or cancel it", nil)
		}
		if err := localrun.PutBack(ctx, folder, state.PutAside[i]); err != nil {
			return apierr.Conflict("LOCAL_PUT_BACK_REFUSED", "These files no longer fit: "+err.Error()+". They stay put aside", nil)
		}
		state.PutAside = slices.Delete(state.PutAside, i, i+1)
		s.mu.Lock()
		delete(s.looks, folder)
		s.mu.Unlock()
		return s.deps.Store.PutLocalFolder(ctx, folder, state)
	}
	return apierr.NotFound("LOCAL_PUT_ASIDE_NOT_FOUND", "These files are no longer put aside")
}

func installOf(service domain.LocalService, folder string) (localrun.Install, bool) {
	cfg := service.LocalServiceConfig
	cfg.Folder = localrun.Resolved(cfg.Folder)
	return localrun.FindInstall(cfg, folder)
}

// rememberInstalls takes what the clone holds before its first switch as what
// is installed in it.
func (s *Service) rememberInstalls(ctx context.Context, g *group, services []domain.LocalService) {
	changed := false
	for _, service := range services {
		install, ok := installOf(service, g.folder)
		if !ok || install.Missing() || g.state.Installed[install.Key()] != "" {
			continue
		}
		if g.state.Installed == nil {
			g.state.Installed = map[string]string{}
		}
		g.state.Installed[install.Key()], changed = install.Wants(), true
	}
	if changed {
		s.saveInstalls(ctx, g)
	}
}

func (s *Service) saveInstalls(ctx context.Context, g *group) {
	if err := s.deps.Store.PutLocalFolder(context.WithoutCancel(ctx), g.folder, g.state); err != nil {
		s.deps.Logger.Warn("save installed packages", "folder", g.folder, "err", err)
	}
}

func (s *Service) install(ctx context.Context, g *group, services []domain.LocalService, j *job) *Problem {
	s.step(j, stepInstall, "", "running")
	ran := map[string]bool{}
	for _, service := range services {
		install, ok := installOf(service, g.folder)
		if !ok || ran[install.Key()] {
			continue
		}
		wants := install.Wants()
		if service.Install != domain.LocalInstallAlways && !install.Missing() && g.state.Installed[install.Key()] == wants {
			continue
		}
		ran[install.Key()] = true
		r := s.runFor(service, g.folder)
		r.log.Say("$ " + install.Command)
		from := r.log.Mark()
		if g.state.Installed == nil {
			g.state.Installed = map[string]string{}
		}
		g.state.Installed[install.Key()] = "unknown"
		s.saveInstalls(ctx, g)
		if err := install.Run(ctx, service.ID, g.folder, service.Env, r.log); err != nil {
			r.log.Say("Installing packages failed: " + err.Error())
			s.step(j, stepInstall, "", "failed")
			problem := s.explain(&run{log: r.log, from: from}, &Problem{Code: "install_failed"})
			problem.Code, problem.Detail = "install_failed", service.Name
			return problem
		}
		g.state.Installed[install.Key()] = wants
		s.saveInstalls(ctx, g)
	}
	if len(ran) == 0 {
		s.step(j, stepInstall, "", "skipped")
	} else {
		s.step(j, stepInstall, "", "done")
	}
	return nil
}

// startAll starts the group's services and every start that joins meanwhile.
// It returns what joined starts replaced.
func (s *Service) startAll(ctx context.Context, g *group, j *job) []domain.LocalService {
	var ran []domain.LocalService
	started := s.spawn(g, g.start, j)
	for {
		joined, waitFor := s.next(g, j, started)
		for _, more := range joined {
			ran = append(ran, more.ran()...)
			problem := s.clear(ctx, more, j)
			if problem == nil {
				s.rememberInstalls(ctx, g, more.start)
				problem = s.install(ctx, g, more.start, j)
			}
			if ctx.Err() != nil {
				return ran
			}
			if problem != nil {
				s.refuse(j, more, problem)
				continue
			}
			g.start = append(g.start, more.start...)
			started = append(started, s.spawn(g, more.start, j)...)
		}
		if len(joined) > 0 {
			continue
		}
		if waitFor == nil {
			return ran
		}
		select {
		case <-waitFor.settled:
			s.mu.Lock()
			state := "done"
			if waitFor.problem != nil {
				state = "failed"
			}
			s.mu.Unlock()
			s.step(j, stepAnswer, waitFor.service.ID, state)
			started = started[1:]
		case <-j.wake:
		case <-ctx.Done():
			return ran
		}
	}
}

// next takes the starts that joined, or the run a switch still waits for. With
// neither, it closes the job.
func (s *Service) next(g *group, j *job, started []*run) ([]*group, *run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	joined := j.joined
	j.joined = nil
	if len(joined) > 0 {
		return joined, nil
	}
	if g.move != nil && len(started) > 0 {
		return nil, started[0]
	}
	j.closed = true
	return nil, nil
}

func (s *Service) spawn(g *group, services []domain.LocalService, j *job) []*run {
	started := make([]*run, 0, len(services))
	for _, service := range services {
		s.step(j, stepStart, service.ID, "running")
		started = append(started, s.start(service, g.folder))
		s.step(j, stepStart, service.ID, "done")
		s.step(j, stepAnswer, service.ID, "running")
		if g.move == nil {
			s.leave(j, service.ID)
		}
	}
	return started
}

func (s *Service) leave(j *job, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.services = slices.DeleteFunc(slices.Clone(j.services), func(other string) bool { return other == id })
}

// refuse puts a problem on the services that joined a job, and not on the job's own.
func (s *Service) refuse(j *job, g *group, problem *Problem) {
	for _, service := range g.start {
		r := s.runFor(service, g.folder)
		s.mu.Lock()
		if !r.alive() {
			r.problem = problem
		}
		s.mu.Unlock()
		s.leave(j, service.ID)
	}
}

func (s *Service) restart(services []domain.LocalService, folder string) {
	for _, service := range services {
		s.start(service, folder)
	}
}

// undo takes a cancelled job back to what ran before it.
func (s *Service) undo(g *group, j *job, ran []domain.LocalService) {
	s.mu.Lock()
	keep := j.keep
	if g.move == nil {
		ran = slices.DeleteFunc(ran, func(service domain.LocalService) bool { return s.runs[service.ID].alive() })
	}
	s.mu.Unlock()
	if keep {
		return
	}
	if g.move != nil {
		for _, service := range g.start {
			s.mu.Lock()
			r := s.runs[service.ID]
			s.mu.Unlock()
			if r != nil {
				_ = s.stopRun(r)
			}
		}
	}
	if g.move != nil && !g.now.Same(*j.from) {
		back, err := comeBack(s.ctx, g.folder, *j.from)
		if err == nil {
			err = s.move(context.WithoutCancel(s.ctx), g, back)
		}
		if err != nil {
			s.deps.Logger.Warn("switch back after a cancel", "folder", g.folder, "err", err)
			return
		}
		if problem := s.install(s.ctx, g, g.start, j); problem != nil {
			return
		}
	}
	s.restart(ran, g.folder)
}

// Cancel stops what is happening in the services' clones and goes back.
func (s *Service) Cancel(ctx context.Context, project domain.ProjectID, ids []string) error {
	services, err := s.pick(ctx, project, ids)
	if err != nil {
		return err
	}
	for _, service := range services {
		folder, _ := top(ctx, service)
		s.mu.Lock()
		r := s.runs[service.ID]
		starting := r.alive() && !r.ready && r.problem == nil
		if j := s.jobs[folder]; j != nil && slices.Contains(j.services, service.ID) {
			starting = false
			if j.done() {
				delete(s.jobs, folder)
			} else {
				j.closed = true
				j.cancel()
			}
		}
		s.mu.Unlock()
		if starting {
			if err := s.stopRun(r); err != nil {
				return apierr.Conflict("LOCAL_SERVICE_NOT_STOPPED", service.Name+" did not stop: "+err.Error(), nil)
			}
		}
	}
	return nil
}

func (s *Service) forgetSeen(id domain.SessionID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.seen {
		if strings.HasPrefix(key, string(id)+"\x00") {
			delete(s.seen, key)
		}
	}
}
