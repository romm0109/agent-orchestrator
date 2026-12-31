// Fills in the settings PullCrew and its agents need on an offline Windows VM.
// Run it again after changing settings.txt.
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import tls from "node:tls";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const home = homedir();
const windows = process.platform === "win32";
let problems = 0;
const ok = (text) => console.log(`  ok   ${text}`);
const problem = (text) => {
	problems++;
	console.log(`  !!   ${text}`);
};

const settings = {};
for (const line of readFileSync(join(here, "settings.txt"), "utf8").replace(/^\uFEFF/, "").split(/\r?\n/)) {
	const match = /^\s*([A-Z_]+)\s*=\s*(.*?)\s*$/.exec(line);
	if (match) settings[match[1]] = match[2];
}
const address = (value) => (value ? new URL(value.includes("://") ? value : `https://${value}`) : null);
const gitlab = address(settings.GITLAB_URL);
const root = settings.LITELLM_URL ? address(settings.LITELLM_URL).href.replace(/\/+$/, "").replace(/\/v1$/, "") : "";
const skip = /^(yes|true|1)$/i.test(settings.SKIP_CERTIFICATE_CHECKS ?? "");
if (skip) process.env.NODE_TLS_REJECT_UNAUTHORIZED = "0";
process.removeAllListeners("warning");

const variables = {
	AO_HARNESS_UPDATE_CHECKS: "0",
	AO_VERSION_REFRESH: "0",
	AO_TUI_VERSION_REFRESH: "0",
	AO_UPDATE_WHEN_IDLE: "0",
	AO_UPDATE_WHILE_RUNNING: "0",
	AO_MANAGED_HARNESS_INSTALLS: "0",
	AO_TELEMETRY_REMOTE: "off",
	DO_NOT_TRACK: "1",
	DISABLE_AUTOUPDATER: "1",
	DISABLE_TELEMETRY: "1",
	DISABLE_ERROR_REPORTING: "1",
	CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1",
	OPENCODE_DISABLE_AUTOUPDATE: "1",
	OPENCODE_DISABLE_MODELS_FETCH: "1",
	NPM_CONFIG_UPDATE_NOTIFIER: "false",
	PIP_DISABLE_PIP_VERSION_CHECK: "1",
};
if (settings.NPM_REGISTRY) variables.NPM_CONFIG_REGISTRY = settings.NPM_REGISTRY;
if (settings.PIP_INDEX) variables.PIP_INDEX_URL = settings.PIP_INDEX;

function run(command, args, options = {}) {
	const result = spawnSync(command, args, { encoding: "utf8", ...options });
	return { good: result.status === 0, out: (result.stdout ?? "").trim(), error: (result.stderr || result.error?.message || "").trim() };
}

function powershell(script, input = "") {
	return run(process.env.SETUP_VM_POWERSHELL ?? "powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", script], { input });
}

function updateJson(path, change) {
	let value = {};
	if (existsSync(path)) {
		try {
			value = JSON.parse(readFileSync(path, "utf8"));
		} catch {
			copyFileSync(path, `${path}.old`);
			problem(`${path} could not be read. Its old text is in ${path}.old`);
		}
	}
	change(value);
	mkdirSync(dirname(path), { recursive: true });
	writeFileSync(path, `${JSON.stringify(value, null, 2)}\n`);
}

function certificatesOf(url) {
	return new Promise((resolve, reject) => {
		const socket = tls.connect({ host: url.hostname, port: Number(url.port || 443), servername: url.hostname, rejectUnauthorized: false }, () => {
			const found = new Map();
			let certificate = socket.getPeerCertificate(true);
			while (certificate?.raw && !found.has(certificate.fingerprint256)) {
				found.set(certificate.fingerprint256, `-----BEGIN CERTIFICATE-----\n${certificate.raw.toString("base64").replace(/(.{64})/g, "$1\n").trimEnd()}\n-----END CERTIFICATE-----`);
				certificate = certificate.issuerCertificate;
			}
			socket.destroy();
			resolve([...found.values()]);
		});
		socket.setTimeout(5000, () => socket.destroy(new Error("no answer in 5 seconds")));
		socket.on("error", reject);
	});
}

