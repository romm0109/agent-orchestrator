//go:build windows

package process

import "strconv"

// End asks one process and its children to stop, or ends them when force is set.
func End(pid int, force bool) error {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	return Command("taskkill", args...).Run()
}
