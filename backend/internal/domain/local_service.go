package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// LocalInstallMode says when a service's packages are installed before it starts.
type LocalInstallMode string

const (
	// LocalInstallChanged installs only when the package files differ from what is installed.
	LocalInstallChanged LocalInstallMode = "changed"
	// LocalInstallNever leaves the packages to the user.
	LocalInstallNever LocalInstallMode = "never"
	// LocalInstallAlways installs before every start.
	LocalInstallAlways LocalInstallMode = "always"
)

const (
	defaultLocalReadySeconds = 60
	maxLocalReadySeconds     = 3600
)

// LocalServiceConfig is how one service of a project runs on this computer.
type LocalServiceConfig struct {
	Name           string            `json:"name"`
	Folder         string            `json:"folder" description:"Absolute folder in the user's own clone where the commands run."`
	Command        string            `json:"command" description:"Shell command that starts the service and keeps running."`
	Port           int               `json:"port,omitempty" description:"Port the service answers on. Omit when it has none."`
	ReadyPath      string            `json:"readyPath,omitempty" description:"Path that must answer before the service counts as running. Omit to only wait for the port."`
	ReadySeconds   int               `json:"readySeconds,omitempty" description:"How long to wait for the first answer. Omit for 60."`
	Install        LocalInstallMode  `json:"install,omitempty" enum:"changed,never,always" description:"When packages are installed before a start. Omit for changed: only when the package files differ from what is installed."`
	InstallCommand string            `json:"installCommand,omitempty" description:"Omit to pick the command from the lockfile."`
	Env            map[string]string `json:"env,omitempty" description:"Settings for this service only."`
}

// LocalService is one service the user runs on this computer.
type LocalService struct {
	ID        string    `json:"id"`
	ProjectID ProjectID `json:"projectId"`
	LocalServiceConfig
	AskedBy   SessionID `json:"askedBy,omitempty" description:"The agent that wrote these commands. They run once the user allows them."`
	CreatedAt time.Time `json:"createdAt"`
}

// Commands identifies what the service runs, so that the user allows exactly that.
func (c LocalServiceConfig) Commands() string {
	raw, _ := json.Marshal([]any{c.Folder, c.Command, c.Install, c.InstallCommand, c.Env})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

var (
	drivePath   = regexp.MustCompile(`^/?[A-Za-z]:[/\\]`)
	gitBashPath = regexp.MustCompile(`(?i)^/?[a-z]:/(?:[^/]+/)*?(?:git|portablegit|msys2|msys64|cygwin|cygwin64)(?:/current|/\d[\w.]*)?(/.*)$`)
)

// WebPath starts path with a slash. Git Bash turns a path given to a command,
// such as /live, into C:/Program Files/Git/live; WebPath turns it back.
func WebPath(path string) string {
	if match := gitBashPath.FindStringSubmatch(strings.ReplaceAll(path, `\`, "/")); match != nil {
		return match[1]
	}
	if path != "" && !strings.HasPrefix(path, "/") {
		return "/" + path
	}
	return path
}

// Normalized trims the config, fills in the defaults and refuses what cannot run.
func (c LocalServiceConfig) Normalized() (LocalServiceConfig, error) {
	c.Name, c.Folder, c.Command = strings.TrimSpace(c.Name), strings.TrimSpace(c.Folder), strings.TrimSpace(c.Command)
	c.ReadyPath, c.InstallCommand = strings.TrimSpace(c.ReadyPath), strings.TrimSpace(c.InstallCommand)
	switch {
	case c.Name == "" || len(c.Name) > 80 || strings.ContainsAny(c.Name, "\n\r\x00"):
		return c, errors.New("give the service a name of at most 80 characters")
	case !filepath.IsAbs(c.Folder):
		return c, errors.New("the folder must be a full path")
	case c.Command == "" || strings.ContainsRune(c.Command, 0):
		return c, errors.New("give the command that starts the service")
	case c.Port < 0 || c.Port > 65535:
		return c, errors.New("the port must be between 1 and 65535")
	case c.ReadySeconds < 0 || c.ReadySeconds > maxLocalReadySeconds:
		return c, errors.New("the wait must be between 1 and 3600 seconds")
	}
	c.Folder = filepath.Clean(c.Folder)
	if c.ReadyPath = WebPath(c.ReadyPath); drivePath.MatchString(c.ReadyPath) {
		return c, errors.New("the path that must answer is a folder on this computer. Give it without the first slash, such as live, because Git Bash changes /live")
	}
	if c.ReadySeconds == 0 {
		c.ReadySeconds = defaultLocalReadySeconds
	}
	switch c.Install {
	case "":
		c.Install = LocalInstallChanged
	case LocalInstallChanged, LocalInstallNever, LocalInstallAlways:
	default:
		return c, errors.New("install packages must be changed, never or always")
	}
	for name, value := range c.Env {
		if name == "" || strings.ContainsAny(name, "=\x00 \n") || strings.ContainsRune(value, 0) {
			return c, errors.Errorf("%q is not a valid setting name", name)
		}
	}
	return c, nil
}

// LocalSource is the code a clone holds: a branch, a worker's task, or a bare commit.
type LocalSource struct {
	Branch    string    `json:"branch,omitempty"`
	SessionID SessionID `json:"sessionId,omitempty"`
	Commit    string    `json:"commit,omitempty"`
	Title     string    `json:"title,omitempty"`
	Files     int       `json:"files,omitempty"`
	Database  bool      `json:"database,omitempty"`
	// CommittedOnly is set when the worker's unfinished files could not be copied.
	CommittedOnly bool `json:"committedOnly,omitempty"`
	// Seen identifies the worker's files when they were copied.
	Seen string `json:"seen,omitempty"`
}

// Same reports whether both name the same branch, task or commit.
func (s LocalSource) Same(other LocalSource) bool {
	switch {
	case s.SessionID != "" || other.SessionID != "":
		return s.SessionID == other.SessionID
	case s.Branch != "" || other.Branch != "":
		return s.Branch == other.Branch
	default:
		return s.Commit == other.Commit
	}
}

// LocalPutAside is unfinished work taken out of a clone before a switch.
type LocalPutAside struct {
	From   LocalSource `json:"from"`
	Commit string      `json:"commit"`
	Files  int         `json:"files"`
	At     time.Time   `json:"at"`
}

// LocalFolderState is what Orchestrator knows about one clone.
type LocalFolderState struct {
	// Home is what the user had checked out before Orchestrator first switched the clone.
	Home     *LocalSource    `json:"home,omitempty"`
	Source   *LocalSource    `json:"source,omitempty"`
	PutAside []LocalPutAside `json:"putAside,omitempty"`
	// Installed maps an install (its folder and command) to the package files it ran for.
	Installed map[string]string `json:"installed,omitempty"`
}
