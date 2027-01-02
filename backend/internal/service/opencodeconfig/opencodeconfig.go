// Package opencodeconfig lets the user edit this computer's OpenCode config
// file and checks a change before it is saved.
package opencodeconfig

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/agentauth"
)

const checkTimeout = 20 * time.Second

// renamed are the settings that OpenCode 2 reads under a new name.
var renamed = map[string]string{
	"provider": "providers", "agent": "agents", "mode": "agents", "small_model": "agents", "command": "commands", "plugin": "plugins",
	"permission": "permissions", "tools": "permissions", "enabled_providers": "policies", "disabled_providers": "policies",
	"autoupdate": "update", "autoshare": "share",
}

// File is the config file as it is now. Content is empty when there is none.
type File struct {
	Path     string
	Content  string
	Revision string
}

// Saved is the result of a save. Ignored are the settings OpenCode does not use.
type Saved struct {
	File
	Ignored []string
}

// Service edits the config file.
type Service struct {
	binary func(ctx context.Context) (string, error)
	saved  func()
}

// New checks changes with the OpenCode 2 that binary finds, and calls saved after each.
func New(binary func(ctx context.Context) (string, error), saved func()) *Service {
	return &Service{binary: binary, saved: saved}
}

// Read returns the file.
func (s *Service) Read() (File, error) {
	path, err := configPath()
	if err != nil {
		return File{}, err
	}
	content, err := os.ReadFile(path) //nolint:gosec // the user's own OpenCode config
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return File{}, errors.Errorf("read OpenCode's config: %w", err)
	}
	return file(path, content), nil
}

func file(path string, content []byte) File {
	sum := sha256.Sum256(content)
	return File{Path: path, Content: string(content), Revision: hex.EncodeToString(sum[:8])}
}

// Save checks content and writes it, unless the file changed since revision.
func (s *Service) Save(ctx context.Context, content, revision string) (Saved, error) {
	current, err := s.Read()
	if err != nil {
		return Saved{}, err
	}
	if current.Revision != revision {
		return Saved{}, apierr.Conflict("CONFIG_CHANGED", "The file changed after you opened it", nil)
	}
	settings, err := parse([]byte(content))
	if err != nil {
		return Saved{}, err
	}
	ignored, err := s.ask(ctx, content, settings)
	if err != nil {
		return Saved{}, err
	}
	if err := write(current.Path, []byte(content)); err != nil {
		return Saved{}, err
	}
	s.saved()
	return Saved{File: file(current.Path, []byte(content)), Ignored: ignored}, nil
}

func configPath() (string, error) {
	folder := os.Getenv("XDG_CONFIG_HOME")
	if folder == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Errorf("find the home folder: %w", err)
		}
		folder = filepath.Join(home, ".config")
	}
	path := filepath.Join(folder, "opencode", "opencode.json")
	if _, err := os.Stat(path); err != nil {
		if _, err := os.Stat(path + "c"); err == nil {
			path += "c"
		}
	}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target, nil
	}
	return path, nil
}

func parse(content []byte) (map[string]json.RawMessage, error) {
	plain := agentauth.PlainJSON(content)
	var settings map[string]json.RawMessage
	err := json.Unmarshal(plain, &settings)
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &syntax):
		at := min(int(syntax.Offset), len(plain))
		line := 1 + bytes.Count(plain[:at], []byte{'\n'})
		return nil, apierr.Invalid("CONFIG_NOT_JSON", fmt.Sprintf("Line %d is not valid JSON: %s", line, syntax.Error()), map[string]any{"line": line})
	case err != nil || settings == nil:
		return nil, apierr.Invalid("CONFIG_NOT_JSON", "The file must be one JSON object, { … }", nil)
	}
	return settings, nil
}

// ask runs OpenCode with the new config. OpenCode says nothing about a setting
// it cannot use, it only leaves it out of what it loaded.
func (s *Service) ask(ctx context.Context, content string, settings map[string]json.RawMessage) ([]string, error) {
	binary, err := s.binary(ctx)
	if err != nil || binary == "" {
		return nil, nil //nolint:nilerr // without OpenCode 2 only the JSON can be checked
	}
	home, err := os.MkdirTemp("", "opencode-check-")
	if err != nil {
		return nil, errors.Errorf("check OpenCode's config: %w", err)
	}
	defer func() { _ = os.RemoveAll(home) }()
	path := filepath.Join(home, "config", "opencode", "opencode.json")
	if err := write(path, []byte(content)); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := aoprocess.CommandContext(ctx, binary, "debug", "config", "--standalone")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Join(home, "config"), "XDG_DATA_HOME="+filepath.Join(home, "data"),
		"XDG_STATE_HOME="+filepath.Join(home, "state"), "XDG_CACHE_HOME="+filepath.Join(home, "cache"),
		"OPENCODE_CONFIG=", "OPENCODE_CONFIG_DIR=", "OPENCODE_CONFIG_CONTENT=")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, apierr.Invalid("CONFIG_REFUSED", "OpenCode cannot start with this config", nil)
	}
	return compare(out, settings)
}

func compare(answer []byte, settings map[string]json.RawMessage) ([]string, error) {
	var sources []struct {
		Type string                     `json:"type"`
		Info map[string]json.RawMessage `json:"info"`
	}
	if err := json.Unmarshal(answer, &sources); err != nil {
		return nil, errors.Errorf("read OpenCode's answer about its config: %w", err)
	}
	var loaded map[string]json.RawMessage
	for _, source := range sources {
		if source.Type == "document" {
			loaded = source.Info
		}
	}
	if loaded == nil && len(settings) > 0 {
		return nil, apierr.Invalid("CONFIG_REFUSED", "OpenCode cannot read this config", nil)
	}
	var ignored []string
	for name := range settings {
		_, same := loaded[name]
		_, other := loaded[renamed[name]]
		switch {
		case same || other || name == "$schema":
		case name == "model":
			return nil, unusable(name)
		default:
			ignored = append(ignored, name)
		}
	}
	var used map[string]json.RawMessage
	_ = json.Unmarshal(loaded["providers"], &used)
	for _, name := range []string{"provider", "providers"} {
		var wanted map[string]json.RawMessage
		if raw, found := settings[name]; found && json.Unmarshal(raw, &wanted) != nil {
			return nil, unusable(name)
		}
		for id := range wanted {
			if _, found := used[id]; !found {
				return nil, unusable(name + "." + id)
			}
		}
	}
	slices.Sort(ignored)
	return ignored, nil
}

func unusable(setting string) error {
	return apierr.Invalid("CONFIG_REFUSED", "OpenCode cannot use \""+setting+"\" as it is written", map[string]any{"setting": setting})
}

func write(path string, content []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errors.Errorf("save OpenCode's config: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".opencode-*")
	if err != nil {
		return errors.Errorf("save OpenCode's config: %w", err)
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	_, err = temporary.Write(content)
	if err = errors.Join(err, temporary.Chmod(mode), temporary.Close()); err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	if err != nil {
		return errors.Errorf("save OpenCode's config: %w", err)
	}
	return nil
}

// LiteLLMModel returns the model that the file starts agents with, when it is LiteLLM's.
func (s *Service) LiteLLMModel() string {
	current, err := s.Read()
	if err != nil {
		return ""
	}
	var settings struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(agentauth.PlainJSON([]byte(current.Content)), &settings)
	model, _ := strings.CutPrefix(settings.Model, "litellm/")
	if model == settings.Model {
		return ""
	}
	return model
}
