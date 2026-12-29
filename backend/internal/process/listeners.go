package process

import (
	"bufio"
	"context"
	"encoding/hex"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Listeners returns the process that listens on each TCP port of this
// computer. The process is 0 when it belongs to someone else and can't be named.
func Listeners(ctx context.Context) (map[int]int, error) {
	switch runtime.GOOS {
	case "linux":
		return linuxListeners(), nil
	case "darwin":
		// lsof exits non-zero when it finds nothing or can't read a process, and still lists the rest.
		out, err := CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpn").Output()
		if err != nil && ctx.Err() != nil {
			return nil, errors.Errorf("list listening ports: %w", err)
		}
		return parseLsofListeners(string(out)), nil
	case "windows":
		out, err := CommandContext(ctx, "netstat", "-ano", "-p", "TCP").Output()
		if err != nil {
			return nil, errors.Errorf("list listening ports: %w", err)
		}
		return parseNetstatListeners(string(out)), nil
	default:
		return map[int]int{}, nil
	}
}

func parseLsofListeners(out string) map[int]int {
	ports, pid := map[int]int{}, 0
	for line := range strings.SplitSeq(out, "\n") {
		if value, ok := strings.CutPrefix(line, "p"); ok {
			pid, _ = strconv.Atoi(value)
		} else if name, ok := strings.CutPrefix(line, "n"); ok {
			if port, err := strconv.Atoi(name[strings.LastIndexByte(name, ':')+1:]); err == nil {
				ports[port] = pid
			}
		}
	}
	return ports
}

func parseNetstatListeners(out string) map[int]int {
	ports := map[int]int{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		// The state is translated on a localized Windows; a listener's remote address is not.
		if len(fields) != 5 || fields[0] != "TCP" || !strings.HasSuffix(fields[2], ":0") {
			continue
		}
		port, portErr := strconv.Atoi(fields[1][strings.LastIndexByte(fields[1], ':')+1:])
		pid, pidErr := strconv.Atoi(fields[4])
		if portErr == nil && pidErr == nil {
			ports[port] = pid
		}
	}
	return ports
}

func linuxListeners() map[int]int {
	ports, inodes := map[int]int{}, map[string][]int{}
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			fields := strings.Fields(lines.Text())
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			raw, err := hex.DecodeString(fields[1][strings.LastIndexByte(fields[1], ':')+1:])
			if err != nil || len(raw) != 2 {
				continue
			}
			port := int(raw[0])<<8 | int(raw[1])
			ports[port] = 0
			link := "socket:[" + fields[9] + "]"
			inodes[link] = append(inodes[link], port)
		}
		_ = f.Close()
	}
	if len(inodes) == 0 {
		return ports
	}
	entries, _ := os.ReadDir("/proc")
	pids := make([]int, 0, len(entries))
	for _, entry := range entries {
		if pid, err := strconv.Atoi(entry.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	// A parent and its children can share a socket; the oldest holds it longest.
	slices.Sort(pids)
	for _, pid := range pids {
		dir := "/proc/" + strconv.Itoa(pid) + "/fd/"
		fds, _ := os.ReadDir(dir)
		for _, fd := range fds {
			link, err := os.Readlink(dir + fd.Name())
			if err != nil {
				continue
			}
			for _, port := range inodes[link] {
				if ports[port] == 0 {
					ports[port] = pid
				}
			}
		}
	}
	return ports
}
