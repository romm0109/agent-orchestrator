package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/pkg/agentcreds"
)

// login is an agent account of this computer, only read here and copied for containers.
type login struct {
	file        string
	homeEnv     string
	defaultHome string
	read        func(ctx context.Context, home string, custom bool) ([]byte, bool)
	// Agents empty the file when a renewal is refused.
	inspect func([]byte) (renewed time.Time, signedIn bool)
	seed    func(home string, custom bool, copied string) error
	// settings are copied from the same folder.
	settings []string
	edit     func(rel string, data []byte) []byte
}

var logins = map[domain.AgentHarness]login{
	domain.HarnessClaudeCode: {
		file: ".credentials.json", homeEnv: "CLAUDE_CONFIG_DIR", defaultHome: ".claude",
		read: readClaudeLogin, inspect: inspectClaudeLogin, seed: seedClaude,
		settings: []string{"settings.json", "CLAUDE.md", "skills", "agents", "commands", "rules", "output-styles", "plugins"},
	},
	domain.HarnessCodex: {
		file: "auth.json", homeEnv: "CODEX_HOME", defaultHome: ".codex",
		read: readCodexLogin, inspect: inspectCodexLogin, seed: seedCodex,
		settings: []string{"config.toml", "AGENTS.md", "skills", "prompts", "rules", "agents"},
		edit:     editCodex,
	},
}

// It stays outside the copy, which containers can write.
type loginRecord struct {
	Home   string `json:"home"`
	Custom bool   `json:"custom"`
	// A digest of the computer's credentials at the last copy.
	Copied string `json:"copied"`
	// Set for an agent whose folders were moved by variables.
	Homes map[string]string `json:"homes,omitempty"`
	// What each copied file looked like on this computer.
	Files map[string]string `json:"files,omitempty"`
}

func (e *Engine) loginsDir() string { return filepath.Join(e.root(), "logins") }

func (e *Engine) loginRecordFile(name string) string {
	return filepath.Join(e.loginsDir(), name+".json")
}

func (e *Engine) sessionLoginFile(session string) string {
	return filepath.Join(box.DockerState(e.sessionRoot(session)), "login")
}

