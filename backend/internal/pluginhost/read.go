package pluginhost

import "github.com/aoagents/agent-orchestrator/backend/internal/domain"

// Project is a project as plugins see it.
type Project struct {
	ProjectID domain.ProjectID `json:"projectId"`
	Name      string           `json:"name"`
	Path      string           `json:"path"`
}

// Worker is a worker as plugins see it.
type Worker struct {
	WorkerID   domain.SessionID     `json:"workerId"`
	WorkerName string               `json:"workerName"`
	ProjectID  domain.ProjectID     `json:"projectId"`
	Status     domain.SessionStatus `json:"status"`
	Agent      domain.AgentHarness  `json:"agent"`
	Branch     string               `json:"branch"`
	Folder     string               `json:"folder"`
	PRs        []WorkerPR           `json:"prs"`
}

// WorkerPR is a worker's pull request as plugins see it.
type WorkerPR struct {
	PREventPR
	// State is draft, open, merged or closed.
	State string `json:"state"`
	// CI is unknown, pending, passing or failing.
	CI      domain.CIState      `json:"ci"`
	Reviews []ReviewEventReview `json:"reviews"`
}

// SampleRead is what the stand-in app of `ao plugin test` answers to a read.
func SampleRead(call ReadCall) (any, error) {
	pr := WorkerPR{PREventPR: samplePR.PR, State: "open", CI: domain.CIPassing, Reviews: []ReviewEventReview{sampleReview.Review}}
	worker := Worker{
		WorkerID: sampleWorker.WorkerID, WorkerName: sampleWorker.WorkerName, ProjectID: sampleWorker.ProjectID, Status: domain.StatusIdle,
		Agent: domain.HarnessClaudeCode, Branch: samplePR.PR.Branch, Folder: "/sample/worker", PRs: []WorkerPR{pr},
	}
	switch call.What {
	case "projects":
		return []Project{{ProjectID: sampleWorker.ProjectID, Name: "Sample", Path: "/sample/app"}}, nil
	case "workers":
		return []Worker{worker}, nil
	case "worker":
		return worker, nil
	default:
		return nil, &CallError{Code: "UNKNOWN_METHOD", Message: "unknown method read " + call.What}
	}
}
