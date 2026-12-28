import { useSyncExternalStore } from "react";
import type { PluginPlaceName, PluginPlacePosition } from "./plugin-ui";

/** "pick": a click copies the place. "pause": the app works as usual and the bar stays. */
export type PluginPicking = "off" | "pick" | "pause";

export const PLUGIN_PICK_PLACE = "data-plugin-pick-place";

let picking: PluginPicking = "off";
const watchers = new Set<() => void>();

export function setPluginPicking(next: PluginPicking) {
	picking = next;
	for (const watcher of watchers) watcher();
}

function watch(watcher: () => void) {
	watchers.add(watcher);
	return () => watchers.delete(watcher);
}

export const usePluginPicking = () => useSyncExternalStore(watch, () => picking);

export const pluginPlaceCode = (name: PluginPlaceName, position: PluginPlacePosition) => `near: ${JSON.stringify(name)}, position: ${JSON.stringify(position)}`;

export const pluginElementCode = (target: Element) => `nearElement: ${quoted(pluginSelectorFor(target))}, position: "after"`;

const quoted = (selector: string) => (selector.includes("'") ? JSON.stringify(selector) : `'${selector}'`);

const NAMED = ["data-testid", "data-telemetry-id"];
const MARKS = ["data-session-row", "data-chat-message-id"];
const HAS_AN_ID = /\d{2}|[0-9a-f]{8}|[^\w.:-]/i;
const OURS = ":not([data-plugin-added])";

function strongName(element: Element): string | undefined {
	for (const name of NAMED) {
		const value = element.getAttribute(name);
		if (value && !HAS_AN_ID.test(value)) return `[${name}="${value}"]`;
	}
	const mark = MARKS.find((name) => element.hasAttribute(name));
	return mark && `[${mark}]`;
}

function anyName(element: Element): string {
	const strong = strongName(element);
	if (strong) return strong;
	for (const name of ["data-slot", "role"]) {
		const value = element.getAttribute(name);
		if (value && !HAS_AN_ID.test(value)) return `[${name}="${value}"]`;
	}
	return element.localName;
}

/** A selector from what stays the same between runs: never ids of things, and never words, which are translated. */
export function pluginSelectorFor(target: Element): string {
	const strong = strongName(target);
	if (strong) return strong;
	let around = target.parentElement;
	while (around && around !== document.body && !strongName(around)) around = around.parentElement;
	const scope = around && around !== document.body ? strongName(around)! : "body";
	const name = anyName(target);
	if (around && around.querySelectorAll(name).length === 1) return `${scope} ${name}`;
	const steps: string[] = [];
	for (let element: Element | null = target; element && element !== around; element = element.parentElement) {
		const step = anyName(element);
		const siblings = [...(element.parentElement?.children ?? [])].filter((sibling) => sibling.matches(OURS));
		const alike = siblings.filter((sibling) => sibling.matches(step)).length > 1;
		steps.unshift(alike ? `${step}:nth-child(${siblings.indexOf(element) + 1} of ${OURS})` : step);
	}
	return [scope, ...steps].join(" > ");
}