console.log("\nPrograms");
const agents = join(here, "agents");
const python = join(here, "python");
const folders = [agents, python, join(python, "Scripts")];
for (const [name, command] of [["OpenCode", "opencode"], ["Qwen Code", "qwen"]]) {
	const result = windows ? run("cmd.exe", ["/d", "/c", join(agents, `${command}.cmd`), "--version"]) : { good: existsSync(join(agents, `${command}.cmd`)), out: "" };
	if (result.good) ok(`${name} ${result.out.split("\n")[0].trim()}`);
	else problem(`${name} did not start: ${result.error || "it is not in the agents folder"}`);
}
const pythonExe = join(python, "python.exe");
if (windows && existsSync(pythonExe)) {
	copyFileSync(pythonExe, join(python, "python3.exe"));
	if (!existsSync(join(python, "Scripts", "pip.exe"))) {
		const wheels = join(python, "Lib", "ensurepip", "_bundled");
		const pip = run(pythonExe, ["-m", "pip", "install", "--quiet", "--no-index", "--force-reinstall", join(wheels, readdirSync(wheels).find((name) => name.startsWith("pip-")))]);
		if (!pip.good) problem(`pip was not set up: ${pip.error}`);
	}
}
for (const program of ["git", "glab", windows ? pythonExe : "python3"]) {
	const result = run(program, ["--version"]);
	if (result.good) ok(result.out.split("\n")[0]);
	else problem(`${program} did not start (${result.error || "no error message"}). If you just installed it, open a new Command Prompt and run this again`);
}

if (skip) {
	console.log("\nCertificates");
	Object.assign(variables, { AO_TLS_SKIP_VERIFY: "true", NODE_TLS_REJECT_UNAUTHORIZED: "0", NODE_NO_WARNINGS: "1", NPM_CONFIG_STRICT_SSL: "false", GIT_SSL_NO_VERIFY: "true" });
	const pip = address(settings.PIP_INDEX);
	if (pip) variables.PIP_TRUSTED_HOST = pip.host;
	const parts = [...tls.rootCertificates];
	for (const url of [gitlab, address(root), address(settings.NPM_REGISTRY), pip].filter((url) => url?.protocol === "https:")) {
		try {
			const chain = await certificatesOf(url);
			parts.push(...chain);
			ok(`read ${chain.length} certificate(s) from ${url.host}`);
		} catch (error) {
			problem(`could not read the certificate of ${url.host}: ${error.message}`);
		}
	}
	const bundle = join(here, "company-certificates.pem");
	writeFileSync(bundle, `${parts.join("\n")}\n`);
	variables.CODEX_CA_CERTIFICATE = bundle;
	variables.REQUESTS_CA_BUNDLE = bundle;
}

console.log("\nGitLab");
const git = (...args) => {
	const result = run("git", ["config", "--global", ...args]);
	if (!result.good) problem(`git config ${args[0]} failed: ${result.error}`);
};
git("http.sslVerify", String(!skip));
git("core.longpaths", "true");
if (settings.GIT_NAME) git("user.name", settings.GIT_NAME);
if (settings.GIT_EMAIL) git("user.email", settings.GIT_EMAIL);
if (gitlab) {
	const scheme = gitlab.protocol.replace(":", "");
	Object.assign(variables, { GITLAB_HOST: gitlab.host, AO_GITLAB_ALLOWED_HOSTS: gitlab.host });
	if (settings.GITLAB_TOKEN) Object.assign(variables, { GITLAB_TOKEN: settings.GITLAB_TOKEN, AO_GITLAB_HOST_TOKENS: `${gitlab.host}=${settings.GITLAB_TOKEN}` });
	else problem("GITLAB_TOKEN is empty in settings.txt");
	const key = `credential.${gitlab.origin}.helper`;
	git("--replace-all", key, "");
	git("--add", key, '!f() { test "$1" = get && echo username=oauth2 && echo "password=$GITLAB_TOKEN"; }; f');
	const options = { api_protocol: scheme, git_protocol: scheme, ...(skip && { skip_tls_verify: "true" }) };
	for (const [name, value] of Object.entries(options)) run("glab", ["config", "set", name, value, "--host", gitlab.host]);
	run("glab", ["config", "set", "check_update", "false", "--global"]);
	try {
		const response = await fetch(new URL("/api/v4/user", gitlab), { headers: { "private-token": settings.GITLAB_TOKEN }, signal: AbortSignal.timeout(10_000) });
		if (response.ok) ok(`signed in as ${(await response.json()).username}`);
		else problem(`GitLab answered ${response.status}. Check the token`);
	} catch (error) {
		problem(`could not reach ${gitlab.host}: ${error.cause?.message ?? error.message}`);
	}
	if (windows && scheme === "https") {
		const trust = powershell(`try { Invoke-WebRequest -UseBasicParsing -TimeoutSec 10 -Uri '${gitlab.origin}' | Out-Null; 'good' } catch { if ("$($_.Exception.Status)" -match 'TrustFailure|SecureChannelFailure') { 'bad' } else { 'good' } }`);
		if (trust.out === "bad") problem(`Windows does not trust ${gitlab.host}. Ask IT to install the company certificate on the VM`);
		else ok(`Windows trusts ${gitlab.host}`);
	}
}

