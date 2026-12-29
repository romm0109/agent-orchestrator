package domain

import "time"

// LocalClone is one of the user's own repository folders that a worker worked in, outside its own copy.
type LocalClone struct {
	Path       string    `json:"path" description:"The user's folder."`
	Branch     string    `json:"branch,omitempty" description:"The branch that folder is on now. Empty when it is on no branch or cannot be read."`
	LastUsedAt time.Time `json:"lastUsedAt" description:"When the worker last changed a file or ran a command there."`
}
