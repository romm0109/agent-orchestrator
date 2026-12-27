package process

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func taggedPIDs(ctx context.Context, envEntry, dir string) ([]int, error) {
	entries, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, errors.Errorf("tagged processes: %w", err)
	}
	var pids []int
	for i := range entries {
		pid := int(entries[i].Proc.P_pid)
		if pid == os.Getpid() {
			continue
		}
		if data, err := unix.SysctlRaw("kern.procargs2", pid); err == nil && hasEnvEntry(data, envEntry) {
			pids = append(pids, pid)
		}
	}
	// lsof exits non-zero when any process could not be read, and still lists the rest.
	out, _ := CommandContext(ctx, "lsof", "-a", "-u", strconv.Itoa(os.Getuid()), "-d", "cwd", "-Fpn").Output()
	pid := 0
	for line := range strings.SplitSeq(string(out), "\n") {
		if value, ok := strings.CutPrefix(line, "p"); ok {
			pid, _ = strconv.Atoi(value)
		} else if cwd, ok := strings.CutPrefix(line, "n"); ok && pid > 0 && pid != os.Getpid() && inDir(cwd, dir) && !slices.Contains(pids, pid) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}
