package controllers

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apispec"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/envelope"
	"github.com/aoagents/agent-orchestrator/backend/internal/localrun"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/localservice"
)

const maxLocalServiceBody = 1 << 20

// LocalServiceManager is the controller-facing contract of the services a user runs on this computer.
type LocalServiceManager interface {
	Get(ctx context.Context, project domain.ProjectID) (localservice.Status, error)
	Add(ctx context.Context, project domain.ProjectID, cfg domain.LocalServiceConfig) (domain.LocalService, error)
	Update(ctx context.Context, project domain.ProjectID, id string, cfg domain.LocalServiceConfig) (domain.LocalService, error)
	Remove(ctx context.Context, project domain.ProjectID, id string) error
	Run(ctx context.Context, project domain.ProjectID, req localservice.Request) (localservice.Result, error)
	Stop(ctx context.Context, project domain.ProjectID, ids []string, outside bool) error
	Cancel(ctx context.Context, project domain.ProjectID, ids []string) error
	PutBack(ctx context.Context, project domain.ProjectID, commit string) error
	Targets(ctx context.Context, project domain.ProjectID) (tasks, branches []localservice.Target, err error)
	Logs(ctx context.Context, project domain.ProjectID, id string, after int64) ([]localrun.Line, error)
}

// LocalServicesController owns the routes of a project's local services.
type LocalServicesController struct {
	Svc LocalServiceManager
}

// Register mounts the local service routes on r.
func (c *LocalServicesController) Register(r chi.Router) {
	const services = "/projects/{id}/services"
	r.Group(func(r chi.Router) {
		r.Use(c.guard)
		r.Get(services, c.get)
		r.Post(services, c.add)
		r.Post(services+"/run", c.run)
		r.Post(services+"/stop", c.stop)
		r.Post(services+"/cancel", c.cancel)
		r.Post(services+"/put-back", c.putBack)
		r.Get(services+"/targets", c.targets)
		r.Put(services+"/{serviceId}", c.update)
		r.Delete(services+"/{serviceId}", c.remove)
		r.Get(services+"/{serviceId}/logs", c.logs)
	})
}

// LocalServiceIDParam names a local service in the path.
type LocalServiceIDParam struct {
	ServiceID string `path:"serviceId"`
}

// LocalServiceLogsQuery says which lines the caller already has.
type LocalServiceLogsQuery struct {
	After int64 `query:"after,omitempty" description:"Return the lines after this number."`
}

// LocalServiceSource is the code a folder holds: a worker's task when sessionId is set, else a branch, else a bare commit.
type LocalServiceSource struct {
	Branch        string           `json:"branch,omitempty"`
	SessionID     domain.SessionID `json:"sessionId,omitempty"`
	Commit        string           `json:"commit,omitempty"`
	Title         string           `json:"title,omitempty"`
	Files         int              `json:"files,omitempty" description:"How many files the task changed."`
	Database      bool             `json:"database,omitempty" description:"The task changes how the database is laid out, and the service uses the user's own database."`
	CommittedOnly bool             `json:"committedOnly,omitempty" description:"Only the worker's committed code could be copied."`
}

// LocalServiceProblem says why a service or a switch did not work.
type LocalServiceProblem struct {
	Code     string   `json:"code" enum:"address_taken,package_missing,file_missing,setting_missing,command_missing,ended,start_failed,not_answering,install_failed,switch_failed,not_stopped"`
	Detail   string   `json:"detail,omitempty" description:"What the code is about: a package, a file, a setting, a command, a port, or git's own words."`
	ExitCode int      `json:"exitCode,omitempty"`
	Lines    []string `json:"lines" description:"The last lines of output."`
	Later    bool     `json:"later,omitempty" description:"The service had been running before."`
}

// LocalServiceOutside is what uses a service's port without being started here.
type LocalServiceOutside struct {
	Port        int                `json:"port"`
	Folder      string             `json:"folder,omitempty"`
	Source      LocalServiceSource `json:"source"`
	ServiceID   string             `json:"serviceId,omitempty" description:"Set when it is another of the services."`
	ServiceName string             `json:"serviceName,omitempty"`
	CanStop     bool               `json:"canStop"`
}

