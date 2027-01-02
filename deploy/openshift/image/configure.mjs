// Prepares the home folder at every start: certificates, git, glab and the
// agents' LiteLLM settings. It prints the variables that start.sh exports.
import { spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import tls from "node:tls";
import { pathToFileURL } from "node:url";

const SYSTEM_CAS = "/etc/ssl/certs/ca-certificates.crt";

const log = (message) => console.error(`pullcrew: ${message}`);

export function truthy(value) {
	return /^(1|t|true)$/i.test(value ?? "");
}

export function litellmRoot(value) {
	return (value ?? "").trim().replace(/\/+$/, "").replace(/\/v1$/, "");
}

// GITLAB_HOST may be a bare host or a full address.
export function hostOf(value) {
	const text = (value ?? "").trim();
	if (!text) return "";
	return new URL(text.includes("://") ? text : `https://${text}`).host;
}

export function certificateTargets(env) {
	const listed = (env.TRUST_HOSTS ?? "").split(",").map((host) => host.trim());
	const targets = [env.GITLAB_HOST, env.LITELLM_BASE_URL, env.NPM_CONFIG_REGISTRY, env.PIP_INDEX_URL, ...listed]
		.map((value) => (value ?? "").trim())
		.filter((value) => value && !value.startsWith("http://"))
		.map(hostOf);
	return [...new Set(targets)];
}

function fetchChain(target) {
	const { hostname, port } = new URL(`https://${target}`);
	return new Promise((resolve, reject) => {
		const socket = tls.connect({ host: hostname, port: Number(port || 443), servername: hostname, rejectUnauthorized: false }, () => {
			const chain = [];
			const seen = new Set();
			let certificate = socket.getPeerCertificate(true);
			while (certificate?.raw && !seen.has(certificate.fingerprint256)) {
				seen.add(certificate.fingerprint256);
				chain.push(toPem(certificate.raw));
				certificate = certificate.issuerCertificate;
			}
			socket.destroy();
			resolve(chain);
		});
		socket.setTimeout(5000, () => socket.destroy(new Error("no answer in 5 seconds")));
		socket.on("error", reject);
	});
}

function toPem(raw) {
	return `-----BEGIN CERTIFICATE-----\n${raw.toString("base64").replace(/(.{64})/g, "$1\n").trimEnd()}\n-----END CERTIFICATE-----\n`;
}

async function trustCertificates(env, exports) {
	const bundle = join(env.PULLCREW_RUN_DIR, "ca-certificates.crt");
	const parts = [readFileSync(SYSTEM_CAS, "utf8")];
	for (const target of certificateTargets(env)) {
		try {
			const chain = await fetchChain(target);
			parts.push(...chain);
			log(`trusting the ${chain.length} certificate(s) that ${target} sent`);
		} catch (error) {
			log(`could not read the certificate of ${target}: ${error.message}`);
		}
	}
	writeFileSync(bundle, parts.join("\n"));
	for (const name of ["SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "CODEX_CA_CERTIFICATE", "NODE_EXTRA_CA_CERTS"]) exports[name] = bundle;
}

function writeFile(path, content, mode = 0o600) {
	mkdirSync(dirname(path), { recursive: true });
	const temporary = `${path}.pullcrew-tmp`;
	writeFileSync(temporary, content, { mode });
	chmodSync(temporary, mode);
	renameSync(temporary, path);
}

// OpenCode's file may have comments and trailing commas.
export function plainJson(text) {
	const strings = String.raw`"(?:\\.|[^"\\])*"`;
	const comments = text.replace(new RegExp(String.raw`(${strings})|//[^\n]*|/\*[\s\S]*?\*/`, "g"), (_, string) => string ?? "");
	return comments.replace(new RegExp(String.raw`(${strings})|,(?=\s*[}\]])`, "g"), (_, string) => string ?? "");
}

// A file that cannot be read as JSON is the user's: keep a copy beside it.
function updateJson(path, change) {
	let value = {};
	if (existsSync(path)) {
		try {
			const text = readFileSync(path, "utf8");
			const plain = plainJson(text);
			value = JSON.parse(plain);
			if (plain !== text) writeFile(`${path}.before`, text);
		} catch {
			copyFileSync(path, `${path}.unreadable`);
			log(`${path} is not plain JSON; its old text is in ${path}.unreadable`);
		}
	}
	change(value);
	writeFile(path, `${JSON.stringify(value, null, 2)}\n`);
}

async function listModels(root, key) {
	const response = await fetch(`${root}/v1/models`, {
		headers: { authorization: `Bearer ${key}` },
		signal: AbortSignal.timeout(10_000),
	});
	if (!response.ok) throw new Error(`HTTP ${response.status}`);
	const { data } = await response.json();
	return data.filter((model) => !model.supported_parameters?.length || model.supported_parameters.includes("tools")).map(({ id }) => id);
}

async function configureLitellm(env, home, exports) {
	const root = litellmRoot(env.LITELLM_BASE_URL);
	if (!root) return log("LITELLM_BASE_URL is not set; the agents have no models yet");
	const key = env.LITELLM_API_KEY ?? "";
	let models = [];
	let listed = false;
	try {
		models = await listModels(root, key);
		listed = true;
		log(`LiteLLM offers ${models.length} model(s)`);
	} catch (error) {
		log(`could not list LiteLLM's models: ${error.message}`);
	}
	const model = env.LITELLM_MODEL || models[0];
	if (model && !models.includes(model)) models.unshift(model);

	Object.assign(exports, { ANTHROPIC_BASE_URL: root, ANTHROPIC_AUTH_TOKEN: key, OPENAI_BASE_URL: `${root}/v1`, OPENAI_API_KEY: key });
	if (!model) return;
	for (const name of ["ANTHROPIC_MODEL", "OPENAI_MODEL"]) exports[name] = env[name] || model;
	exports.ANTHROPIC_SMALL_FAST_MODEL = env.ANTHROPIC_SMALL_FAST_MODEL || exports.ANTHROPIC_MODEL;

	const provider = {
		npm: "@ai-sdk/openai-compatible",
		name: "LiteLLM",
		options: { baseURL: `${root}/v1`, apiKey: "{env:LITELLM_API_KEY}" },
		models: Object.fromEntries(models.map((id) => [id, { name: id }])),
	};
	const files = [join(home, ".config/kilo/kilo.json")];
	// The user edits OpenCode's file in the app, so it changes only after the address or the model here did.
	const written = join(home, ".ao/opencode-written-for");
	const current = JSON.stringify([root, env.LITELLM_MODEL ?? ""]);
	const config = join(home, ".config/opencode/opencode.json");
	const opencode = !existsSync(config) && existsSync(`${config}c`) ? `${config}c` : config;
	if (!existsSync(opencode) || !existsSync(written) || readFileSync(written, "utf8") !== current) files.push(opencode);
	for (const path of files) {
		updateJson(path, (config) => {
			const before = config.provider?.litellm;
			config.$schema ??= "https://opencode.ai/config.json";
			config.provider = { ...config.provider, litellm: { ...before, ...provider, options: { ...before?.options, ...provider.options }, models: { ...provider.models, ...before?.models } } };
			config.enabled_providers ??= ["litellm"];
			if (env.LITELLM_MODEL || !config.model) config.model = `litellm/${model}`;
			config.autoupdate = false;
			config.share = "disabled";
		});
	}
	if (files.includes(opencode) && listed) writeFile(written, current);
	updateJson(join(home, ".config/crush/crush.json"), (config) => {
		config.providers = {
			...config.providers,
			litellm: { name: "LiteLLM", type: "openai-compat", base_url: `${root}/v1`, api_key: "$LITELLM_API_KEY", models: models.map((id) => ({ id, name: id, context_window: 128000, default_max_tokens: 8192 })) },
		};
		config.models ??= Object.fromEntries(["large", "small"].map((size) => [size, { provider: "litellm", model }]));
		config.options = { ...config.options, disable_provider_auto_update: true, disable_metrics: true };
	});
	updateJson(join(home, ".pi/agent/models.json"), (config) => {
		config.providers = {
			...config.providers,
			litellm: { baseUrl: `${root}/v1`, api: "openai-completions", apiKey: "$LITELLM_API_KEY", models: models.map((id) => ({ id })) },
		};
	});
	updateJson(join(home, ".pi/agent/settings.json"), (config) => {
		config.defaultProvider ??= "litellm";
		config.defaultModel ??= model;
	});
	updateJson(join(home, ".claude.json"), (config) => {
		config.hasCompletedOnboarding = true;
	});
	const codex = join(home, ".codex/config.toml");
	if (!existsSync(codex)) {
		writeFile(codex, [
			`model = ${JSON.stringify(model)}`,
			'model_provider = "litellm"',
			"check_for_update_on_startup = false",
			"",
			"[model_providers.litellm]",
			'name = "LiteLLM"',
			`base_url = ${JSON.stringify(`${root}/v1`)}`,
			'env_key = "LITELLM_API_KEY"',
			'wire_api = "responses"',
			"",
		].join("\n"));
	}
}

function run(command, args, options) {
	const result = spawnSync(command, args, { encoding: "utf8", ...options });
	if (result.status !== 0) log(`${command} ${args.slice(0, 3).join(" ")} failed: ${(result.stderr || result.error?.message || "").trim()}`);
}

function configureGit(env, exports) {
	run("git", ["config", "--global", "http.sslVerify", String(!truthy(env.AO_TLS_SKIP_VERIFY))]);
	if (env.GIT_USER_NAME) run("git", ["config", "--global", "user.name", env.GIT_USER_NAME]);
	if (env.GIT_USER_EMAIL) run("git", ["config", "--global", "user.email", env.GIT_USER_EMAIL]);
	const host = hostOf(env.GITLAB_HOST);
	if (!host) return;
	exports.GITLAB_HOST = host;
	exports.AO_GITLAB_ALLOWED_HOSTS = [...new Set([host, ...(env.AO_GITLAB_ALLOWED_HOSTS ?? "").split(",").filter(Boolean)])].join(",");
	if (env.GITLAB_TOKEN) exports.AO_GITLAB_HOST_TOKENS = env.AO_GITLAB_HOST_TOKENS || `${host}=${env.GITLAB_TOKEN}`;
	const scheme = env.GITLAB_HOST.startsWith("http://") ? "http" : "https";
	run("git", ["config", "--global", `credential.${scheme}://${host}.helper`, "/opt/pullcrew/programs/git-credential-gitlab"]);
	run("glab", ["config", "set", "api_protocol", scheme, "--host", host]);
	run("glab", ["config", "set", "git_protocol", scheme, "--host", host]);
	run("glab", ["config", "set", "check_update", "false", "--global"]);
	if (truthy(env.AO_TLS_SKIP_VERIFY)) run("glab", ["config", "set", "skip_tls_verify", "true", "--host", host]);
}

function configureNpm(env, home, exports) {
	const registry = (env.NPM_CONFIG_REGISTRY ?? "").trim();
	if (!registry) return;
	Object.assign(exports, {
		YARN_REGISTRY: registry,
		YARN_NPM_REGISTRY_SERVER: registry.replace(/\/+$/, ""),
		COREPACK_NPM_REGISTRY: registry.replace(/\/+$/, ""),
		// Lockfiles name the registry they were made with.
		NPM_CONFIG_REPLACE_REGISTRY_HOST: "always",
	});
	if (!env.AO_NPM_TOKEN) return;
	exports.YARN_NPM_AUTH_TOKEN = env.AO_NPM_TOKEN;
	exports.NPM_CONFIG_USERCONFIG = join(home, ".ao/npmrc");
	writeFile(exports.NPM_CONFIG_USERCONFIG, `${registry.replace(/^https?:/, "").replace(/\/*$/, "/")}:_authToken=\${AO_NPM_TOKEN}\n`);
}

// What the user entered in the app wins over the variables of the container.
export function savedConnections(home) {
	const path = join(home, ".ao/connections.json");
	return existsSync(path) ? JSON.parse(readFileSync(path, "utf8")) : {};
}

function skipChecks(env, exports) {
	Object.assign(exports, {
		NODE_TLS_REJECT_UNAUTHORIZED: "0",
		NODE_NO_WARNINGS: "1",
		NPM_CONFIG_STRICT_SSL: "false",
		GIT_SSL_NO_VERIFY: "true",
		CURL_HOME: "/opt/pullcrew/insecure",
		PYTHONPATH: ["/opt/pullcrew/insecure/python", env.PYTHONPATH].filter(Boolean).join(":"),
		AGENT_BROWSER_ARGS: `${env.AGENT_BROWSER_ARGS},--ignore-certificate-errors`,
		CHROMIUM_FLAGS: "--ignore-certificate-errors",
	});
	const index = hostOf(env.PIP_INDEX_URL);
	if (index) exports.PIP_TRUSTED_HOST = index;
}

export async function configure(env, home) {
	const saved = savedConnections(home);
	env = { ...env, ...saved };
	const exports = { ...saved };
	if (truthy(env.AO_TLS_SKIP_VERIFY)) {
		process.env.NODE_TLS_REJECT_UNAUTHORIZED = "0";
		skipChecks(env, exports);
		await trustCertificates(env, exports);
	}
	configureGit(env, exports);
	configureNpm(env, home, exports);
	await configureLitellm(env, home, exports);
	return exports;
}

const quote = (value) => `'${value.replaceAll("'", `'\\''`)}'`;

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
	const exports = await configure(process.env, homedir());
	process.stdout.write(Object.entries(exports).map(([name, value]) => (value === "" ? `unset ${name}\n` : `export ${name}=${quote(value)}\n`)).join(""));
}
