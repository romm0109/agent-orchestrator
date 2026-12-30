package localservice

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/localrun"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	probeEvery     = 500 * time.Millisecond
	settleWithout  = 2 * time.Second
	portFreeWithin = 5 * time.Second
)

// Problem says why a service or a switch did not work.
type Problem struct {
	Code string
	// Detail is what the code is about: a package, a file, a port or git's words.
	Detail   string
	ExitCode int
	Lines    []string
	// Later is set when the service had been running.
	Later bool
}

// run is the last start of one service. Service.mu guards everything but log.
type run struct {
	log     *localrun.Log
	service domain.LocalService
	folder  string

	process  *localrun.Process
	from     int64
	ready    bool
	stopping bool
	problem  *Problem
	settled  chan struct{}
}

func (r *run) alive() bool { return r != nil && r.process.Alive() }

// runFor returns the service's run, creating it so its log exists before the start.
func (s *Service) runFor(service domain.LocalService, folder string) *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[service.ID]
	if r == nil {
		r = &run{log: &localrun.Log{}}
		s.runs[service.ID] = r
	}
	r.service, r.folder = service, folder
	return r
}

func (s *Service) start(service domain.LocalService, folder string) *run {
	r := s.runFor(service, folder)
	r.log.Say("$ " + service.Command)
	from := r.log.Mark()
	settled := make(chan struct{})
	var process *localrun.Process
	err := s.ctx.Err()
	if err == nil {
		process, err = localrun.Start(service.ID, service.Folder, service.Command, service.Env, r.log)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.process, r.from, r.ready, r.stopping, r.problem, r.settled = process, from, false, false, nil, settled
	if err != nil {
		r.problem = &Problem{Code: "start_failed", Detail: err.Error()}
		close(settled)
		return r
	}
	s.work.Go(func() { s.watch(r, process, settled) })
	return r
}

func (s *Service) watch(r *run, process *localrun.Process, settled chan struct{}) {
	service := r.service
	deadline := time.Now().Add(time.Duration(service.ReadySeconds) * time.Second)
	open := true
	settle := func(ready bool, problem *Problem) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.process != process {
			return
		}
		r.ready, r.problem = ready, problem
		if open {
			open = false
			close(settled)
		}
	}
	for {
		wait := probeEvery
		if !open {
			wait = 4 * probeEvery
		}
		select {
		case <-process.Done:
			s.ended(r, process, settle)
			return
		case <-time.After(wait):
		}
		answers := time.Since(process.Started) > settleWithout
		if service.Port != 0 {
			answers = localrun.Answers(s.ctx, service.Port, service.ReadyPath)
		}
		if answers {
			settle(true, nil)
			break
		}
		if open && time.Now().After(deadline) {
			settle(false, s.explain(r, &Problem{Code: "not_answering"}))
		}
	}
	<-process.Done
	s.ended(r, process, settle)
}

func (s *Service) explain(r *run, problem *Problem) *Problem {
	lines := r.log.After(r.from)
	reason := localrun.Explain(lines)
	if reason.Code != "" {
		problem.Code, problem.Detail = reason.Code, reason.Detail
	}
	lines = slices.DeleteFunc(lines, func(line localrun.Line) bool { return strings.TrimSpace(line.Text) == "" })
	from := max(0, len(lines)-problemLines)
	said := slices.IndexFunc(lines, func(line localrun.Line) bool { return line.Seq == reason.Seq })
	if said >= 0 && said < from {
		lines, from = append(lines[said:said+problemLines-1:said+problemLines-1], lines[len(lines)-1]), 0
	}
	for _, line := range lines[from:] {
		problem.Lines = append(problem.Lines, line.Text)
	}
	return problem
}

func (s *Service) ended(r *run, process *localrun.Process, settle func(bool, *Problem)) {
	s.mu.Lock()
	stopping, later := r.stopping || s.ctx.Err() != nil, r.ready
	s.mu.Unlock()
	if stopping {
		settle(false, nil)
		return
	}
	r.log.Say("The service ended with code " + strconv.Itoa(process.ExitCode()))
	problem := s.explain(r, &Problem{Code: "ended", ExitCode: process.ExitCode(), Later: later})
	settle(false, problem)
	if later {
		s.tell(r.service, process, problem)
	}
}

