import { createHash } from "node:crypto";

const MAX_INSTANCES = 5000;
const MAX_PAGES = 200;
const MAX_VALUES = 50_000;
const RENDER_LIMIT_MS = 10_000;
const REFRESH_GAP_MS = 50;
const POSITIONS = ["before", "after", "inside-start", "inside-end"];
const ID = /^[a-z0-9][a-z0-9_-]{0,62}$/i;

const isEmpty = (value) => value === undefined || value === null || typeof value === "boolean";
const list = (value) => (Array.isArray(value) ? value : [value]).filter((entry) => !isEmpty(entry));

const nodes = {
	text: (text, options = {}) => ({ type: "text", text: String(text ?? ""), ...options }),
	link: (label, url) => ({ type: "link", label: String(label), url: String(url) }),
	icon: (name, options = {}) => ({ type: "icon", name, ...options }),
	badge: (label, options = {}) => ({ type: "badge", label: String(label), ...options }),
	button: (label, onClick, options = {}) => ({ type: "button", label: String(label), onClick, ...options }),
	row: (children, options = {}) => ({ type: "row", children: list(children), ...options }),
	column: (children, options = {}) => ({ type: "column", children: list(children), ...options }),
	card: (options) => ({ type: "card", ...options, children: list(options.children), actions: list(options.actions) }),
	list: (items) => ({ type: "list", items: list(items).map((item) => ({ ...item, drag: isEmpty(item.drag) ? undefined : String(item.drag), actions: list(item.actions) })) }),
	table: ({ columns, rows }) => ({ type: "table", columns, rows }),
	form: (options) => ({ type: "form", ...options, fields: list(options.fields) }),
	menu: (label, items, options = {}) => ({ type: "menu", label: String(label), items: list(items).map((item) => (item === "separator" ? { separator: true } : item)), ...options }),
	tabs: (tabs) => ({ type: "tabs", tabs: list(tabs).map((tab) => ({ ...tab, children: list(tab.children) })) }),
	progress: (value, options = {}) => ({ type: "progress", value: value ?? null, ...options }),
	dialog: (label, options) => ({ type: "dialog", label: String(label), ...options, children: list(options.children) }),
	web: (options) => ({ type: "web", ...options }),
};

