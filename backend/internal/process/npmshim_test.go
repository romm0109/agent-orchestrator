package process

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnwrapNPMShimStartsTheProgramItself(t *testing.T) {
	const head = "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n"
	const node = head + "\r\nIF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n  SET PATHEXT=%PATHEXT:;.JS;=;%\r\n)\r\n\r\n" +
		"endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\"  \"%dp0%\\pkg\\cli.js\" %*\r\n"
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	script, exe := filepath.Join(dir, "pkg", "cli.js"), filepath.Join(dir, "pkg", "cli.exe")
	for _, path := range []string{script, exe} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shim := filepath.Join(dir, "agent.cmd")
	prompt := strings.Repeat("line\n", 4000)
	for name, tc := range map[string]struct {
		content string
		want    []string
	}{
		"node script":     {node, []string{"found-node", script, "--acp", prompt}},
		"native binary":   {head + "\"%dp0%\\pkg\\cli.exe\"   %*\r\n", []string{exe, "--acp", prompt}},
		"missing program": {strings.ReplaceAll(node, "cli.js", "gone.js"), []string{shim, "--acp", prompt}},
		"other batch":     {"@echo off\r\nset KEY=1\r\nnode C:\\tool.js %*\r\n", []string{shim, "--acp", prompt}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(shim, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got := unwrapNPMShim([]string{shim, "--acp", prompt}, func(string) (string, error) { return "found-node", nil })
			if !slices.Equal(got, tc.want) {
				t.Fatalf("argv = %.200q, want %.200q", got, tc.want)
			}
		})
	}
}
