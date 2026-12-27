package domain

import (
	"slices"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// PluginID is a plugin's permanent id, written "author.name".
type PluginID string

// PluginUses lists what a plugin asks Orchestrator for.
type PluginUses struct {
	Events  []string `json:"events,omitempty"`
	Actions []string `json:"actions,omitempty"`
	UI      []string `json:"ui,omitempty"`
}

// Covers reports whether u already holds everything in next.
func (u PluginUses) Covers(next PluginUses) bool {
	return covers(u.Events, next.Events) && covers(u.Actions, next.Actions) && covers(u.UI, next.UI)
}

func covers(have, want []string) bool {
	return !slices.ContainsFunc(want, func(name string) bool { return !slices.Contains(have, name) })
}

// PluginRecord is what the user decided about one plugin. What it is doing now
// is derived from this, its folder and its process.
type PluginRecord struct {
	ID      PluginID
	Enabled bool
	// ApprovedHash identifies the exact code the user approved.
	ApprovedHash string
	ApprovedUses PluginUses
	AllProjects  bool
	ProjectIDs   []ProjectID
	ReloadOnSave bool
	UpdatedAt    time.Time
}

// OnFor reports whether the plugin covers a project.
func (r PluginRecord) OnFor(project ProjectID) bool {
	return r.AllProjects || slices.Contains(r.ProjectIDs, project)
}

// PluginStorageLimit is how many bytes one plugin may save.
const PluginStorageLimit = 5 << 20

// ErrPluginStorageFull reports a save that would pass PluginStorageLimit.
var ErrPluginStorageFull = errors.New("plugin storage is full (5 MB)")
