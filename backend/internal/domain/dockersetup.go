package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	// DockerSetupVersion is the only setup format so far.
	DockerSetupVersion = 1
	// MaxDockerSetupBytes caps a setup, which a person reads before approving it.
	MaxDockerSetupBytes = 64 * 1024
	// MaxDockerApps caps the apps, which each get a port.
	MaxDockerApps = 10

	maxDockerServices     = 10
	maxDockerReadySeconds = 900
	maxDockerAbout        = 200
)

// DockerSetup tells a Docker mode container how to run a project's app.
type DockerSetup struct {
	Version  int               `json:"version"`
	Packages []string          `json:"packages,omitempty" description:"Debian packages to install."`
	Install  []string          `json:"install,omitempty" description:"Commands that install tools as root while the image is built, without the project's files."`
	Env      map[string]string `json:"env,omitempty" description:"Variables for everything in the container. A value can use another one, such as $PATH."`
	Folders  []string          `json:"folders,omitempty" description:"Folders kept inside the container, such as node_modules."`
	Prepare  []string          `json:"prepare,omitempty" description:"Commands that install the project's packages in each worker."`
	Services []DockerService   `json:"services,omitempty"`
	Data     []string          `json:"data,omitempty" description:"Commands that load the sample data once the services run."`
	Apps     []DockerApp       `json:"apps,omitempty"`
	Test     []string          `json:"test,omitempty" description:"Commands that run the tests."`
	About    map[string]string `json:"about,omitempty" description:"What prepare, data, test, a service or an app is, in plain words for the user who approves the setup."`
}

// DockerService runs beside a worker's container and answers at localhost.
type DockerService struct {
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Port    int               `json:"port,omitempty" description:"The port that answers once the service is ready."`
	Ready   string            `json:"ready,omitempty" description:"A command in the service's container that succeeds once it is ready."`
	Data    []string          `json:"data,omitempty" description:"Folders with data to keep, besides those the image names."`
}

// DockerApp is one app of the project, with its own address on the computer.
type DockerApp struct {
	Name         string `json:"name"`
	Run          string `json:"run"`
	Port         int    `json:"port"`
	Path         string `json:"path,omitempty"`
	Kind         string `json:"kind,omitempty" enum:"app,api" description:"An api does not open in the browser panel."`
	ReadySeconds int    `json:"readySeconds,omitempty"`
}

// DockerTryState says how a setup's try-out went.
type DockerTryState string

// The states of a try-out.
const (
	DockerTryRunning DockerTryState = "running"
	DockerTryPassed  DockerTryState = "passed"
	DockerTryFailed  DockerTryState = "failed"
)

// DockerTry is one try-out of a setup in a throwaway container.
type DockerTry struct {
	Digest       string         `json:"digest"`
	State        DockerTryState `json:"state" enum:"running,passed,failed"`
	Step         string         `json:"step,omitempty" description:"What it is doing, or where it failed."`
	Error        string         `json:"error,omitempty"`
	Log          string         `json:"log,omitempty"`
	MemoryBytes  int64          `json:"memoryBytes,omitempty" description:"The most memory the container and its services used."`
	ServiceBytes int64          `json:"serviceMemoryBytes,omitempty" description:"The most memory the services alone used."`
	StartedAt    time.Time      `json:"startedAt"`
	FinishedAt   time.Time      `json:"finishedAt,omitzero"`
}

// DockerMemoryUse is the most memory a try-out used.
type DockerMemoryUse struct{ Total, Services int64 }

// DockerSetupRecord is what a project's Docker mode runs and what waits for the user.
type DockerSetupRecord struct {
	ProjectID  ProjectID
	Approved   *DockerSetup
	ApprovedAt time.Time
	Proposed   *DockerSetup
	ProposedBy SessionID
	ProposedAt time.Time
	Try        *DockerTry
}

// Digest identifies a setup's exact content.
func (s DockerSetup) Digest() string {
	data, _ := json.Marshal(s)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

// ParseDockerSetup reads and checks a setup. A field that is not part of the
// format is refused, so a setup cannot ask for the computer's folders or Docker.
func ParseDockerSetup(data []byte) (DockerSetup, error) {
	var setup DockerSetup
	if len(data) > MaxDockerSetupBytes {
		return setup, errors.Errorf("the setup is larger than %d KB", MaxDockerSetupBytes/1024)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&setup); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return setup, errors.Errorf("%w. A setup has only the documented fields: it cannot share the computer's folders or control Docker", err)
		}
		return setup, errors.Errorf("the setup is not valid JSON: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return setup, errors.New("the setup has text after its JSON object")
	}
	return setup, setup.Validate()
}

var (
	dockerPackage = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*(=[0-9A-Za-z.+:~-]+)?$`)
	dockerName    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	dockerImage   = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._/:@-]*$`)
	dockerPath    = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	dockerFolder  = regexp.MustCompile(`^[A-Za-z0-9._@/ -]+$`)
)

