package opencodeconfig

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestABrokenConfigIsNotSaved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for OpenCode is a shell script")
	}
	folder := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", folder)
	path := filepath.Join(folder, "opencode", "opencode.json")
	program := filepath.Join(t.TempDir(), "opencode")
	answer := `[{"type":"document","info":{"model":{"model":"m"},"providers":{"litellm":{}}}}]`
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho '"+answer+"'\n"), 0o700); err != nil { //nolint:gosec // a test program
		t.Fatal(err)
	}
	service := New(func(context.Context) (string, error) { return program, nil }, func() {})
	const good = "{\n  // mine\n  \"model\": \"litellm/m\",\n  \"provider\": {\"litellm\": {}},\n  \"my_own\": \"x\",\n}"
	saved, err := service.Save(context.Background(), good, file(path, nil).Revision)
	if err != nil || len(saved.Ignored) != 1 || saved.Ignored[0] != "my_own" || service.LiteLLMModel() != "m" {
		t.Fatalf("saved %+v, model %q, err %v", saved, service.LiteLLMModel(), err)
	}
	for name, content := range map[string]string{
		"a typo":                 "{\n  \"model\" \"litellm/m\"\n}",
		"not an object":          "[]",
		"a provider it drops":    `{"provider": {"litellm": {}, "other": 1}}`,
		"providers of any shape": `{"provider": "litellm"}`,
	} {
		if _, err := service.Save(context.Background(), content, saved.Revision); err == nil {
			t.Errorf("%s was saved", name)
		}
	}
	if _, err := service.Save(context.Background(), good, "older"); err == nil {
		t.Error("a change made elsewhere was lost")
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != good {
		t.Errorf("the file is %q, err %v", content, err)
	}
}