export function createUi({ uses, places, call, log }) {
	const parts = new Map();
	const instances = new Map();
	const pages = new Map();
	let lastCall = 0;

	const fail = (message) => {
		throw new Error(message);
	};
	const allowed = (name) => {
		if (!uses.ui?.includes(name)) fail(`"${name}" is not in uses.ui in plugin.json`);
	};

	let started = false;
	let sendingParts = false;
	const partsNow = () => ({ parts: [...parts.values()].map(({ render: _, ...part }) => part) });
	function sendParts() {
		if (!started || sendingParts) return;
		sendingParts = true;
		queueMicrotask(() => {
			sendingParts = false;
			call("ui.parts", partsNow()).catch((error) => log(error));
		});
	}
	async function start() {
		started = true;
		if (parts.size > 0) await call("ui.parts", partsNow());
	}

	let stale = new Set();
	let refreshTimer;
	let lastRefresh = 0;
	function refresh(id) {
		if (id !== undefined && !parts.has(id)) fail(`there is no part "${id}"`);
		stale.add(id ?? "");
		refreshTimer ??= setTimeout(() => {
			refreshTimer = undefined;
			lastRefresh = Date.now();
			const ids = stale.has("") ? [] : [...stale];
			stale = new Set();
			call("ui.changed", { parts: ids }).catch((error) => log(error));
		}, Math.max(0, lastRefresh + REFRESH_GAP_MS - Date.now()));
	}

	function put(part) {
		if (typeof part.id !== "string" || !ID.test(part.id)) fail("a part needs an id of letters, digits, - and _");
		if (typeof part.render !== "function") fail(`part "${part.id}" needs a render function`);
		parts.set(part.id, part);
		sendParts();
		return Object.freeze({ refresh: () => refresh(part.id), remove: () => remove(part.id) });
	}
	function remove(id) {
		if (parts.delete(id)) sendParts();
	}
	function whole(kind, { id, title, icon, render }) {
		allowed(kind);
		if (typeof title !== "string" || !title.trim()) fail(`${kind} "${id}" needs a title`);
		return put({ id, kind, title: title.trim(), icon, render });
	}

	const ui = Object.freeze({
		...nodes,
		add({ id, near, nearElement, position, render }) {
			if (nearElement !== undefined) {
				allowed("anywhere");
				if (near !== undefined) fail(`part "${id}" takes near or nearElement, not both`);
				if (typeof nearElement !== "string" || !nearElement.trim()) fail(`part "${id}" needs a CSS selector in nearElement`);
				const beside = position ?? "after";
				if (!POSITIONS.includes(beside)) fail(`position is ${POSITIONS.map((name) => `"${name}"`).join(", ")}, not "${beside}"`);
				return put({ id, kind: "anywhere", selector: nearElement.trim(), position: beside, render });
			}
			allowed(near);
			const place = places.find((candidate) => candidate.name === near && candidate.positions.length > 0);
			if (!place) fail(`"${near}" is not a place to add to`);
			const at = position ?? place.positions[0];
			if (!place.positions.includes(at)) fail(`"${near}" takes ${place.positions.map((name) => `"${name}"`).join(" or ")}, not "${at}"`);
			return put({ id, kind: "place", near, position: at, render });
		},
		page: (part) => whole("page", part),
		panel: (part) => whole("panel", part),
		floating: (part) => whole("floating", part),
		settings({ id = "settings", render }) {
			allowed("settings");
			return put({ id, kind: "settings", render });
		},
		refresh,
		remove,
	});

	function serialize(root, calls) {
		let count = 0;
		const visit = (value) => {
			if (++count > MAX_VALUES) fail("this part is too large");
			if (typeof value === "function") {
				const id = ++lastCall;
				calls.set(id, value);
				return { call: id };
			}
			if (Array.isArray(value)) return value.map(visit);
			if (value && typeof value === "object") {
				if (value.type === "web") value = web(value);
				return Object.fromEntries(Object.entries(value).filter(([, entry]) => entry !== undefined).map(([key, entry]) => [key, key === "data" || key === "value" || key === "values" ? entry : visit(entry)]));
			}
			return value;
		};
		if (isEmpty(root)) return null;
		return visit(Array.isArray(root) ? nodes.row(root) : typeof root === "object" ? root : nodes.text(root));
	}

	function web({ html, ...rest }) {
		if (typeof html !== "string") fail("web needs html");
		const page = createHash("sha256").update(html).digest("hex").slice(0, 32);
		pages.delete(page);
		pages.set(page, html);
		if (pages.size > MAX_PAGES) pages.delete(pages.keys().next().value);
		return { ...rest, page };
	}

	async function renderOne({ part: id, context }) {
		const part = parts.get(id);
		if (!part) return { node: null };
		let timer;
		try {
			const tooLong = new Promise((_, reject) => {
				timer = setTimeout(() => reject(new Error(`it took more than ${RENDER_LIMIT_MS / 1000} seconds`)), RENDER_LIMIT_MS);
			});
			const root = await Promise.race([part.render(Object.freeze({ ...context })), tooLong]);
			const calls = new Map();
			const node = serialize(root, calls);
			const key = JSON.stringify([id, context]);
			const previous = instances.get(key)?.calls;
			instances.delete(key);
			instances.set(key, { calls, previous });
			if (instances.size > MAX_INSTANCES) instances.delete(instances.keys().next().value);
			return { node };
		} catch (error) {
			log(`part "${id}" could not be drawn:`, error);
			return { error: error instanceof Error ? error.message : String(error) };
		} finally {
			clearTimeout(timer);
		}
	}

	const methods = {
		"ui.render": async ({ requests }) => ({ results: await Promise.all(requests.map(renderOne)) }),
		"ui.act": async ({ part, context, call: id, value }) => {
			const instance = instances.get(JSON.stringify([part, context]));
			const run = instance?.calls.get(id) ?? instance?.previous?.get(id);
			if (!run) {
				refresh();
				throw new Error("this part has changed; try again");
			}
			try {
				await run(value ?? undefined);
			} catch (error) {
				log(`part "${part}" failed:`, error);
				throw new Error(error instanceof Error ? error.message : String(error));
			} finally {
				refresh();
			}
		},
		"ui.page": ({ page }) => ({ html: pages.get(page) ?? null }),
	};

	return { ui, methods, start };
}
