package docker

import (
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	defaultNode = "22"
	uvVersion   = "0.9.18"

	// One of its packages has no ready-made Linux program.
	compiler = "apt-get update && apt-get install -y --no-install-recommends make g++ && rm -rf /var/lib/apt/lists/*\nexport npm_config_nodedir=/usr/local\n"
)

// recipe is what one agent needs to work in a container. Paths are relative to
// the user's home folder, or to Orchestrator's data folder after "data:".
type recipe struct {
	command string
	// also are programs that the agent's installer puts beside it.
	also []string

	npm    string
	uv     string
	script string
	shell  string
	// install is a script of its own, or what comes before the agent's installer.
	install string
	uvWith  string
	node    string

	settings []string
	logins   []string
	// loginTables hold the login of a database that also holds the agent's conversations.
	loginTables []string
	// Where macOS keeps a login that Linux keeps elsewhere.
	macLogins map[string]string
	// A login file with this text only names a Keychain item.
	pointer  string
	keychain []keychainItem

	// homes are variables that move a folder of this agent.
	homes map[string]string
	// sessionDirs are one worker's own folders, which Orchestrator reads too.
	sessionDirs []string

	// keys are variables of the user that hold an API key.
	keys []string
	env  []string

	login []string
	why   string
}

func (r recipe) supported() bool { return r.command != "" && r.why == "" }

// usesHome is false for the agents that keep everything in one folder of their own.
func (r recipe) usesHome() bool {
	return len(r.homes)+len(r.settings)+len(r.logins)+len(r.sessionDirs) > 0
}

// steps are the image's shell commands; version is empty when it is not known.
func (r recipe) steps(version string) string {
	pinned := func(separator string) string {
		if version == "" {
			return ""
		}
		return separator + version
	}
	switch {
	case r.npm != "":
		// Another package manager can have a version that npm does not.
		return r.install + fmt.Sprintf("npm install -g --no-fund --no-audit %[1]s%[2]s || npm install -g --no-fund --no-audit %[1]s\nrm -rf \"$(npm root -g)\"/@*/*/node_modules/@*/*-musl\nnpm cache clean --force", r.npm, pinned("@"))
	case r.uv != "":
		return `curl -fsSL "https://github.com/astral-sh/uv/releases/download/` + uvVersion + `/uv-$(uname -m)-unknown-linux-gnu.tar.gz" | tar -xz -C /usr/local/bin --strip-components=1
export UV_TOOL_DIR=/opt/uv/tools UV_TOOL_BIN_DIR=/usr/local/bin UV_PYTHON_INSTALL_DIR=/opt/uv/python UV_NO_CACHE=1
uv tool install --python 3.12 ` + r.uvWith + `"` + r.uv + pinned("==") + `" || uv tool install --python 3.12 ` + r.uvWith + r.uv
	case r.script != "":
		shell := r.shell
		if shell == "" {
			shell = "bash"
		}
		return `: ` + version + `
export HOME=/opt/agent
mkdir -p "$HOME/.local/bin"
export PATH="$HOME/.local/bin:$PATH"
curl -fsSL ` + r.script + ` -o /tmp/install
` + r.install + shell + ` /tmp/install </dev/null
rm /tmp/install
for program in ` + strings.Join(append([]string{r.command}, r.also...), " ") + `; do
	[ -x "/usr/local/bin/$program" ] && continue
	found=$(find "$HOME" -name "$program" \( -type f -o -type l \) -perm -u+x | awk '{ print length, $0 }' | sort -n | head -n 1 | cut -d' ' -f2-)
	[ -z "$found" ] || ln -s "$found" "/usr/local/bin/$program"
done
[ -x /usr/local/bin/` + r.command + ` ]
chmod -R a+rX "$HOME"`
	}
	return strings.ReplaceAll(r.install, "<version>", version)
}

var providerKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_API_BASE", "OPENAI_ORG_ID", "OPENAI_ORGANIZATION",
	"AZURE_OPENAI_API_KEY", "AZURE_OPENAI_ENDPOINT", "AZURE_API_KEY", "AZURE_API_BASE", "AZURE_API_VERSION",
	"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION",
	"OPENROUTER_API_KEY", "DEEPSEEK_API_KEY", "GROQ_API_KEY", "XAI_API_KEY", "MISTRAL_API_KEY", "COHERE_API_KEY",
	"TOGETHER_API_KEY", "FIREWORKS_API_KEY", "CEREBRAS_API_KEY", "PERPLEXITY_API_KEY", "HF_TOKEN", "NVIDIA_API_KEY",
	"MOONSHOT_API_KEY", "KIMI_API_KEY", "ZAI_API_KEY", "ZHIPU_API_KEY", "MINIMAX_API_KEY", "DASHSCOPE_API_KEY",
	"BAILIAN_CODING_PLAN_API_KEY", "AI_GATEWAY_API_KEY", "VERCEL_API_KEY", "OPENCODE_API_KEY", "SYNTHETIC_API_KEY",
	"AWS_BEARER_TOKEN_BEDROCK", "AWS_REGION", "AWS_DEFAULT_REGION", "LITELLM_API_KEY", "OLLAMA_API_KEY",
}

func keys(own ...string) []string { return append(own, providerKeys...) }