console.log("\nLiteLLM");
if (root) {
	const key = settings.LITELLM_KEY ?? "";
	let models = [];
	try {
		const response = await fetch(`${root}/v1/models`, { headers: { authorization: `Bearer ${key}` }, signal: AbortSignal.timeout(10_000) });
		if (!response.ok) throw new Error(`it answered ${response.status}`);
		models = (await response.json()).data.map(({ id }) => id);
		ok(`found ${models.length} model(s)`);
	} catch (error) {
		problem(`could not list the models: ${error.cause?.message ?? error.message}`);
	}
	const model = settings.LITELLM_MODEL || models[0];
	if (model && !models.includes(model)) models.unshift(model);
	Object.assign(variables, { LITELLM_API_KEY: key, ANTHROPIC_BASE_URL: root, ANTHROPIC_AUTH_TOKEN: key, OPENAI_BASE_URL: `${root}/v1`, OPENAI_API_KEY: key });
	if (model) {
		Object.assign(variables, { ANTHROPIC_MODEL: model, ANTHROPIC_SMALL_FAST_MODEL: model, OPENAI_MODEL: model });
		updateJson(join(home, ".config", "opencode", "opencode.json"), (config) => {
			config.$schema ??= "https://opencode.ai/config.json";
			config.provider = {
				...config.provider,
				litellm: { npm: "@ai-sdk/openai-compatible", name: "LiteLLM", options: { baseURL: `${root}/v1`, apiKey: "{env:LITELLM_API_KEY}" }, models: Object.fromEntries(models.map((id) => [id, { name: id }])) },
			};
			config.enabled_providers ??= ["litellm"];
			config.model ??= `litellm/${model}`;
			config.autoupdate = false;
			config.share = "disabled";
		});
		updateJson(join(home, ".claude.json"), (config) => {
			config.hasCompletedOnboarding = true;
		});
		const codex = join(home, ".codex", "config.toml");
		if (existsSync(codex)) ok(`kept your ${codex}`);
		else {
			mkdirSync(dirname(codex), { recursive: true });
			writeFileSync(codex, `model = ${JSON.stringify(model)}\nmodel_provider = "litellm"\ncheck_for_update_on_startup = false\n\n[model_providers.litellm]\nname = "LiteLLM"\nbase_url = ${JSON.stringify(`${root}/v1`)}\nenv_key = "LITELLM_API_KEY"\nwire_api = "responses"\n`);
		}
		ok(`the agents start with ${model}`);
	}
}

console.log("\nWindows");
const target = windows ? "User" : "Process";
const saved = powershell(
	`$ErrorActionPreference = 'Stop'; $in = [Console]::In.ReadToEnd() | ConvertFrom-Json
foreach ($p in $in.variables.PSObject.Properties) { [Environment]::SetEnvironmentVariable($p.Name, $p.Value, '${target}') }
$path = @($in.folders) + @(([Environment]::GetEnvironmentVariable('Path', '${target}') -split ';') | Where-Object { $_ -and $in.folders -notcontains $_ })
[Environment]::SetEnvironmentVariable('Path', ($path -join ';'), '${target}')
$in.variables.PSObject.Properties.Name.Count`,
	JSON.stringify({ variables, folders }).replace(/[^\x20-\x7e]/g, (char) => `\\u${char.charCodeAt(0).toString(16).padStart(4, "0")}`),
);
if (saved.good) ok(`saved ${saved.out} settings for your Windows user`);
else problem(`could not save the settings: ${saved.error}`);

console.log(problems ? `\n${problems} thing(s) to fix, marked !! above. Fix them and run this again.` : "\nAll set. Restart the VM, sign in and open PullCrew.");
process.exitCode = problems ? 1 : 0;
