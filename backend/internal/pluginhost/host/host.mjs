import { inspect } from "node:util";
import { pathToFileURL } from "node:url";
import { createInterface } from "node:readline";
import { createUi } from "./ui.mjs";

const send = process.stdout.write.bind(process.stdout);
process.stdout.write = process.stderr.write.bind(process.stderr);

const pending = new Map();
const handlers = new Map();
const methods = new Map();
let lastID = 0;
let startUi;

const write = (message) => send(JSON.stringify(message) + "\n");

function call(method, params) {
	const id = ++lastID;
	return new Promise((resolve, reject) => {
		pending.set(id, { resolve, reject });
		write({ id, method, params });
	});
}

const action = (name, input) => call("action", { name, input });

const stepMinutes = 30;
const failures = new WeakMap();

const saved = (value) => (value === undefined ? null : JSON.parse(JSON.stringify(value) ?? "null"));

async function runStep(workflow, name, work, minutes = stepMinutes) {
	const begun = await call("step.begin", { workflow, name });
	if (begun.done) return begun.result ?? undefined;
	let timer;
	const limit = new Promise((_, reject) => {
		timer = setTimeout(() => reject(new Error(`it took longer than ${minutes} minutes`)), minutes * 60_000);
	});
	let result;
	try {
		result = saved(await Promise.race([Promise.resolve().then(work), limit]));
	} catch (error) {
		const message = error instanceof Error ? error.message : inspect(error);
		await call("step.end", { workflow, name, error: message || "it failed" });
		throw error;
	} finally {
		clearTimeout(timer);
	}
	await call("step.end", { workflow, name, result });
	return result ?? undefined;
}

function createEvent(data, run) {
	const step = (name, start) => {
		if (typeof name !== "string" || name.trim() === "") throw new TypeError("a step needs a name as its first argument");
		if (run.names.has(name)) throw new Error(`the step name "${name}" is used twice`);
		run.names.add(name);
		const result = start().catch((error) => {
			const failure = error instanceof Error ? error : new Error(inspect(error));
			if (!failures.has(failure)) failures.set(failure, { run, name });
			throw failure;
		});
		run.steps.push(result.then(() => {}, () => {}));
		return result;
	};
	const act = (name, action, input) => step(name, () => call("step", { workflow: run.workflow, name, action, input }));
	return Object.freeze({
		...data,
		step: (name, work, options) => step(name, () => {
			if (typeof work !== "function") throw new TypeError(`e.step("${name}") needs a function`);
			return runStep(run.workflow, name, work, options?.timeoutMinutes);
		}),
		run: (name, command, options) => act(name, "run", { ...options, command }),
		review: (name, reviewer) => act(name, "review", { reviewer }),
		ask: (name, question, options) => act(name, "ask", { question, options }),
		sendBack: (name, message) => act(name, "sendBack", { message }),
		message: (name, message, options) => act(name, "message", { workerId: options?.workerId ?? data.workerId, message }),
		startWorker: (name, input) => act(name, "startWorker", { projectId: data.projectId, ...input }),
		notify: (name, input) => act(name, "notify", { workerId: data.workerId, ...input }),
	});
}

process.on("unhandledRejection", (reason) => {
	const failed = failures.get(reason);
	if (!failed) throw reason;
	failed.run.failure ??= reason;
});

function createAo({ plugin, uses, places }) {
	const log = (...values) => {
		process.stderr.write(values.map((v) => (typeof v === "string" ? v : inspect(v))).join(" ") + "\n");
	};
	const { ui, methods: uiMethods, start } = createUi({ uses, places, call, log });
	for (const [name, run] of Object.entries(uiMethods)) methods.set(name, run);
	startUi = start;
	return Object.freeze({
		plugin: Object.freeze({ id: plugin.id, version: plugin.version }),
		on(event, handler) {
			if (!uses.events?.includes(event)) {
				throw new Error(`"${event}" is not in uses.events in plugin.json`);
			}
			if (typeof handler !== "function") throw new TypeError(`ao.on("${event}") needs a function`);
			handlers.set(event, [...(handlers.get(event) ?? []), handler]);
		},
		log,
		ui,
		storage: Object.freeze({
			get: (key) => call("storage.get", { key }),
			set: (key, value) => call("storage.set", { key, value: value ?? null }),
			delete: (key) => call("storage.delete", { key }),
			keys: () => call("storage.keys", {}),
		}),
		projects: () => call("read", { what: "projects" }),
		workers: (filter) => call("read", { what: "workers", projectId: filter?.projectId }),
		worker: (workerId) => call("read", { what: "worker", workerId }),
		message: (workerId, message) => action("message", { workerId, message }),
		startWorker: (input) => action("startWorker", input),
		notify: (input) => action("notify", input),
	});
}

methods.set("start", async (params) => {
	const loaded = await import(pathToFileURL(params.main).href);
	const setup = typeof loaded.default === "function" ? loaded.default : loaded.default?.default;
	if (typeof setup !== "function") throw new Error("the plugin has no default export function");
	await setup(createAo(params));
	await startUi();
});

methods.set("event", async ({ name, event, workflow }) => {
	const run = { workflow, names: new Set(), steps: [], failure: undefined };
	const given = createEvent(event, run);
	const results = await Promise.allSettled((handlers.get(name) ?? []).map(async (handler) => handler(given)));
	for (let waited = 0; waited < run.steps.length; ) {
		const steps = run.steps.slice(waited);
		waited = run.steps.length;
		await Promise.all(steps);
	}
	await new Promise(setImmediate);
	const failure = results.find((result) => result.status === "rejected")?.reason ?? run.failure;
	if (failure === undefined) return { ok: true };
	const message = failure instanceof Error ? failure.message : inspect(failure);
	return { ok: false, step: failures.get(failure)?.name, message, stack: describe(failure) };
});

methods.set("ping", () => null);

const describe = (error) => (error instanceof Error ? (error.stack ?? error.message) : inspect(error));

async function answer({ id, method, params }) {
	try {
		const run = methods.get(method);
		if (!run) throw new Error(`unknown method ${method}`);
		write({ id, result: (await run(params ?? {})) ?? null });
	} catch (error) {
		write({ id, error: { message: method.startsWith("ui.") && error instanceof Error ? error.message : describe(error) } });
	}
}

createInterface({ input: process.stdin })
	.on("line", (line) => {
		const message = JSON.parse(line);
		if (message.method) {
			void answer(message);
			return;
		}
		const waiting = pending.get(message.id);
		pending.delete(message.id);
		if (!message.error) waiting?.resolve(message.result ?? undefined);
		else waiting?.reject(Object.assign(new Error(message.error.message), { code: message.error.code }));
	})
	.on("close", () => process.exit(0));