// LocalServiceResponse is one service with what it does now.
type LocalServiceResponse struct {
	domain.LocalService
	State     localservice.State   `json:"state" enum:"stopped,starting,running,failed,not_answering,outside"`
	Clone     string               `json:"clone" description:"The folder that holds the code. Services with the same one switch together."`
	Problem   *LocalServiceProblem `json:"problem,omitempty"`
	Outside   *LocalServiceOutside `json:"outside,omitempty"`
	StartedAt time.Time            `json:"startedAt,omitzero"`
}

// LocalServiceStep is one step of a switch or a start.
type LocalServiceStep struct {
	Kind       localservice.StepKind `json:"kind" enum:"check,stop,switch,install,start,answer"`
	ServiceID  string                `json:"serviceId,omitempty"`
	Name       string                `json:"name,omitempty"`
	State      string                `json:"state" enum:"waiting,running,done,skipped,failed"`
	StartedAt  time.Time             `json:"startedAt,omitzero"`
	FinishedAt time.Time             `json:"finishedAt,omitzero"`
}

// LocalServiceSwitch is a running or failed switch or start in a folder.
type LocalServiceSwitch struct {
	From       *LocalServiceSource  `json:"from,omitempty"`
	To         *LocalServiceSource  `json:"to,omitempty" description:"Absent when the services only start."`
	Steps      []LocalServiceStep   `json:"steps"`
	Problem    *LocalServiceProblem `json:"problem,omitempty"`
	Running    bool                 `json:"running"`
	StartedAt  time.Time            `json:"startedAt"`
	ServiceIDs []string             `json:"serviceIds"`
}

// LocalServicePutAside is unfinished work taken out of a folder before a switch.
type LocalServicePutAside struct {
	ID    string             `json:"id"`
	From  LocalServiceSource `json:"from"`
	Files int                `json:"files"`
	At    time.Time          `json:"at"`
}

// LocalServiceClone is a folder of the user that services run from.
type LocalServiceClone struct {
	Folder     string                 `json:"folder"`
	Git        bool                   `json:"git" description:"False when the folder is in no clone, so it can't switch."`
	Now        LocalServiceSource     `json:"now"`
	Home       *LocalServiceSource    `json:"home,omitempty" description:"What the user had before the first switch. Absent when that is what it holds."`
	Newer      bool                   `json:"newer,omitempty" description:"The worker has newer code than the folder."`
	Unfinished int                    `json:"unfinished,omitempty"`
	PutAside   []LocalServicePutAside `json:"putAside"`
	Workers    []LocalServiceSource   `json:"workers" description:"Workers that work directly in this folder."`
	Switch     *LocalServiceSwitch    `json:"switch,omitempty"`
	Error      string                 `json:"error,omitempty"`
}

// LocalServicesResponse is everything a project's Services panel shows.
type LocalServicesResponse struct {
	Services []LocalServiceResponse `json:"services"`
	Clones   []LocalServiceClone    `json:"clones"`
}

// RunLocalServicesRequest starts services, after switching their folders when target is set.
type RunLocalServicesRequest struct {
	ServiceIDs   []string                `json:"serviceIds,omitempty" description:"Omit for all of the project's services."`
	Target       localservice.TargetKind `json:"target,omitempty" enum:"branch,task,home,update" description:"What to put into the folders first: a branch, a worker's task, the user's own branch, or the worker's newest code. Omit to keep what they hold."`
	Branch       string                  `json:"branch,omitempty"`
	SessionID    domain.SessionID        `json:"sessionId,omitempty"`
	Restart      bool                    `json:"restart,omitempty" description:"Also restart services that already run."`
	PutAside     bool                    `json:"putAside,omitempty" description:"The user agreed to put unfinished files aside."`
	StopOther    bool                    `json:"stopOther,omitempty" description:"The user agreed to stop what uses a service's port."`
	EvenIfWorker bool                    `json:"evenIfWorker,omitempty" description:"The user agreed to switch a folder a worker works in."`
	Allow        []string                `json:"allow,omitempty" description:"The allow values of the needs whose commands the user allows. Ignored from an agent."`
}

