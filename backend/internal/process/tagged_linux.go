package process

import (
	"context"
	"os"
	"strconv"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func taggedPIDs(_ context.Context, envEntry, dir string) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, errors.Errorf("tagged processes: %w", err)
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		environ, _ := os.ReadFile("/proc/" + entry.Name() + "/environ")
		cwd, _ := os.Readlink("/proc/" + entry.Name() + "/cwd")
		if hasEnvEntry(environ, envEntry) || inDir(cwd, dir) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}
