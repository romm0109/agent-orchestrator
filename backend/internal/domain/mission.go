package domain

import "time"

// MissionAssignee says who does a mission.
type MissionAssignee string

const (
	// MissionForAgents is done by workers.
	MissionForAgents MissionAssignee = "agents"
	// MissionForMe is done by the user.
	MissionForMe MissionAssignee = "me"
)

// Valid reports a known assignee.
func (a MissionAssignee) Valid() bool { return a == MissionForAgents || a == MissionForMe }

// MissionCreator says who wrote a mission.
type MissionCreator string

const (
	// MissionByUser was written by the user.
	MissionByUser MissionCreator = "user"
	// MissionByOrchestrator was suggested by the project's orchestrator.
	MissionByOrchestrator MissionCreator = "orchestrator"
)

// MissionState is where the user put a mission.
type MissionState string

const (
	// MissionSuggested waits for the user's OK.
	MissionSuggested MissionState = "suggested"
	// MissionTodo is planned and not started.
	MissionTodo MissionState = "todo"
	// MissionInProgress was started by the user.
	MissionInProgress MissionState = "in_progress"
	// MissionDone is finished.
	MissionDone MissionState = "done"
	// MissionDismissed is off the board. It is kept so that it can come back and is not suggested again.
	MissionDismissed MissionState = "dismissed"
)

// Valid reports a known state.
func (s MissionState) Valid() bool {
	switch s {
	case MissionSuggested, MissionTodo, MissionInProgress, MissionDone, MissionDismissed:
		return true
	}
	return false
}

// Mission is one piece of work the user planned or the orchestrator suggested.
type Mission struct {
	ID        string
	ProjectID ProjectID
	Title     string
	Details   string
	Assignee  MissionAssignee
	CreatedBy MissionCreator
	Reason    string
	State     MissionState
	Position  int64
	CreatedAt time.Time
	UpdatedAt time.Time
	DoneAt    time.Time
	Workers   []SessionID
}
