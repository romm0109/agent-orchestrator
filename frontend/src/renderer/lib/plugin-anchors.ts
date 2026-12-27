import type { PlacedPart, PluginPlacePosition } from "./plugin-ui";

export type PluginAnchor = { key: string; selector: string; position: PluginPlacePosition };
/** What the element a part is next to is about, as far as the page says. */
export type PluginAnchorAbout = { workerId?: string; projectId?: string; messageId?: string; messageRole?: string; sidebar?: boolean };
export type PluginAnchorSpot = { id: number; host: HTMLElement; target: Element; about: PluginAnchorAbout };

const HOST = "data-plugin-host";
const CLOSED = `[${HOST}], [data-plugin], [data-plugin-place], [data-plugin-closed], [data-plugin-worker=""], .xterm, [data-slot="titlebar-nav"], iframe, head, script, style`;
const CHILDLESS = "input, textarea, select, img, svg, video, audio, canvas, br, hr, iframe";
const MAX_SPOTS = 200;
const MIN_GAP_MS = 50;

let anchors: PluginAnchor[] = [];
let spots = new Map<string, PluginAnchorSpot[]>();
const watchers = new Set<() => void>();
let observer: MutationObserver | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
let lastPass = 0;
let nextId = 1;
const found = new Set<string>();

export const pluginAnchorKey = ({ plugin, part }: PlacedPart) => JSON.stringify([plugin.id, part.id, part.selector, part.position]);

/** Whether a part's selector found anything since the app started. */
export const wasPluginAnchorFound = (key: string) => found.has(key);

export function isPluginSelector(selector: string): boolean {
	try {
		document.createDocumentFragment().querySelector(selector);
		return true;
	} catch {
		return false;
	}
}

export const isClosedToPlugins = (target: Element) => target.closest(CLOSED) !== null;

function isHost(node: Node | null): node is HTMLElement {
	return node instanceof HTMLElement && node.hasAttribute(HOST);
}

function targetsOf({ selector, position }: PluginAnchor): Element[] {
	let matches: NodeListOf<Element>;
	try {
		matches = document.body.querySelectorAll(selector);
	} catch {
		return [];
	}
	const inside = position === "inside-start" || position === "inside-end";
	const targets: Element[] = [];
	for (const target of matches) {
		if (isClosedToPlugins(target) || (inside && target.matches(CHILDLESS)) || target.parentElement?.closest("svg")) continue;
		targets.push(target);
		if (targets.length === MAX_SPOTS) break;
	}
	return targets;
}

function aboutOf(target: Element): PluginAnchorAbout {
	const worker = target.closest("[data-plugin-worker], [data-session-id]");
	const message = target.closest("[data-chat-message-id]");
	return {
		workerId: worker?.getAttribute("data-plugin-worker") ?? worker?.getAttribute("data-session-id") ?? undefined,
		projectId: target.closest("[data-project-id]")?.getAttribute("data-project-id") ?? undefined,
		messageId: message?.getAttribute("data-chat-message-id") ?? undefined,
		messageRole: message?.getAttribute("data-chat-message-role") ?? undefined,
		sidebar: target.closest("[data-slot='sidebar-container']") !== null,
	};
}

/** Whether only other plugins' parts lie between the part and what it is next to. */
function isInPlace(host: HTMLElement, target: Element, position: PluginPlacePosition): boolean {
	const inside = position === "inside-start" || position === "inside-end";
	if (host.parentNode !== (inside ? target : target.parentNode)) return false;
	const forward = position === "before" || position === "inside-end";
	let next: Node | null = host;
	do next = forward ? next.nextSibling : next.previousSibling; while (isHost(next));
	return next === (inside ? null : target);
}

function putInPlace(host: HTMLElement, target: Element, position: PluginPlacePosition) {
	if (position === "before") return target.before(host);
	if (position === "inside-end") return target.append(host);
	let after: Node | null = position === "after" ? target : null;
	let next = after ? after.nextSibling : target.firstChild;
	while (isHost(next)) {
		after = next;
		next = next.nextSibling;
	}
	(position === "after" ? target.parentNode! : target).insertBefore(host, next);
}

function pass() {
	clearTimeout(timer);
	timer = undefined;
	lastPass = performance.now();
	const next = new Map<string, PluginAnchorSpot[]>();
	let changed = anchors.length !== spots.size;
	for (const anchor of anchors) {
		const before = spots.get(anchor.key) ?? [];
		const byTarget = new Map(before.map((spot) => [spot.target, spot]));
		const now = targetsOf(anchor).map((target) => {
			const known = byTarget.get(target);
			byTarget.delete(target);
			const about = aboutOf(target);
			const spot = known && JSON.stringify(known.about) === JSON.stringify(about) ? known : { id: known?.id ?? nextId++, host: known?.host ?? createHost(target), target, about };
			return spot;
		});
		if (byTarget.size > 0 || now.length !== before.length || now.some((spot, index) => spot !== before[index])) changed = true;
		if (now.length > 0) found.add(anchor.key);
		next.set(anchor.key, now);
	}
	// Placed only after every style was read, so the page is laid out once.
	for (const { key, position } of anchors) for (const { host, target } of next.get(key)!) if (!isInPlace(host, target, position)) putInPlace(host, target, position);
	const kept = new Set([...next.values()].flat().map((spot) => spot.host));
	for (const { host } of [...spots.values()].flat()) if (!kept.has(host)) host.remove();
	observer?.takeRecords();
	if (!changed) return;
	spots = next;
	for (const watcher of watchers) watcher();
}

function createHost(target: Element): HTMLElement {
	const host = document.createElement("div");
	host.setAttribute(HOST, "");
	host.setAttribute("data-plugin-added", "");
	const around = target.parentElement;
	const inline = around !== null && getComputedStyle(target).display.startsWith("inline") && !getComputedStyle(around).display.includes("flex");
	host.className = `${inline ? "inline-flex align-middle" : "flex"} max-w-full min-w-0 shrink-0 empty:hidden`;
	return host;
}

function onChange(records: MutationRecord[]) {
	if (timer !== undefined) return;
	const ours = records.every((record) => record.type === "childList" && [...record.addedNodes, ...record.removedNodes].every(isHost) && record.removedNodes.length === 0);
	if (ours) return;
	const wait = MIN_GAP_MS - (performance.now() - lastPass);
	if (wait <= 0) pass();
	else timer = setTimeout(pass, wait);
}

/** Keeps a small element beside everything each selector finds, for as long as it is there. */
export function setPluginAnchors(next: PluginAnchor[]) {
	anchors = next;
	if (anchors.length > 0 && !observer) {
		observer = new MutationObserver(onChange);
		observer.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["class", "id", "role", "aria-label", "aria-current", "aria-selected", "data-state", "data-plugin-worker", "data-session-id"] });
	} else if (anchors.length === 0) {
		observer?.disconnect();
		observer = undefined;
	}
	pass();
}

export function watchPluginAnchors(watcher: () => void): () => void {
	watchers.add(watcher);
	return () => watchers.delete(watcher);
}

export const pluginAnchorSpots = () => spots;