// UseLogin points a session's environment at the shared copy of its login.
func (e *Engine) UseLogin(session domain.SessionID, harness domain.AgentHarness, env map[string]string) error {
	kind, ok := logins[harness]
	if !ok {
		return e.useHome(session, harness, env)
	}
	home := strings.TrimSpace(env[kind.homeEnv])
	name, record, err := kind.locate(harness, env)
	if err != nil {
		return err
	}
	copied := filepath.Join(e.loginsDir(), name)
	if filepath.Dir(home) != e.loginsDir() {
		e.loginsMu.Lock()
		defer e.loginsMu.Unlock()
		if saved, err := e.readLoginRecord(name); err == nil {
			record.Copied, record.Files = saved.Copied, saved.Files
		}
		if _, err := e.syncOwnFolder(kind, &record, copied); err != nil {
			return err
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

func (kind login) locate(harness domain.AgentHarness, env map[string]string) (string, loginRecord, error) {
	home := strings.TrimSpace(env[kind.homeEnv])
	if home == "" {
		home = strings.TrimSpace(os.Getenv(kind.homeEnv))
	}
	if home != "" {
		return string(harness) + "-" + digest(home), loginRecord{Home: home, Custom: true}, nil
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return "", loginRecord{}, errors.Errorf("find the agent's login: %w", err)
	}
	return string(harness) + "-default", loginRecord{Home: filepath.Join(user, kind.defaultHome)}, nil
}

// UseHostLogin undoes UseLogin for a helper that runs on this computer.
func (e *Engine) UseHostLogin(harness domain.AgentHarness, env map[string]string) error {
	kind, ok := logins[harness]
	if !ok {
		return nil
	}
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

// A container may have renewed the copy since, so an older login never replaces it.
func (e *Engine) syncLogin(ctx context.Context, session string, harness domain.AgentHarness) (string, error) {
	saved, err := os.ReadFile(e.sessionLoginFile(session))
	if err != nil {
		return "", errors.Errorf("read the session's login: %w", err)
	}
	e.loginsMu.Lock()
	defer e.loginsMu.Unlock()
	return e.copyLogin(ctx, strings.TrimSpace(string(saved)), harness)
}

func (e *Engine) copyLogin(ctx context.Context, name string, harness domain.AgentHarness) (string, error) {
	kind, ok := logins[harness]
	if !ok {
		dir, _, err := e.copyHome(ctx, name, recipes[harness], false)
		return dir, err
	}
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
	current := digest(string(own))
	if copiedRenewed, signedIn := kind.inspect(copied); signedIn && (current == record.Copied || ownRenewed.Before(copiedRenewed)) {
		return dir, nil
	}
	if err := writePrivate(file, own); err != nil {
		return "", err
	}
	record.Copied = current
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

const codexFileLogin = "cli_auth_credentials_store = \"file\"\n"

// Codex reads its login from the Keychain unless its settings name the file.
func editCodex(rel string, data []byte) []byte {
	if rel != "config.toml" {
		return data
	}
	kept := slices.DeleteFunc(strings.SplitAfter(string(data), "\n"), func(line string) bool {
		key, _, _ := strings.Cut(line, "=")
		return strings.TrimSpace(key) == "cli_auth_credentials_store"
	})
	return []byte(codexFileLogin + strings.Join(kept, ""))
}

func seedCodex(_ string, _ bool, copied string) error {
	target := filepath.Join(copied, "config.toml")
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	return writePrivate(target, []byte(codexFileLogin))
}

func (e *Engine) gitHubDir() string     { return filepath.Join(e.root(), "github") }
func (e *Engine) ghTokenFile() string   { return filepath.Join(e.gitHubDir(), "token") }
func (e *Engine) gitConfigFile() string { return filepath.Join(e.gitHubDir(), "gitconfig") }
func (e *Engine) glabDir() string       { return filepath.Join(e.gitHubDir(), "glab") }

func (e *Engine) glabConfigFile() string { return filepath.Join(e.glabDir(), "config.yml") }

// SSH keys are never copied, so git reaches GitHub and GitLab over HTTPS.
func (e *Engine) syncCodeHosts(ctx context.Context) error {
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
	gitLab, err := e.syncGitLab(ctx)
	if err != nil {
		return err
	}
	config += gitLab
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

// syncGitLab writes glab's settings and returns the lines git needs to use them.
func (e *Engine) syncGitLab(ctx context.Context) (string, error) {
	var logins []GitLabLogin
	if e.opts.GitLabLogins != nil {
		logins = e.opts.GitLabLogins(ctx)
	}
	if len(logins) == 0 {
		if err := os.Remove(e.glabConfigFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", errors.Errorf("remove the GitLab login copy: %w", err)
		}
		return "", nil
	}
	var git, glab strings.Builder
	fmt.Fprintf(&glab, "check_update: false\nhost: %q\nhosts:\n", logins[0].Host)
	for _, login := range logins {
		fmt.Fprintf(&glab, "  %q:\n    token: %q\n    user: oauth2\n    api_protocol: https\n    git_protocol: https\n    skip_tls_verify: %t\n", login.Host, login.Token, skipsCertificateChecks())
		name, _, _ := strings.Cut(login.Host, ":")
		fmt.Fprintf(&git, `[credential "https://%[1]s"]
	helper =
	helper = !glab auth git-credential
[url "https://%[1]s/"]
	insteadOf = git@%[2]s:
	insteadOf = ssh://git@%[2]s/
`, login.Host, name)
	}
	return git.String(), writePrivate(e.glabConfigFile(), []byte(glab.String()))
}
