package diskusage

import (
	"io/fs"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func freed(info fs.FileInfo) int64 { return info.Size() }

// Volume is not needed on Windows yet.
func Volume(string) (free, total int64, err error) {
	return 0, 0, errors.New("disk space is not read on Windows")
}
