package process

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// TaggedPIDs lists this user's processes that carry the environment entry
// envEntry ("NAME=value") or whose working directory is dir or below it. It
// finds processes that left the tree they were started in. Platforms that
// cannot read another process's environment report none.
func TaggedPIDs(ctx context.Context, envEntry, dir string) ([]int, error) {
	if envEntry == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("tagged processes: an environment entry and an absolute directory are required")
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return taggedPIDs(ctx, envEntry, dir)
}

func hasEnvEntry(environ []byte, entry string) bool {
	return bytes.Contains(append([]byte{0}, environ...), []byte("\x00"+entry+"\x00"))
}

func inDir(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(os.PathSeparator))
}