func (s *Service) tell(service domain.LocalService, process *localrun.Process, problem *Problem) {
	session, ok := s.orchestrator(s.ctx, service.ProjectID)
	if !ok || s.deps.Notify == nil {
		return
	}
	body := "It ended with code " + strconv.Itoa(problem.ExitCode) + "."
	if len(problem.Lines) > 0 {
		body += "\n\n" + problem.Lines[len(problem.Lines)-1]
	}
	if err := s.deps.Notify(s.ctx, ports.NotificationIntent{
		Type: domain.NotificationServiceStopped, SessionID: session.ID, ProjectID: service.ProjectID, CreatedAt: time.Now().UTC(),
		SessionDisplayName: session.DisplayName,
		SourceKey:          "service_stopped:" + service.ID + ":" + strconv.FormatInt(process.Started.UnixNano(), 36),
		Title:              service.Name + " stopped", Body: domain.SanitizeControlChars(body),
	}); err != nil {
		s.deps.Logger.Warn("notify about a stopped service", "service", service.ID, "err", err)
	}
}

func (s *Service) stopRun(r *run) error {
	s.mu.Lock()
	process := r.process
	r.stopping = true
	s.mu.Unlock()
	if process == nil {
		return nil
	}
	if process.Alive() {
		r.log.Say("Stopping")
	}
	if err := process.Stop(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.process == process {
		r.process, r.ready, r.problem = nil, false, nil
	}
	return nil
}

// stopServices stops the panel's own processes of services, with whatever is
// happening in their clones.
func (s *Service) stopServices(ctx context.Context, services []domain.LocalService) error {
	for _, service := range services {
		folder, _ := top(ctx, service)
		s.mu.Lock()
		j := s.jobs[folder]
		if j != nil && !slices.Contains(j.services, service.ID) {
			j = nil
		}
		if j != nil && !j.done() {
			j.keep, j.closed = true, true
			j.cancel()
		}
		s.mu.Unlock()
		if j != nil {
			select {
			case <-j.finished:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s.mu.Lock()
		r := s.runs[service.ID]
		if j != nil && s.jobs[folder] == j {
			delete(s.jobs, folder)
		}
		s.mu.Unlock()
		if r != nil {
			if err := s.stopRun(r); err != nil {
				return apierr.Conflict("LOCAL_SERVICE_NOT_STOPPED", service.Name+" did not stop: "+err.Error(), nil)
			}
		}
	}
	s.forgetPorts()
	return nil
}

func (s *Service) forgetPorts() {
	s.mu.Lock()
	s.ports = portLook{}
	s.mu.Unlock()
}

// Stop stops services; none named means all of the project's. One that was
// started outside the panel is stopped only when outside is set.
func (s *Service) Stop(ctx context.Context, project domain.ProjectID, ids []string, outside bool) error {
	services, err := s.pick(ctx, project, ids)
	if err != nil {
		return err
	}
	if err := s.stopServices(ctx, services); err != nil || !outside {
		return err
	}
	listeners := s.listeners(ctx, true)
	for _, service := range services {
		if pid, taken := listeners[service.Port]; taken && service.Port != 0 {
			if err := s.endOther(ctx, service.Port, pid); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) pick(ctx context.Context, project domain.ProjectID, ids []string) ([]domain.LocalService, error) {
	if err := s.checkProject(ctx, project); err != nil {
		return nil, err
	}
	services, err := s.services(ctx, project)
	if err != nil || len(ids) == 0 {
		return services, err
	}
	picked := slices.DeleteFunc(slices.Clone(services), func(service domain.LocalService) bool { return !slices.Contains(ids, service.ID) })
	if len(picked) < len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
		return nil, apierr.NotFound("LOCAL_SERVICE_NOT_FOUND", "This service is no longer in the project")
	}
	return picked, nil
}

// endOther stops a process the panel did not start, once the user agreed.
func (s *Service) endOther(ctx context.Context, port, pid int) error {
	if user := (Outside{PID: pid}); !user.Stoppable() {
		return apierr.Conflict("LOCAL_ADDRESS_TAKEN", "Port "+strconv.Itoa(port)+" is used by a program that can't be stopped from here. Stop it yourself, or give the service another port", nil)
	}
	defer s.forgetPorts()
	for _, force := range []bool{false, true} {
		if err := localrun.End(pid, force); err != nil {
			// Windows cannot ask a program without a window to stop, only end it.
			if !force {
				continue
			}
			return apierr.Conflict("LOCAL_ADDRESS_TAKEN", "The program on port "+strconv.Itoa(port)+" could not be stopped: "+err.Error(), nil)
		}
		if s.freed(ctx, port, pid) {
			return nil
		}
	}
	return apierr.Conflict("LOCAL_ADDRESS_TAKEN", "Another program took port "+strconv.Itoa(port)+" again", nil)
}

// freed waits until pid no longer listens on port.
func (s *Service) freed(ctx context.Context, port, pid int) bool {
	for deadline := time.Now().Add(portFreeWithin); time.Now().Before(deadline); {
		if now, taken := s.listeners(ctx, true)[port]; !taken || now != pid {
			return !taken
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(probeEvery / 2):
		}
	}
	return false
}
