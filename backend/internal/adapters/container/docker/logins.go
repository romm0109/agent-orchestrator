package docker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/pkg/agentcreds"
)

// A login is one agent account of this computer copied for containers. All
// containers of the account share the copy, so one renewal serves them all.
// The computer's own login is only ever read.
type login struct {
	// file is the credentials file in the agent's home.
	file string
	// homeEnv is the variable that names the agent's home.
	homeEnv string
	// defaultHome is the home below the user's folder when homeEnv is unset.
	defaultHome string
	// read returns the credentials of home; custom is false for defaultHome.
	read func(ctx context.Context, home string, custom bool) ([]byte, bool)
	// inspect reports when credentials were last renewed, and whether they hold
	// a login: agents empty the file when a renewal is refused.
	inspect func([]byte) (renewed time.Time, signedIn bool)
	// seed writes the settings a first start needs.
	seed func(home string, custom bool, copied string) error
}

var logins = map[domain.AgentHarness]login{
	domain.HarnessClaudeCode: {
		file: ".credentials.json", homeEnv: "CLAUDE_CONFIG_DIR", defaultHome: ".claude",
		read: readClaudeLogin, inspect: inspectClaudeLogin, seed: seedClaude,
	},
	domain.HarnessCodex: {
		file: "auth.json", homeEnv: "CODEX_HOME", defaultHome: ".codex",
		read: readCodexLogin, inspect: inspectCodexLogin, seed: seedCodex,
	},
}

// loginRecord is what the engine knows about a copy. It stays outside the copy,
// which containers can write.
type loginRecord struct {
	Home   string `json:"home"`
	Custom bool   `json:"custom"`
	// Copied is the digest of the computer's credentials at the last copy.
	Copied string `json:"copied"`
}

func (e *Engine) loginsDir() string { return filepath.Join(e.root(), "logins") }

func (e *Engine) loginRecordFile(name string) string {
	return filepath.Join(e.loginsDir(), name+".json")
}

func (e *Engine) sessionLoginFile(session string) string {
	return filepath.Join(box.DockerState(e.sessionRoot(session)), "login")
}

// UseLogin changes a Docker session's environment to the shared copy of the
// login that env selects, and to the container's way to reach the daemon.
func (e *Engine) UseLogin(session domain.SessionID, harness domain.AgentHarness, env map[string]string) error {
	kind, ok := logins[harness]
	if !ok {
		return errors.Errorf("%s has no login that Docker mode can copy", harness)
	}
	home := strings.TrimSpace(env[kind.homeEnv])
	if home == "" {
		home = strings.TrimSpace(os.Getenv(kind.homeEnv))
	}
	record := loginRecord{Home: home, Custom: home != ""}
	name := string(harness) + "-default"
	if record.Custom {
		name = string(harness) + "-" + digest(home)
	} else {
		user, err := os.UserHomeDir()
		if err != nil {
			return errors.Errorf("find the agent's login: %w", err)
		}
		record.Home = filepath.Join(user, kind.defaultHome)
	}
	copied := filepath.Join(e.loginsDir(), name)
	if filepath.Dir(home) != e.loginsDir() {
		e.loginsMu.Lock()
		defer e.loginsMu.Unlock()
		if saved, err := e.readLoginRecord(name); err == nil {
			record.Copied = saved.Copied
		}
		if err := e.writeLoginRecord(name, record); err != nil {
			return err
		}
		if err := writePrivate(e.sessionLoginFile(string(session)), []byte(name)); err != nil {
			return err
		}
		env[kind.homeEnv] = copied
	}
	delete(env, "CLAUDE_SECURESTORAGE_CONFIG_DIR")
	delete(env, "CODEX_SQLITE_HOME")
	env["AO_RUN_FILE"] = runFile(e.sessionRoot(string(session)))
	return nil
}

// UseHostLogin undoes UseLogin for a helper that runs on this computer, so it
// never renews the copy.
func (e *Engine) UseHostLogin(harness domain.AgentHarness, env map[string]string) error {
	kind := logins[harness]
	record, err := e.readLoginRecord(filepath.Base(env[kind.homeEnv]))
	if err != nil {
		return errors.Errorf("find the agent's login: %w", err)
	}
	delete(env, kind.homeEnv)
	if record.Custom {
		env[kind.homeEnv] = record.Home
		if harness == domain.HarnessClaudeCode {
			env["CLAUDE_SECURESTORAGE_CONFIG_DIR"] = record.Home
		}
	}
	return nil
}

func (e *Engine) readLoginRecord(name string) (loginRecord, error) {
	var record loginRecord
	data, err := os.ReadFile(e.loginRecordFile(name))
	if err == nil {
		err = json.Unmarshal(data, &record)
	}
	return record, err
}

func (e *Engine) writeLoginRecord(name string, record loginRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return errors.Errorf("record the agent's login: %w", err)
	}
	return writePrivate(e.loginRecordFile(name), data)
}