// Validate reports the first thing in the setup that Docker mode cannot run.
func (s DockerSetup) Validate() error {
	if s.Version != DockerSetupVersion {
		return errors.Errorf("version: must be %d", DockerSetupVersion)
	}
	for _, name := range s.Packages {
		if !dockerPackage.MatchString(name) {
			return errors.Errorf("packages: %q is not a Debian package name", name)
		}
	}
	for field, commands := range map[string][]string{"install": s.Install, "prepare": s.Prepare, "data": s.Data, "test": s.Test} {
		for _, command := range commands {
			if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
				return errors.Errorf("%s: a command is empty", field)
			}
		}
	}
	if err := validateDockerEnv("env", s.Env); err != nil {
		return err
	}
	for i, folder := range s.Folders {
		if err := validateRepoRelative(folder); err != nil || !dockerFolder.MatchString(folder) || path.Clean(folder) != folder || slices.Contains(strings.Split(folder, "/"), ".git") {
			return errors.Errorf("folders: %q must be a plain path inside the project", folder)
		}
		for _, other := range s.Folders[:i] {
			if folder == other || strings.HasPrefix(folder, other+"/") || strings.HasPrefix(other, folder+"/") {
				return errors.Errorf("folders: %q and %q overlap", other, folder)
			}
		}
	}
	if len(s.Services) > maxDockerServices || len(s.Apps) > MaxDockerApps {
		return errors.Errorf("a setup has at most %d services and %d apps", maxDockerServices, MaxDockerApps)
	}
	names, ports := map[string]bool{}, map[int]string{}
	for _, service := range s.Services {
		if err := service.validate(); err != nil {
			return errors.Errorf("service %q: %w", service.Name, err)
		}
		if names[service.Name] {
			return errors.Errorf("service %q is there twice", service.Name)
		}
		names[service.Name] = true
		if service.Port != 0 {
			if ports[service.Port] != "" {
				return errors.Errorf("%s and %s both use port %d", ports[service.Port], service.Name, service.Port)
			}
			ports[service.Port] = service.Name
		}
	}
	names = map[string]bool{}
	for _, app := range s.Apps {
		if err := app.validate(); err != nil {
			return errors.Errorf("app %q: %w", app.Name, err)
		}
		if names[app.Name] {
			return errors.Errorf("app %q is there twice", app.Name)
		}
		names[app.Name] = true
		if ports[app.Port] != "" {
			return errors.Errorf("%s and %s both use port %d", ports[app.Port], app.Name, app.Port)
		}
		ports[app.Port] = app.Name
	}
	for key, words := range s.About {
		if key != "prepare" && key != "data" && key != "test" && !names[key] && !slices.ContainsFunc(s.Services, func(service DockerService) bool { return service.Name == key }) {
			return errors.Errorf("about: %q is not prepare, data, test, a service or an app", key)
		}
		if strings.TrimSpace(words) == "" || len(words) > maxDockerAbout || strings.ContainsAny(words, "\r\n\x00") {
			return errors.Errorf("about: %q must be one line of at most %d characters", key, maxDockerAbout)
		}
	}
	return nil
}

func (s DockerService) validate() error {
	switch {
	case !dockerName.MatchString(s.Name):
		return errors.New("the name must be lowercase letters, digits and dashes")
	case !dockerImage.MatchString(s.Image):
		return errors.Errorf("%q is not an image name", s.Image)
	case s.Port < 0 || s.Port > 65535 || dockerReservedPort(s.Port):
		return errors.Errorf("port %d cannot be used", s.Port)
	case s.Port == 0 && strings.TrimSpace(s.Ready) == "":
		return errors.New("give a port or a ready command, so the app can wait for it")
	}
	for _, folder := range s.Data {
		if !dockerPath.MatchString(folder) || path.Clean(folder) != folder {
			return errors.Errorf("data: %q must be a plain absolute path in the service's container", folder)
		}
	}
	return validateDockerEnv("env", s.Env)
}

func (a DockerApp) validate() error {
	switch {
	case !dockerName.MatchString(a.Name):
		return errors.New("the name must be lowercase letters, digits and dashes")
	case strings.TrimSpace(a.Run) == "" || strings.ContainsRune(a.Run, 0):
		return errors.New("run is empty")
	case a.Port < 1 || a.Port > 65535 || dockerReservedPort(a.Port):
		return errors.Errorf("port %d cannot be used", a.Port)
	case a.Path != "" && (!strings.HasPrefix(a.Path, "/") || strings.ContainsAny(a.Path, " \t\r\n\x00")):
		return errors.New("path must start with /")
	case a.Kind != "" && a.Kind != "app" && a.Kind != "api":
		return errors.New("kind must be app or api")
	case a.ReadySeconds < 0 || a.ReadySeconds > maxDockerReadySeconds:
		return errors.Errorf("readySeconds must be from 1 to %d", maxDockerReadySeconds)
	}
	return nil
}

// The container's link to the daemon and the apps' published ports are here.
func dockerReservedPort(port int) bool { return port >= 43100 && port < 43300 }

func validateDockerEnv(field string, env map[string]string) error {
	for name, value := range env {
		if !validEnvName(name) || strings.ContainsAny(value, "\r\n\x00") {
			return errors.Errorf("%s: %q has an invalid name or value", field, name)
		}
		if strings.HasPrefix(strings.ToUpper(name), "AO_") {
			return errors.Errorf("%s: %q starts with AO_, which is reserved", field, name)
		}
	}
	return nil
}