// LocalServiceNeed is a question to answer before anything changes.
type LocalServiceNeed struct {
	Kind        localservice.NeedKind `json:"kind" enum:"unfinished,worker,address,allow"`
	Folder      string                `json:"folder"`
	Now         LocalServiceSource    `json:"now"`
	Files       []string              `json:"files,omitempty"`
	TotalFiles  int                   `json:"totalFiles,omitempty"`
	Workers     []LocalServiceSource  `json:"workers,omitempty"`
	ServiceID   string                `json:"serviceId,omitempty"`
	ServiceName string                `json:"serviceName,omitempty"`
	Outside     *LocalServiceOutside  `json:"outside,omitempty"`
	Allow       string                `json:"allow,omitempty" description:"Identifies the commands to allow."`
	Commands    []string              `json:"commands,omitempty" description:"What an agent wants this service to run, with its settings."`
}

// RunLocalServicesResponse says what was started. When needs is not empty nothing changed: answer them and send the request again.
type RunLocalServicesResponse struct {
	Needs     []LocalServiceNeed `json:"needs"`
	Switched  []string           `json:"switched" description:"Folders that switch."`
	Unchanged []string           `json:"unchanged" description:"Services whose folder keeps what it holds, because the task or branch changes nothing there."`
}

// StopLocalServicesRequest stops services.
type StopLocalServicesRequest struct {
	ServiceIDs []string `json:"serviceIds,omitempty" description:"Omit for all of the project's services."`
	Outside    bool     `json:"outside,omitempty" description:"The user agreed to also stop what uses their ports without being started here."`
}

// CancelLocalServicesRequest cancels a switch or start and goes back.
type CancelLocalServicesRequest struct {
	ServiceIDs []string `json:"serviceIds,omitempty" description:"Omit for all of the project's services."`
}

// PutBackLocalFilesRequest names files that were put aside.
type PutBackLocalFilesRequest struct {
	ID string `json:"id"`
}

// LocalServiceTarget is a task or a branch the folders can hold.
type LocalServiceTarget struct {
	LocalServiceSource
	Folders []string  `json:"folders"`
	At      time.Time `json:"at"`
	Live    bool      `json:"live,omitempty"`
}

// LocalServiceTargetsResponse lists what the project's services can run.
type LocalServiceTargetsResponse struct {
	Tasks    []LocalServiceTarget `json:"tasks"`
	Branches []LocalServiceTarget `json:"branches"`
}

// LocalServiceLogLine is one line of a service's output.
type LocalServiceLogLine struct {
	Seq  int64  `json:"seq"`
	Text string `json:"text"`
}

// LocalServiceLogsResponse is a service's output.
type LocalServiceLogsResponse struct {
	Lines []LocalServiceLogLine `json:"lines"`
}

func (c *LocalServicesController) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case c.Svc == nil:
			apispec.NotImplemented(w, r, r.Method, chi.RouteContext(r.Context()).RoutePattern())
		case containerlink.FromContainer(r.RemoteAddr):
			envelope.WriteAPIError(w, r, http.StatusForbidden, "forbidden", "LOCAL_SERVICES_FROM_CONTAINER", "A worker in a container cannot run services on this computer", nil)
		default:
			r.Body = http.MaxBytesReader(w, r.Body, maxLocalServiceBody)
			next.ServeHTTP(w, r)
		}
	})
}

func localProject(r *http.Request) domain.ProjectID { return domain.ProjectID(chi.URLParam(r, "id")) }

func readLocalService(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := decodeJSON(r, in); err != nil {
		envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_JSON", "Invalid JSON body", nil)
		return false
	}
	return true
}

func writeLocalService(w http.ResponseWriter, r *http.Request, status int, body any, err error) {
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	envelope.WriteJSON(w, status, body)
}

func (c *LocalServicesController) get(w http.ResponseWriter, r *http.Request) {
	status, err := c.Svc.Get(r.Context(), localProject(r))
	writeLocalService(w, r, http.StatusOK, localServicesResponse(status), err)
}

func (c *LocalServicesController) add(w http.ResponseWriter, r *http.Request) {
	var in domain.LocalServiceConfig
	if readLocalService(w, r, &in) {
		service, err := c.Svc.Add(r.Context(), localProject(r), in)
		writeLocalService(w, r, http.StatusCreated, service, err)
	}
}

