package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var (
	npmNodeShim   = regexp.MustCompile(`"%_prog%"[ \t]+"%dp0%\\([^"%]+)"[ \t]+%\*\s*$`)
	npmBinaryShim = regexp.MustCompile(`(?m)^"%dp0%\\([^"%]+\.exe)"[ \t]+%\*\s*$`)
)

// UnwrapNPMShim replaces the .cmd file npm writes for a CLI with the program it
// starts. cmd.exe takes at most 8191 characters and drops everything after a
// line break, so a long system prompt never reaches the agent through it.
func UnwrapNPMShim(argv []string) []string {
	if runtime.GOOS != "windows" || len(argv) == 0 {
		return argv
	}
	return unwrapNPMShim(argv, exec.LookPath)
}

func unwrapNPMShim(argv []string, lookPath func(string) (string, error)) []string {
	if !strings.EqualFold(filepath.Ext(argv[0]), ".cmd") {
		return argv
	}
	data, err := os.ReadFile(argv[0])
	if err != nil {
		return argv
	}
	dir := filepath.Dir(argv[0])
	target := func(match []string) string {
		return filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(match[1], `\`, "/")))
	}
	program := make([]string, 0, len(argv)+1)
	if match := npmNodeShim.FindStringSubmatch(string(data)); match != nil && strings.Contains(string(data), `SET "_prog=node"`) {
		node := filepath.Join(dir, "node.exe")
		if _, err := os.Stat(node); err != nil {
			if node, err = lookPath("node"); err != nil {
				return argv
			}
		}
		program = append(program, node, target(match))
	} else if match := npmBinaryShim.FindStringSubmatch(string(data)); match != nil {
		program = append(program, target(match))
	} else {
		return argv
	}
	if _, err := os.Stat(program[len(program)-1]); err != nil {
		return argv
	}
	return append(program, argv[1:]...)
}
