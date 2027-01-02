package pluginhost

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	maxStepName      = 100
	maxCommand       = 20000
	maxMessage       = 100000
	maxQuestion      = 2000
	maxOptions       = 6
	maxOption        = 60
	maxReviewerName  = 200
	maxStepResult    = 1 << 20
	defaultRunLimit  = 30
	maxRunLimit      = 24 * 60
	maxWorkerNameLen = 80
)

// StepCustom is the kind of a step that runs the plugin's own code.
const StepCustom = "step"

// StepCall is the params of the "step", "step.begin" and "step.end" methods.
type StepCall struct {
	Workflow string          `json:"workflow"`
	Name     string          `json:"name"`
	Action   string          `json:"action,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// StepBegun is the answer to "step.begin". A step that already ended is not
// run again.
type StepBegun struct {
	Done   bool            `json:"done"`
	Result json.RawMessage `json:"result,omitempty"`
}

// EventCall is the params of the "event" method.
type EventCall struct {
	Name     string `json:"name"`
	Event    any    `json:"event"`
	Workflow string `json:"workflow"`
}

// EventOutcome is how the plugin's functions for one event ended.
type EventOutcome struct {
	OK bool `json:"ok"`
	// Step is the step whose failure ended them, if any.
	Step    string `json:"step,omitempty"`
	Message string `json:"message,omitempty"`
	Stack   string `json:"stack,omitempty"`
}

// ReadCall is the params of the "read" method.
type ReadCall struct {
	What      string           `json:"what"`
	ProjectID domain.ProjectID `json:"projectId"`
	WorkerID  domain.SessionID `json:"workerId"`
}

// RunInput is the input of the run action.
type RunInput struct {
	Command        string  `json:"command"`
	TimeoutMinutes float64 `json:"timeoutMinutes,omitempty"`
}

// Limit is how long the command may take.
func (in RunInput) Limit() time.Duration {
	return time.Duration(in.TimeoutMinutes * float64(time.Minute))
}

// RunResult is the result of the run action.
type RunResult struct {
	OK       bool   `json:"ok"`
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output"`
}

// ReviewInput is the input of the review action.
type ReviewInput struct {
	Reviewer string `json:"reviewer"`
}

// ReviewResult is the result of the review action.
type ReviewResult struct {
	Verdict string `json:"verdict"`
	Body    string `json:"body"`
}

// AskInput is the input of the ask action.
type AskInput struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// SendBackInput is the input of the sendBack action.
type SendBackInput struct {
	Message string `json:"message"`
}

// MessageInput is the input of the message action.
type MessageInput struct {
	WorkerID domain.SessionID `json:"workerId"`
	Message  string           `json:"message"`
}

// StartWorkerInput is the input of the startWorker action.
type StartWorkerInput struct {
	ProjectID domain.ProjectID `json:"projectId"`
	Prompt    string           `json:"prompt"`
	Name      string           `json:"name,omitempty"`
	Agent     string           `json:"agent,omitempty"`
	Model     string           `json:"model,omitempty"`
	Effort    string           `json:"effort,omitempty"`
	Branch    string           `json:"branch,omitempty"`
	// BaseBranch is the branch the worker starts from.
	BaseBranch string `json:"baseBranch,omitempty"`
}

// StartWorkerResult is the result of the startWorker action.
type StartWorkerResult struct {
	WorkerID domain.SessionID `json:"workerId"`
}

func invalid(format string, args ...any) error {
	return &CallError{Code: "INVALID_INPUT", Message: fmt.Sprintf(format, args...)}
}

func textBetween(what, value string, limit int) error {
	if n := utf8.RuneCountInString(value); n == 0 || n > limit {
		return invalid("%s must have 1 to %d characters", what, limit)
	}
	return nil
}

// ReadStep reads and checks the params of the step methods.
func ReadStep(params json.RawMessage) (StepCall, error) {
	var call StepCall
	if err := json.Unmarshal(params, &call); err != nil {
		return call, invalid("a step needs a name")
	}
	if len(call.Result) > maxStepResult {
		return call, invalid("a step's result can have at most 1 MB")
	}
	return call, textBetween("a step's name", call.Name, maxStepName)
}

// ReadRun reads and checks the input of the run action.
func ReadRun(input json.RawMessage) (RunInput, error) {
	in := RunInput{TimeoutMinutes: defaultRunLimit}
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("run needs a command as text, and timeoutMinutes as a number")
	}
	if in.TimeoutMinutes <= 0 || in.TimeoutMinutes > maxRunLimit {
		return in, invalid("timeoutMinutes must be between 0 and %d", maxRunLimit)
	}
	return in, textBetween("run's command", strings.TrimSpace(in.Command), maxCommand)
}

// ReadReview reads and checks the input of the review action.
func ReadReview(input json.RawMessage) (ReviewInput, error) {
	var in ReviewInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("review needs the name of a reviewer as text")
	}
	in.Reviewer = strings.TrimSpace(in.Reviewer)
	return in, textBetween("the reviewer's name", in.Reviewer, maxReviewerName)
}

// ReadAsk reads and checks the input of the ask action.
func ReadAsk(input json.RawMessage) (AskInput, error) {
	var in AskInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("ask needs a question and a list of answers")
	}
	in.Question = strings.TrimSpace(in.Question)
	if len(in.Options) == 0 || len(in.Options) > maxOptions {
		return in, invalid("ask needs 1 to %d answers", maxOptions)
	}
	for i, option := range in.Options {
		if err := textBetween("an answer", strings.TrimSpace(option), maxOption); err != nil {
			return in, err
		}
		if slices.Contains(in.Options[:i], option) {
			return in, invalid("the answer %q is there twice", option)
		}
	}
	return in, textBetween("the question", in.Question, maxQuestion)
}

// ReadSendBack reads and checks the input of the sendBack action.
func ReadSendBack(input json.RawMessage) (SendBackInput, error) {
	var in SendBackInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("sendBack needs a message as text")
	}
	return in, textBetween("sendBack's message", strings.TrimSpace(in.Message), maxMessage)
}

// ReadMessage reads and checks the input of the message action.
func ReadMessage(input json.RawMessage) (MessageInput, error) {
	var in MessageInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("message needs a workerId and a message as text")
	}
	if in.WorkerID == "" {
		return in, invalid("message needs a workerId")
	}
	return in, textBetween("the message", strings.TrimSpace(in.Message), maxMessage)
}

// ReadStartWorker reads and checks the input of the startWorker action.
func ReadStartWorker(input json.RawMessage) (StartWorkerInput, error) {
	var in StartWorkerInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, invalid("startWorker needs { projectId, prompt }")
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.ProjectID == "":
		return in, invalid("startWorker needs a projectId")
	case utf8.RuneCountInString(in.Name) > maxWorkerNameLen:
		return in, invalid("the worker's name can have at most %d characters", maxWorkerNameLen)
	}
	return in, textBetween("startWorker's prompt", strings.TrimSpace(in.Prompt), maxMessage)
}