func (c *LocalServicesController) update(w http.ResponseWriter, r *http.Request) {
	var in domain.LocalServiceConfig
	if readLocalService(w, r, &in) {
		service, err := c.Svc.Update(r.Context(), localProject(r), chi.URLParam(r, "serviceId"), in)
		writeLocalService(w, r, http.StatusOK, service, err)
	}
}

func (c *LocalServicesController) remove(w http.ResponseWriter, r *http.Request) {
	if err := c.Svc.Remove(r.Context(), localProject(r), chi.URLParam(r, "serviceId")); err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *LocalServicesController) run(w http.ResponseWriter, r *http.Request) {
	var in RunLocalServicesRequest
	if !readLocalService(w, r, &in) {
		return
	}
	result, err := c.Svc.Run(r.Context(), localProject(r), localservice.Request{
		Services: in.ServiceIDs, Target: in.Target, Branch: in.Branch, SessionID: in.SessionID, Restart: in.Restart,
		PutAside: in.PutAside, StopOther: in.StopOther, EvenIfWorker: in.EvenIfWorker, Allow: in.Allow,
	})
	out := RunLocalServicesResponse{Needs: []LocalServiceNeed{}, Switched: append([]string{}, result.Switched...), Unchanged: append([]string{}, result.Unchanged...)}
	for _, need := range result.Needs {
		view := LocalServiceNeed{Kind: need.Kind, Folder: need.Folder, Now: localSource(need.Now), Files: need.Files, TotalFiles: need.Total, Workers: localSources(need.Workers), Outside: localOutside(need.User)}
		if need.Service != nil {
			view.ServiceID, view.ServiceName = need.Service.ID, need.Service.Name
		}
		if need.Kind == localservice.NeedAllow {
			view.Folder, view.Allow, view.Commands = need.Service.Folder, need.Service.Commands(), localCommands(need.Service.LocalServiceConfig)
		}
		out.Needs = append(out.Needs, view)
	}
	writeLocalService(w, r, http.StatusOK, out, err)
}

func (c *LocalServicesController) stop(w http.ResponseWriter, r *http.Request) {
	var in StopLocalServicesRequest
	if readLocalService(w, r, &in) {
		c.after(w, r, c.Svc.Stop(r.Context(), localProject(r), in.ServiceIDs, in.Outside))
	}
}

func (c *LocalServicesController) cancel(w http.ResponseWriter, r *http.Request) {
	var in CancelLocalServicesRequest
	if readLocalService(w, r, &in) {
		c.after(w, r, c.Svc.Cancel(r.Context(), localProject(r), in.ServiceIDs))
	}
}

func (c *LocalServicesController) putBack(w http.ResponseWriter, r *http.Request) {
	var in PutBackLocalFilesRequest
	if readLocalService(w, r, &in) {
		c.after(w, r, c.Svc.PutBack(r.Context(), localProject(r), in.ID))
	}
}

func (c *LocalServicesController) after(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		envelope.WriteError(w, r, err)
		return
	}
	c.get(w, r)
}

func (c *LocalServicesController) targets(w http.ResponseWriter, r *http.Request) {
	tasks, branches, err := c.Svc.Targets(r.Context(), localProject(r))
	writeLocalService(w, r, http.StatusOK, LocalServiceTargetsResponse{Tasks: localTargets(tasks), Branches: localTargets(branches)}, err)
}

func (c *LocalServicesController) logs(w http.ResponseWriter, r *http.Request) {
	after := int64(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		var err error
		if after, err = strconv.ParseInt(raw, 10, 64); err != nil || after < 0 {
			envelope.WriteAPIError(w, r, http.StatusBadRequest, "bad_request", "INVALID_AFTER", "after must be a line number", nil)
			return
		}
	}
	lines, err := c.Svc.Logs(r.Context(), localProject(r), chi.URLParam(r, "serviceId"), after)
	out := LocalServiceLogsResponse{Lines: make([]LocalServiceLogLine, 0, len(lines))}
	for _, line := range lines {
		out.Lines = append(out.Lines, LocalServiceLogLine{Seq: line.Seq, Text: line.Text})
	}
	writeLocalService(w, r, http.StatusOK, out, err)
}

