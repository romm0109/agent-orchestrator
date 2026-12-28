package domain

import "time"

// DockerWaitReason says why a Docker worker's container does not run.
type DockerWaitReason string

const (
	// DockerWaitDocker means that Docker is not running.
	DockerWaitDocker DockerWaitReason = "docker"
	// DockerWaitSetup means that the project's Docker setup no longer builds.
	DockerWaitSetup DockerWaitReason = "setup"
	// DockerWaitDisk means that the disk is nearly full.
	DockerWaitDisk DockerWaitReason = "disk"
	// DockerStoppedMemory means that the container ran out of memory.
	DockerStoppedMemory DockerWaitReason = "memory"
	// DockerStoppedIdle means that the worker had nothing to do.
	DockerStoppedIdle DockerWaitReason = "idle"
)

// Waiting reports whether the worker starts by itself once the reason is gone. Any other one starts on its next message.
func (r DockerWaitReason) Waiting() bool {
	return r == DockerWaitDocker || r == DockerWaitSetup || r == DockerWaitDisk
}

// DockerResume says what a waiting worker does once it can.
type DockerResume string

const (
	// DockerResumeStart starts the agent and sends what waits for it.
	DockerResumeStart DockerResume = "start"
	// DockerResumeContinue also asks the agent to continue its interrupted turn.
	DockerResumeContinue DockerResume = "continue"
)

// DockerWait is why a Docker worker's container does not run.
type DockerWait struct {
	SessionID SessionID
	Reason    DockerWaitReason
	Detail    string
	// Setup is the digest of the setup that did not build.
	Setup  string
	Resume DockerResume
	Since  time.Time
}

// The states of a Docker worker whose container does not run.
const (
	DockerStateWaiting = "waiting"
	DockerStateStopped = "stopped"
)

// DockerStatus is what clients show for a Docker worker whose container does not run.
type DockerStatus struct {
	State   string           `json:"state" enum:"waiting,stopped" description:"waiting: the worker starts by itself once the reason is gone. stopped: it starts on its next message."`
	Reason  DockerWaitReason `json:"reason" enum:"docker,setup,disk,memory,idle" description:"docker: Docker is not running. setup: the project's Docker setup no longer builds. disk: the disk is nearly full. memory: the container ran out of memory. idle: the worker had nothing to do."`
	Message string           `json:"message,omitempty"`
	Since   time.Time        `json:"since"`
}

// Status is the wait as clients show it.
func (w DockerWait) Status() *DockerStatus {
	state := DockerStateStopped
	if w.Reason.Waiting() {
		state = DockerStateWaiting
	}
	return &DockerStatus{State: state, Reason: w.Reason, Message: w.Detail, Since: w.Since}
}