// syncLogin brings the session's copy up to date and returns its folder. The
// computer's login replaces the copy only when it changed since the last copy
// and is newer: a container may have renewed the copy since.
func (e *Engine) syncLogin(ctx context.Context, session string, harness domain.AgentHarness) (string, error) {
	kind := logins[harness]
	e.loginsMu.Lock()
	defer e.loginsMu.Unlock()
	saved, err := os.ReadFile(e.sessionLoginFile(session))
	if err != nil {
		return "", errors.Errorf("read the session's login: %w", err)
	}
	name := strings.TrimSpace(string(saved))
	record, err := e.readLoginRecord(name)
	if err != nil {
		return "", errors.Errorf("read the session's login: %w", err)
	}
	dir := filepath.Join(e.loginsDir(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.Errorf("create the login copy: %w", err)
	}
	if err := kind.seed(record.Home, record.Custom, dir); err != nil {
		return "", err
	}
	own, ok := kind.read(ctx, record.Home, record.Custom)
	if !ok {
		return dir, nil
	}
	ownRenewed, signedIn := kind.inspect(own)
	if !signedIn {
		return dir, nil
	}
	file := filepath.Join(dir, kind.file)
	copied, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.Errorf("read the login copy: %w", err)
	}
	print := digest(string(own))
	if copiedRenewed, signedIn := kind.inspect(copied); signedIn && (print == record.Copied || ownRenewed.Before(copiedRenewed)) {
		return dir, nil
	}
	if err := writePrivate(file, own); err != nil {
		return "", err
	}
	record.Copied = print
	return dir, e.writeLoginRecord(name, record)
}

func readClaudeLogin(ctx context.Context, home string, custom bool) ([]byte, bool) {
	configDir := ""
	if custom {
		configDir = home
	}
	if data, ok := agentcreds.ClaudeKeychainDocument(ctx, configDir); ok {
		return data, true
	}
	return readJSON(filepath.Join(home, ".credentials.json"))
}

func readJSON(path string) ([]byte, bool) {
	data, err := os.ReadFile(path)
	return data, err == nil && json.Valid(data)
}

func inspectClaudeLogin(data []byte) (time.Time, bool) {
	var saved struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	_ = json.Unmarshal(data, &saved)
	return time.UnixMilli(saved.OAuth.ExpiresAt), saved.OAuth.AccessToken != ""
}

var claudeSeedKeys = []string{"oauthAccount", "userID", "lastOnboardingVersion", "customApiKeyResponses", "bypassPermissionsModeAccepted"}

func seedClaude(home string, custom bool, copied string) error {
	target := filepath.Join(copied, ".claude.json")
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	source := home + ".json"
	if custom {
		source = filepath.Join(home, ".claude.json")
	}
	settings := map[string]json.RawMessage{}
	if data, err := os.ReadFile(source); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
	seed := map[string]json.RawMessage{"hasCompletedOnboarding": json.RawMessage("true")}
	for _, key := range claudeSeedKeys {
		if value, ok := settings[key]; ok {
			seed[key] = value
		}
	}
	data, err := json.Marshal(seed)
	if err != nil {
		return errors.Errorf("copy Claude's settings: %w", err)
	}
	return writePrivate(target, data)
}

func readCodexLogin(ctx context.Context, home string, _ bool) ([]byte, bool) {
	if data, ok := readJSON(filepath.Join(home, "auth.json")); ok {
		return data, true
	}
	return agentcreds.CodexKeychainDocument(ctx, home)
}

func inspectCodexLogin(data []byte) (time.Time, bool) {
	var saved struct {
		APIKey string `json:"OPENAI_API_KEY"`
		Tokens struct {
			AccessToken string `json:"access_token"`
		} `json:"tokens"`
		LastRefresh time.Time `json:"last_refresh"`
	}
	_ = json.Unmarshal(data, &saved)
	return saved.LastRefresh, saved.APIKey != "" || saved.Tokens.AccessToken != ""
}

func seedCodex(_ string, _ bool, copied string) error {
	target := filepath.Join(copied, "config.toml")
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	return writePrivate(target, []byte("cli_auth_credentials_store = \"file\"\n"))
}

func (e *Engine) gitHubDir() string     { return filepath.Join(e.root(), "github") }
func (e *Engine) ghTokenFile() string   { return filepath.Join(e.gitHubDir(), "token") }
func (e *Engine) gitConfigFile() string { return filepath.Join(e.gitHubDir(), "gitconfig") }

// syncGitHub copies the GitHub login and the commit author for containers, and
// sends git to GitHub over HTTPS: SSH keys are never copied.
func (e *Engine) syncGitHub(ctx context.Context) error {
	e.loginsMu.Lock()
	defer e.loginsMu.Unlock()
	token, err := e.opts.GitHubToken(ctx)
	if err != nil || token == "" {
		e.opts.Log.Warn("Docker mode workers have no GitHub login: sign in with `gh auth login`", "error", err)
		if err := os.Remove(e.ghTokenFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.Errorf("remove the GitHub login copy: %w", err)
		}
	} else if err := writePrivate(e.ghTokenFile(), []byte(token)); err != nil {
		return err
	}
	config := `[safe]
	directory = *
[credential "https://github.com"]
	helper =
	helper = !gh auth git-credential
[url "https://github.com/"]
	insteadOf = git@github.com:
	insteadOf = ssh://git@github.com/
`
	author := ""
	for _, key := range []string{"name", "email"} {
		out, err := aoprocess.CommandContext(ctx, "git", "config", "--global", "--includes", "--get", "user."+key).Output()
		if value := strings.TrimSpace(string(out)); err == nil && value != "" {
			author += "\t" + key + " = " + `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + "\"\n"
		}
	}
	if author != "" {
		config += "[user]\n" + author
	}
	return writePrivate(e.gitConfigFile(), []byte(config))
}