func localCommands(cfg domain.LocalServiceConfig) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Env)) {
		out = append(out, name+"="+cfg.Env[name])
	}
	if cfg.Install != domain.LocalInstallNever && cfg.InstallCommand != "" {
		out = append(out, cfg.InstallCommand)
	}
	return append(out, cfg.Command)
}

func localSource(source domain.LocalSource) LocalServiceSource {
	return LocalServiceSource{
		Branch: source.Branch, SessionID: source.SessionID, Commit: source.Commit, Title: source.Title,
		Files: source.Files, Database: source.Database, CommittedOnly: source.CommittedOnly,
	}
}

func localSourcePtr(source *domain.LocalSource) *LocalServiceSource {
	if source == nil {
		return nil
	}
	out := localSource(*source)
	return &out
}

func localSources(sources []domain.LocalSource) []LocalServiceSource {
	out := make([]LocalServiceSource, 0, len(sources))
	for _, source := range sources {
		out = append(out, localSource(source))
	}
	return out
}

func localTargets(targets []localservice.Target) []LocalServiceTarget {
	out := make([]LocalServiceTarget, 0, len(targets))
	for _, target := range targets {
		out = append(out, LocalServiceTarget{LocalServiceSource: localSource(target.Source), Folders: target.Folders, At: target.At, Live: target.Live})
	}
	return out
}

func localProblem(problem *localservice.Problem) *LocalServiceProblem {
	if problem == nil {
		return nil
	}
	return &LocalServiceProblem{Code: problem.Code, Detail: problem.Detail, ExitCode: problem.ExitCode, Lines: append([]string{}, problem.Lines...), Later: problem.Later}
}

func localOutside(outside *localservice.Outside) *LocalServiceOutside {
	if outside == nil {
		return nil
	}
	out := &LocalServiceOutside{Port: outside.Port, Folder: outside.Folder, Source: localSource(outside.Source), CanStop: outside.Stoppable()}
	if outside.Service != nil {
		out.ServiceID, out.ServiceName = outside.Service.ID, outside.Service.Name
	}
	return out
}

func localServicesResponse(status localservice.Status) LocalServicesResponse {
	out := LocalServicesResponse{Services: make([]LocalServiceResponse, 0, len(status.Services)), Clones: make([]LocalServiceClone, 0, len(status.Clones))}
	for _, service := range status.Services {
		out.Services = append(out.Services, LocalServiceResponse{
			LocalService: service.Service, State: service.State, Clone: service.Clone,
			Problem: localProblem(service.Problem), Outside: localOutside(service.Outside), StartedAt: service.StartedAt,
		})
	}
	for _, clone := range status.Clones {
		view := LocalServiceClone{
			Folder: clone.Folder, Git: clone.Git, Now: localSource(clone.Now), Home: localSourcePtr(clone.Home), Newer: clone.Newer,
			Unfinished: clone.Unfinished, PutAside: make([]LocalServicePutAside, 0, len(clone.PutAside)), Workers: localSources(clone.Workers), Error: clone.Error,
		}
		for _, aside := range clone.PutAside {
			view.PutAside = append(view.PutAside, LocalServicePutAside{ID: aside.Commit, From: localSource(aside.From), Files: aside.Files, At: aside.At})
		}
		if sw := clone.Switch; sw != nil {
			view.Switch = &LocalServiceSwitch{From: localSourcePtr(sw.From), To: localSourcePtr(sw.To), Steps: make([]LocalServiceStep, 0, len(sw.Steps)), Problem: localProblem(sw.Problem), Running: sw.Running, StartedAt: sw.StartedAt, ServiceIDs: append([]string{}, sw.Services...)}
			for _, step := range sw.Steps {
				view.Switch.Steps = append(view.Switch.Steps, LocalServiceStep{Kind: step.Kind, ServiceID: step.ServiceID, Name: step.Name, State: step.State, StartedAt: step.StartedAt, FinishedAt: step.FinishedAt})
			}
		}
		out.Clones = append(out.Clones, view)
	}
	return out
}