var recipes = map[domain.AgentHarness]recipe{
	domain.HarnessClaudeCode: {command: "claude", npm: "@anthropic-ai/claude-code", login: []string{"claude", "auth", "login"}},
	domain.HarnessCodex:      {command: "codex", npm: "@openai/codex", login: []string{"codex", "login", "--device-auth"}},
	domain.HarnessOpenCode: {
		command: "opencode", npm: "opencode-ai", keys: keys(), login: []string{"opencode", "auth", "login"},
		settings: []string{".config/opencode", ".agents/skills"},
		logins:   []string{".local/share/opencode/auth.json", ".local/share/opencode/account.json"},
	},
	domain.HarnessOpenCodeV2: {
		command: "opencode", npm: "@opencode/cli", keys: keys(), login: []string{"opencode", "auth", "login", "--standalone"},
		settings:    []string{".config/opencode", ".agents/skills"},
		logins:      []string{".local/share/opencode-v2-home/opencode/opencode.db", ".local/share/opencode-v2-home/opencode/auth.json"},
		loginTables: []string{"credential", "account", "account_state", "control_account"},
	},
	domain.HarnessGrok: {
		command: "grok", script: "https://x.ai/cli/install.sh", keys: []string{"XAI_API_KEY", "GROK_API_KEY"}, login: []string{"grok", "login", "--device-auth"},
		homes:    map[string]string{"GROK_HOME": ".grok"},
		settings: []string{".grok/config.toml", ".grok/settings.json", ".grok/trusted_folders.toml", ".grok/skills", ".grok/AGENTS.md", ".agents/skills"},
		logins:   []string{".grok/auth.json"},
	},
	domain.HarnessCursor: {
		command: "cursor-agent", script: "https://cursor.com/install", keys: []string{"CURSOR_API_KEY"}, login: []string{"cursor-agent", "login"},
		env: []string{"NO_OPEN_BROWSER=1"},
		settings: []string{
			".cursor/cli-config.json", ".cursor/mcp.json", ".cursor/hooks.json", ".cursor/rules", ".cursor/skills",
			".cursor/commands", ".cursor/agents", ".agents/skills", "data:cursor", "data:cursor-trust",
		},
		logins:   []string{".config/cursor/auth.json"},
		keychain: []keychainItem{{service: "cursor-access-token", accounts: []string{"cursor-user"}, also: "cursor-refresh-token", file: ".config/cursor/auth.json", convert: cursorLogin}},
	},
	domain.HarnessQwen: {
		command: "qwen", npm: "@qwen-code/qwen-code", keys: keys("BAILIAN_TOKEN_PLAN_API_KEY"), login: []string{"qwen"},
		homes:       map[string]string{"QWEN_HOME": ".qwen"},
		settings:    []string{".qwen/settings.json", ".qwen/.env", ".qwen/QWEN.md", ".qwen/skills", ".qwen/agents", ".qwen/commands", ".qwen/trustedFolders.json", ".agents/skills"},
		logins:      []string{".qwen/oauth_creds.json"},
		sessionDirs: []string{"data:agent-runtime/qwen/<session>-<session-hex>"},
	},
	domain.HarnessGemini: {
		command: "gemini", npm: "@google/gemini-cli", keys: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA"}, login: []string{"gemini"},
		env:      []string{"GEMINI_FORCE_FILE_STORAGE=true", "NO_BROWSER=true"},
		settings: []string{".gemini/settings.json", ".gemini/.env", ".gemini/GEMINI.md", ".gemini/skills", ".gemini/commands", ".gemini/agents", ".gemini/extensions", ".gemini/trustedFolders.json", ".agents/skills"},
		logins:   []string{".gemini/oauth_creds.json", ".gemini/google_accounts.json"},
		keychain: []keychainItem{{service: "gemini-cli-api-key", accounts: []string{"default-api-key"}, file: ".gemini/.env", convert: geminiKey}},
	},
	domain.HarnessCopilot: {
		command: "copilot", npm: "@github/copilot", keys: []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"}, login: []string{"copilot", "login"},
		homes:    map[string]string{"COPILOT_HOME": ".copilot"},
		settings: []string{".copilot/settings.json", ".copilot/mcp-config.json", ".copilot/copilot-instructions.md", ".copilot/skills", ".copilot/agents", ".copilot/hooks", ".agents/skills"},
		logins:   []string{".copilot/config.json"},
	},
	domain.HarnessKimi: {
		command: "kimi", script: "https://code.kimi.com/kimi-code/install.sh", keys: []string{"KIMI_API_KEY", "MOONSHOT_API_KEY", "KIMI_BASE_URL"}, login: []string{"kimi", "login"},
		homes:    map[string]string{"KIMI_CODE_HOME": ".kimi-code"},
		settings: []string{".kimi-code/config.toml", ".kimi-code/mcp.json", ".kimi-code/skills", ".kimi-code/workspace-trust", ".agents/skills", "data:kimi"},
		logins:   []string{".kimi-code/credentials", "data:kimi/credentials"},
	},
	domain.HarnessMuse: {
		command: "muse", script: "https://dev.meta.ai/install.sh", keys: []string{"META_API_KEY", "MUSE_API_KEY"}, login: []string{"muse", "login"},
		settings: []string{".config/muse/config.toml", ".config/muse/settings.json", ".config/muse/skills", ".agents/skills"},
		logins:   []string{".config/muse/auth.json"}, pointer: `"keychain"`,
		keychain:    []keychainItem{{service: "ai.meta.dev.credentials", accounts: []string{"meta"}, file: ".config/muse/auth.json", convert: museLogin}},
		sessionDirs: []string{"data:agent-hooks/muse"},
	},
	domain.HarnessDroid: {
		command: "droid", npm: "droid", keys: keys("FACTORY_API_KEY"), login: []string{"droid"},
		settings: []string{".factory/settings.json", ".factory/config.json", ".factory/mcp.json", ".factory/AGENTS.md", ".factory/skills", ".factory/droids", ".factory/commands", ".agents/skills", "data:agent-runtime/droid"},
		logins:   []string{".factory/auth.v2.file", ".factory/auth.v2.key", ".factory/auth.encrypted", ".factory/auth.json"},
	},
	domain.HarnessAmp: {
		command: "amp", npm: "@ampcode/cli", keys: []string{"AMP_API_KEY", "AMP_URL"}, login: []string{"amp", "login"},
		settings: []string{".config/amp", ".config/agents/skills", ".agents/skills"},
		logins:   []string{".local/share/amp/secrets.json"},
	},
	domain.HarnessAgy: {
		command: "agy", also: []string{"agy_acp_server"}, script: "https://antigravity.google/cli/install.sh", keys: []string{"GEMINI_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION"}, login: []string{"agy", "login", "--no-browser"},
		env:   []string{agy.FileTokenEnv + "=true"},
		homes: map[string]string{agy.GeminiHomeEnv: ".gemini"},
		settings: []string{
			".gemini/settings.json", ".gemini/GEMINI.md", ".gemini/config", ".gemini/antigravity-cli/settings.json",
			".gemini/antigravity-cli/skills", ".gemini/antigravity-cli/plugins", ".gemini/antigravity-acp/settings.json", ".agents/skills",
		},
		logins: []string{
			".gemini/antigravity-cli/antigravity-oauth-token-unified", ".gemini/antigravity-cli/antigravity-oauth-token-unified-session",
			".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-unified-session",
			".gemini/antigravity-acp/antigravity-oauth-token-unified", ".gemini/antigravity-acp/antigravity-oauth-token",
		},
		keychain: []keychainItem{
			{service: "gemini", accounts: []string{"$USER", "antigravity-unified"}, file: ".gemini/antigravity-cli/antigravity-oauth-token-unified"},
			{service: "gemini", accounts: []string{"antigravity"}, file: ".gemini/antigravity-cli/antigravity-oauth-token"},
		},
	},
	domain.HarnessCrush: {
		command: "crush", npm: "@charmland/crush", keys: keys("HYPER_API_KEY"), login: []string{"crush", "login"},
		settings: []string{".config/crush", ".agents/skills"},
		logins:   []string{".local/share/crush/crush.json", ".local/share/crush/providers.json", ".local/share/crush/hyper.json"},
	},
	domain.HarnessAider: {
		command: "aider", uv: "aider-chat", keys: keys(),
		settings: []string{".aider.conf.yml", ".aider.conf.yaml", ".aider.model.settings.yml", ".aider.model.metadata.json", ".env"},
		logins:   []string{".aider/oauth-keys.env"},
	},
	domain.HarnessGoose: {
		command: "goose", script: "https://github.com/aaif-goose/goose/releases/download/stable/download_cli.sh", install: "CONFIGURE=false ",
		keys: keys("GOOSE_API_KEY", "GOOSE_PROVIDER", "GOOSE_MODEL", "GOOSE_PROVIDER__API_KEY", "DATABRICKS_HOST", "DATABRICKS_TOKEN"), login: []string{"goose", "configure"},
		env:      []string{"GOOSE_DISABLE_KEYRING=1"},
		settings: []string{".config/goose", ".agents/skills"},
		logins:   []string{".config/goose/secrets.yaml"},
		keychain: []keychainItem{{service: "goose", accounts: []string{"secrets"}, file: ".config/goose/secrets.yaml"}},
	},
	domain.HarnessAuggie: {
		command: "auggie", npm: "@augmentcode/auggie", keys: []string{"AUGMENT_SESSION_AUTH", "AUGMENT_API_TOKEN", "AUGMENT_API_URL"}, login: []string{"auggie", "auth", "login", "--headless"},
		settings: []string{".augment/settings.json", ".augment/rules", ".augment/skills", ".augment/commands", ".augment/agents", ".agents/skills"},
		logins:   []string{".augment/session.json"},
	},
	domain.HarnessContinue: {
		command: "cn", npm: "@continuedev/cli", keys: keys("CONTINUE_API_KEY"), login: []string{"cn", "login"},
		settings: []string{".continue/config.yaml", ".continue/config.json", ".continue/.env", ".continue/permissions.yaml", ".continue/rules", ".continue/skills"},
		logins:   []string{".continue/auth.json"},
	},
	domain.HarnessDevin: {
		command: "devin", script: "https://cli.devin.ai/install.sh", keys: []string{"DEVIN_API_KEY", "WINDSURF_API_KEY"}, login: []string{"devin", "auth", "login"},
		settings: []string{".config/devin", ".local/share/devin/cli/trusted_workspaces.json", ".agents/skills"},
		logins:   []string{".local/share/devin/credentials.toml"},
	},
	domain.HarnessOMP: {
		command: "omp", script: "https://omp.sh/install", shell: "sh", keys: keys(), login: []string{"omp"},
		homes:    map[string]string{"PI_CODING_AGENT_DIR": ".omp/agent"},
		settings: []string{".omp/agent/config.yml", ".omp/agent/settings.json", ".omp/agent/models.yml", ".omp/agent/models.json", ".omp/agent/mcp.json", ".omp/agent/skills", ".omp/agent/AGENTS.md", ".agents/skills"},
		logins:   []string{".omp/agent/agent.db", ".omp/agent/auth.json"},
	},
	domain.HarnessCodewhale: {
		command: "codewhale", npm: "codewhale", keys: keys(), login: []string{"codewhale", "auth", "set", "--provider", "deepseek"},
		homes:       map[string]string{"CODEWHALE_HOME": ".codewhale"},
		settings:    []string{".deepseek/config.toml", ".agents/skills"},
		logins:      []string{".codewhale"},
		sessionDirs: []string{"data:agent-runtime/codewhale/sessions/<session>"},
	},
	domain.HarnessOpenHands: {
		command: "openhands", uv: "openhands", uvWith: "--with authlib ", keys: keys("LLM_API_KEY", "LLM_MODEL", "LLM_BASE_URL"), login: []string{"openhands"},
		homes:    map[string]string{"OPENHANDS_PERSISTENCE_DIR": ".openhands"},
		settings: []string{".agents/skills"},
		logins:   []string{".openhands"},
	},
	domain.HarnessCline: {
		command: "cline", npm: "cline", keys: keys("CLINE_API_KEY"), login: []string{"cline", "auth"},
		homes:    map[string]string{"CLINE_DIR": ".cline"},
		settings: []string{".cline/data/globalState.json", ".cline/data/settings", ".cline/rules", ".cline/skills", ".agents/skills"},
		logins:   []string{".cline/data/settings/providers.json", ".cline/data/secrets.json"},
	},
	domain.HarnessKiro: {
		command: "kiro-cli", script: "https://cli.kiro.dev/install", keys: []string{"KIRO_API_KEY"}, login: []string{"kiro-cli", "login", "--use-device-flow"},
		settings:  []string{".kiro/settings", ".kiro/steering", ".kiro/skills", ".kiro/agents", ".agents/skills"},
		logins:    []string{".local/share/kiro-cli/data.sqlite3"},
		macLogins: map[string]string{".local/share/kiro-cli/data.sqlite3": "Library/Application Support/kiro-cli/data.sqlite3"},
	},
	domain.HarnessKilocode: {
		command: "kilo", npm: "@kilocode/cli", keys: keys("KILO_API_KEY"), login: []string{"kilo", "auth", "login"},
		settings: []string{".config/kilo", ".kilocode/skills", ".agents/skills"},
		logins:   []string{".local/share/kilo/auth.json"},
	},
	domain.HarnessVibe: {
		command: "vibe", uv: "mistral-vibe", keys: keys("VIBE_CODE_API_KEY"), login: []string{"vibe", "--setup"},
		env:      []string{"VIBE_TOKEN_STORE=file"},
		homes:    map[string]string{"VIBE_HOME": ".vibe"},
		settings: []string{".vibe/config.toml", ".vibe/agents", ".vibe/skills", ".vibe/prompts", ".vibe/trusted_folders.toml", ".agents/skills"},
		logins:   []string{".vibe/.env", ".vibe/auth_mechanism.json"},
		keychain: []keychainItem{{service: "ai.mistral.vibe", accounts: []string{"MISTRAL_API_KEY"}, file: ".vibe/.env", convert: vibeKey}},
	},
	domain.HarnessPi: {
		command: "pi", npm: "@earendil-works/pi-coding-agent", install: "npm install -g --no-fund --no-audit bun @victor-software-house/pi-acp\n", keys: keys(), login: []string{"pi"},
		homes:       map[string]string{"PI_CODING_AGENT_DIR": ".pi/agent"},
		settings:    []string{".pi/agent/settings.json", ".pi/agent/models.json", ".pi/agent/AGENTS.md", ".pi/agent/skills", ".pi/agent/prompts", ".pi/agent/extensions", ".pi/agent/themes", ".agents/skills", "data:pi"},
		logins:      []string{".pi/agent/auth.json"},
		sessionDirs: []string{"data:pi-acp/<session>"},
	},
	domain.HarnessTau: {
		command: "tau", uv: "tau-ai", keys: keys(), login: []string{"tau"},
		homes:    map[string]string{"TAU_HOME": ".tau"},
		settings: []string{".agents/skills"},
		logins:   []string{".tau"},
	},
	domain.HarnessKimchi: {
		command: "kimchi", script: "https://github.com/getkimchi/kimchi/releases/latest/download/install.sh", keys: []string{"KIMCHI_API_KEY"}, login: []string{"kimchi"},
		homes:    map[string]string{"KIMCHI_CODING_AGENT_DIR": ".config/kimchi/harness"},
		settings: []string{".config/kimchi", ".agents/skills"},
		logins:   []string{".config/kimchi/config.json"},
	},
	domain.HarnessPrimeAgent: {
		command: "prime-agent", script: "https://app.primeintellect.ai/prime-agent/install.sh", shell: "sh", keys: keys("PRIME_API_KEY"), login: []string{"prime-agent"},
		settings: []string{".prime/agent/settings.json", ".prime/agent/models.json", ".prime/agent/skills", ".agents/skills", "data:agent-runtime/prime-agent"},
		logins:   []string{".prime/agent/auth.json", "data:agent-runtime/prime-agent/auth.json"},
	},
	domain.HarnessAutohand: {
		command: "autohand", npm: "autohand-cli", install: compiler, keys: keys("AUTOHAND_API_KEY"), login: []string{"autohand", "login"},
		homes:    map[string]string{"AUTOHAND_HOME": ".autohand"},
		settings: []string{".autohand/skills", ".autohand/agents", ".autohand/AGENTS.md", ".agents/skills"},
		logins:   []string{".autohand/config.json"},
	},
	domain.HarnessFX: {
		command: "fx", script: "https://fx.sh/setup.sh", keys: keys(), login: []string{"fx", "login"},
		homes:    map[string]string{"FX_HOME": ".fx"},
		settings: []string{".agents/skills"},
		logins:   []string{".fx"},
	},
	domain.HarnessCommandCode: {
		command: "command-code", npm: "command-code", keys: []string{"COMMAND_CODE_API_KEY", "COMMANDCODE_API_KEY"}, login: []string{"command-code", "login"},
		settings:    []string{".commandcode/config.json", ".commandcode/providers.json", ".commandcode/settings.json", ".commandcode/mcp.json", ".commandcode/AGENTS.md", ".commandcode/skills", ".commandcode/mods", ".agents/skills"},
		logins:      []string{".commandcode/auth.json"},
		sessionDirs: []string{"data:harnesses/command-code/<session>"},
	},
	domain.HarnessMastraCode: {
		command: "mastracode", keys: keys(), login: []string{"mastracode", "login"},
		install: `mkdir -p /opt/mastracode
cd /opt/mastracode
echo '{"dependencies":{"mastracode":"0.45.0"},"overrides":{"@mastra/code-sdk":"1.11.0"}}' > package.json
ONNXRUNTIME_NODE_INSTALL=skip npm install --no-fund --no-audit
npm cache clean --force
ln -s /opt/mastracode/node_modules/.bin/mastracode /usr/local/bin/mastracode`,
		settings:    []string{".mastracode", ".agents/skills", "data:mastra-code/profile"},
		logins:      []string{"data:mastra-code/profile/auth.json"},
		sessionDirs: []string{"data:mastra-code/sessions/<session>", "data:mastra-code/launches/<session>"},
	},
	domain.HarnessHermes: {
		command: "hermes", script: "https://hermes-agent.nousresearch.com/install.sh", keys: keys("NOUS_API_KEY"), login: []string{"hermes", "model"},
		homes:       map[string]string{"HERMES_HOME": ".hermes"},
		settings:    []string{".hermes/config.yaml", ".hermes/skills", ".hermes/SOUL.md", ".agents/skills"},
		logins:      []string{".hermes/auth.json", ".hermes/.env"},
		sessionDirs: []string{"data:agents/hermes/<session>"},
	},
	domain.HarnessOpenInterpreter: {
		command: "interpreter", script: "https://www.openinterpreter.com/install", shell: "sh", install: "OPEN_INTERPRETER_RELEASE=rust-v0.0.56 ", keys: keys(), login: []string{"interpreter", "login", "--device-auth"},
		homes:    map[string]string{"INTERPRETER_HOME": ".openinterpreter"},
		settings: []string{".openinterpreter/config.toml", ".openinterpreter/skills", ".openinterpreter/AGENTS.md", ".agents/skills"},
		logins:   []string{".openinterpreter/auth.json"},
	},
	domain.HarnessUnreal: {
		command: "ao", keys: keys(),
		settings:    []string{".codex/skills", ".agents/skills", "data:agent-runtime/unreal-agent"},
		logins:      []string{".codex/auth.json"},
		sessionDirs: []string{"data:chat-hosts/<session>"},
	},
	domain.HarnessMiMoCode: {
		command: "mimo", npm: "@mimo-ai/cli", keys: keys("MIMO_API_KEY"), login: []string{"mimo", "auth", "login"},
		settings: []string{".config/mimocode", ".agents/skills"},
		logins:   []string{".local/share/mimocode/auth.json"},
	},
	domain.HarnessMiniMaxCode: {
		command: "mcode", npm: "@minimax-ai/code", keys: []string{"MINIMAX_API_KEY", "MINIMAX_BASE_URL"}, login: []string{"mcode", "login"},
		homes:       map[string]string{"MINIMAX_DATA_DIR": ".minimax"},
		settings:    []string{".minimax/config.yaml", ".minimax/region.json", ".minimax/skills", ".minimax/plugins", ".agents/skills"},
		logins:      []string{".minimax/auth"},
		sessionDirs: []string{"data:agents/minimax-code/<session>"},
	},
	domain.HarnessMemcode: {
		command: "memcode", script: "https://memcode.ai/install.sh", shell: "sh", keys: keys("MEMCODE_API_TOKEN", "MEMCODE_CREDENTIALS", "MEMCODE_CREDENTIAL_SOURCE", "MEMCODE_ENDPOINT_URL"), login: []string{"memcode", "auth"},
		settings:    []string{".config/memcode", ".agents/skills"},
		logins:      []string{".config/memcode/.env"},
		sessionDirs: []string{"data:agent-launches/memcode/<session>"},
	},
	domain.HarnessFreebuff: {
		command: "freebuff", why: "PullCrew cannot start Freebuff at all yet, with or without a container: it does not accept standing instructions.",
	},
	domain.HarnessDeepSeek: {
		command: "dsh", npm: "@deepseek-ai/dsh", node: "24", keys: []string{"DEEPSEEK_API_KEY", "DEEPSEEK_BASE_URL"},
		homes:    map[string]string{"DSH_HOME": ".dsh"},
		settings: []string{".dsh/cordis.patch.yml", ".dsh/skills", ".agents/skills"},
		logins:   []string{".dsh/.credentials.yaml"},
	},
	domain.HarnessDockerAgent: {
		command: "docker-agent", keys: keys("AO_DOCKER_AGENT_CONFIG"), login: []string{"docker-agent", "setup"},
		install: `: <version>
curl -fsSL "https://github.com/docker/docker-agent/releases/latest/download/docker-agent-linux-$(dpkg --print-architecture)" -o /usr/local/bin/docker-agent
chmod 0755 /usr/local/bin/docker-agent`,
		settings: []string{".config/cagent", ".agents/skills", "data:agent-runtime/docker-agent"},
		logins:   []string{".config/cagent/.env"},
	},
	domain.HarnessStakpak: {
		command: "stakpak", script: "https://stakpak.dev/install.sh", keys: keys("STAKPAK_API_KEY"), login: []string{"stakpak", "auth", "login"},
		settings:    []string{".stakpak/config.toml", ".stakpak/skills", ".agents/skills"},
		logins:      []string{".stakpak/auth.toml"},
		sessionDirs: []string{"data:agents/stakpak/<session>"},
	},
	domain.HarnessPerplexity: {
		command: "perplexity", script: "https://releases.perplexity.ai/install.sh", shell: "sh", keys: []string{"PERPLEXITY_API_KEY"}, login: []string{"perplexity", "login"},
		homes:    map[string]string{"PPLX_HOME": ".perplexity"},
		settings: []string{".agents/skills"},
		logins:   []string{".perplexity"},
	},
}
