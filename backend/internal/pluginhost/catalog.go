package pluginhost

import (
	"encoding/json"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// EventSpec is one event a plugin can listen to.
type EventSpec struct {
	Name string
	// Sample is the made-up event `ao plugin test` sends.
	Sample any
}

// ActionSpec is one action a plugin can ask for. In the ao object it is a
// method with the same name.
type ActionSpec struct {
	Name string
	// Validate refuses input the action can't use. Optional.
	Validate func(input json.RawMessage) error
	// Sample is what the stand-in app of `ao plugin test` answers.
	Sample any
}

// PlaceSpec is one named place where a plugin can add UI.
type PlaceSpec struct {
	Name string
}

// WorkerEvent is the data of the worker events.
type WorkerEvent struct {
	WorkerID   domain.SessionID `json:"workerId"`
	WorkerName string           `json:"workerName"`
	ProjectID  domain.ProjectID `json:"projectId"`
}

// EventWorkerStarted fires when a worker is created.
const EventWorkerStarted = "worker.started"

// ActionNotify shows a notification.
const ActionNotify = "notify"

// Events, Actions and Places are everything this version offers. A plugin that
// lists anything else in uses is refused.
var (
	Events = []EventSpec{
		{Name: EventWorkerStarted, Sample: WorkerEvent{WorkerID: "sample-1", WorkerName: "Sample worker", ProjectID: "sample"}},
	}
	Actions = []ActionSpec{
		{Name: ActionNotify, Validate: func(input json.RawMessage) error { _, err := ReadNotify(input); return err }},
	}
	Places = []PlaceSpec{}
)

// Event returns an event's spec.
func Event(name string) (EventSpec, bool) {
	i := slices.IndexFunc(Events, func(e EventSpec) bool { return e.Name == name })
	if i < 0 {
		return EventSpec{}, false
	}
	return Events[i], true
}

// Action returns an action's spec.
func Action(name string) (ActionSpec, bool) {
	i := slices.IndexFunc(Actions, func(a ActionSpec) bool { return a.Name == name })
	if i < 0 {
		return ActionSpec{}, false
	}
	return Actions[i], true
}
