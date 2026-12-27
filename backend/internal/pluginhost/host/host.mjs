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

methods.set("event", async ({ name, event }) => {
	const results = await Promise.allSettled((handlers.get(name) ?? []).map(async (handler) => handler(event)));
	const failed = results.filter((result) => result.status === "rejected").map((result) => describe(result.reason));
	if (failed.length > 0) throw new Error(failed.join("\n"));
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
