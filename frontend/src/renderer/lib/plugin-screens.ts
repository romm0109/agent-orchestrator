import { type ComponentType, type ReactNode, useSyncExternalStore } from "react";
import { AoError } from "../../../../packages/shared/telemetry/ao-error";
import type { PluginHold } from "../../shared/plugin-guard";
import { PLUGIN_SCREEN_PATH } from "../../shared/plugin-guard";
import type { PluginContext, PluginUi } from "./plugin-ui";
import { getApiBaseUrl } from "./api-client";
import { aoBridge } from "./bridge";

/** What each replaceable part gets. `original` is PullCrew's own, ready to draw. */
export type PluginReplaceProps = {
	"board": { projectId?: string; hostId?: string };
	"chat.message": { message: { id: string; role: "user" | "agent"; text: string; createdAt: string; streaming: boolean }; workerId: string; projectId: string; hostId?: string; original: ReactNode };
};
export type PluginReplaceName = keyof PluginReplaceProps;
export type PluginScreenName = Exclude<PluginReplaceName, "chat.message">;
export type PluginReplacement<Name extends PluginReplaceName = PluginReplaceName> = { plugin: PluginUi; Component: ComponentType<PluginReplaceProps[Name]> };
export type PluginScreenProblem = { id: string; name: string; message: string };

type Setup = (ao: unknown) => unknown;
type Screen = {
	key: string;
	plugin: PluginUi;
	parts: Map<PluginReplaceName, ComponentType<never>>;
	failed: Set<PluginReplaceName>;
	problem?: string;
	style?: HTMLStyleElement;
	stop?: () => void;
};
export type ScreenHooks = {
	replace: (name: PluginReplaceName, component: ComponentType<never>) => void;
	style: (css: string) => void;
};

const screens = new Map<string, Screen>();
const watchers = new Set<() => void>();
let hold: PluginHold | null = null;
let readHold: Promise<void> | undefined;
let inside: string | undefined;
let makeApi: ((plugin: PluginUi, hooks: ScreenHooks) => unknown) | undefined;
let wanted: PluginUi[] = [];
let builtIn: ReadonlySet<PluginReplaceName> = new Set();

const changed = () => {
	for (const watcher of watchers) watcher();
};

const subscribe = (watcher: () => void) => {
	watchers.add(watcher);
	return () => watchers.delete(watcher);
};

/** Whether plugins are held back after one broke the app, or by the shortcut. Read once per window. */
export async function pluginsHeld(): Promise<boolean> {
	readHold ??= aoBridge.pluginGuard.hold().then((next) => {
		hold = next;
		changed();
	}, () => undefined);
	await readHold;
	return hold !== null;
}

export const usePluginHold = () => useSyncExternalStore(subscribe, () => hold);

export async function releasePluginHold(): Promise<void> {
	await aoBridge.pluginGuard.release();
	hold = null;
	changed();
}

/** Tells the main process whose code is about to run, so a freeze can be blamed on it. */
export function enterPluginScreen(plugin: PluginUi) {
	if (inside === plugin.id) return;
	inside = plugin.id;
	aoBridge.pluginGuard.enter(plugin.id, plugin.name);
}

const messageOf = (error: unknown) => (error instanceof Error ? error.message : String(error));

function fail(screen: Screen, error: unknown) {
	console.error(`Plugin ${screen.plugin.id}:`, error);
	screen.problem = messageOf(error);
	changed();
}

function unload(screen: Screen) {
	screens.delete(screen.plugin.id);
	screen.style?.remove();
	try {
		screen.stop?.();
	} catch (error) {
		console.error(`Plugin ${screen.plugin.id}:`, error);
	}
}

function screenUrl(plugin: PluginUi, screen: NonNullable<PluginUi["screen"]>) {
	const path = `${encodeURIComponent(plugin.id)}/screen/${screen.hash}/${screen.file.split("/").map(encodeURIComponent).join("/")}`;
	return location.protocol === "app:" ? `${location.origin}${PLUGIN_SCREEN_PATH}${path}` : `${getApiBaseUrl()}/api/v1/plugins/${path}`;
}

async function load(screen: Screen, view: NonNullable<PluginUi["screen"]>) {
	const needs = (name: string) => {
		if (!view.uses.includes(name)) throw new AoError("PLUGIN_USE_NOT_LISTED", `"${name}" is not in uses.ui in plugin.json`);
	};
	try {
		enterPluginScreen(screen.plugin);
		const module = (await import(/* @vite-ignore */ screenUrl(screen.plugin, view))) as { default?: Setup };
		if (screens.get(screen.plugin.id) !== screen || !makeApi) return;
		if (typeof module.default !== "function") throw new AoError("PLUGIN_SCREEN_INVALID", `${view.file} has no default export that is a function`);
		const stop = module.default(makeApi(screen.plugin, {
			replace: (name, component) => {
				needs(`replace.${name}`);
				screen.parts.set(name, component);
				changed();
			},
			style: (css) => {
				needs("look");
				const element = screen.style ?? document.head.appendChild(document.createElement("style"));
				element.dataset.pluginStyle = screen.plugin.id;
				element.textContent = css;
				screen.style = element;
			},
		}));
		if (typeof stop === "function") screen.stop = stop as () => void;
		changed();
	} catch (error) {
		if (screens.get(screen.plugin.id) === screen) fail(screen, error);
	}
}

/** Loads, replaces and removes screen code so it matches the plugins that run on this computer. */
export function syncPluginScreens(plugins: PluginUi[]) {
	wanted = plugins;
	if (!makeApi) return;
	const local = plugins.filter((plugin) => plugin.screen && !plugin.hostId);
	const keep = new Map(local.map((plugin) => [plugin.id, `${plugin.screen?.hash}`]));
	for (const screen of [...screens.values()]) {
		if (keep.get(screen.plugin.id) !== screen.key) unload(screen);
	}
	for (const plugin of local) {
		const running = screens.get(plugin.id);
		if (running) {
			running.plugin = plugin;
			continue;
		}
		const screen: Screen = { key: `${plugin.screen?.hash}`, plugin, parts: new Map(), failed: new Set() };
		screens.set(plugin.id, screen);
		if (plugin.screen) void load(screen, plugin.screen);
	}
	changed();
}

/** Screen code loads only once the shell can give it what it works with. */
export function startPluginScreens(api: NonNullable<typeof makeApi>) {
	makeApi = api;
	syncPluginScreens(wanted);
}

export function failPluginScreen(plugin: PluginUi, name: PluginReplaceName, error: unknown) {
	const screen = screens.get(plugin.id);
	if (!screen) return;
	screen.failed.add(name);
	cache.clear();
	fail(screen, error);
}

const cache = new Map<string, { Component: unknown; plugin: PluginUi; value: PluginReplacement }>();

function replacementOf(name: PluginReplaceName, context: PluginContext | null): PluginReplacement | undefined {
	if (!context || hold || builtIn.has(name)) return undefined;
	for (const screen of screens.values()) {
		const Component = screen.parts.get(name);
		const { plugin } = screen;
		if (!Component || screen.failed.has(name) || !coversScreen(plugin, context)) continue;
		const key = `${plugin.id}/${name}`;
		const known = cache.get(key);
		if (known?.Component === Component && known.plugin === plugin) return known.value;
		const value = { plugin, Component: Component as ComponentType<PluginReplaceProps[PluginReplaceName]> };
		cache.set(key, { Component, plugin, value });
		return value;
	}
	return undefined;
}

/** A plugin that is on for all projects also draws the screens of projects on other computers. */
export function coversScreen(plugin: PluginUi, { projectId, hostId }: PluginContext) {
	return plugin.allProjects || (projectId !== undefined && !hostId && plugin.projectIds.includes(projectId));
}

export function usePluginReplacement<Name extends PluginReplaceName>(name: Name, context: PluginContext | null) {
	return useSyncExternalStore(subscribe, () => replacementOf(name, context)) as PluginReplacement<Name> | undefined;
}

/** Shows PullCrew's own part again until the window reloads, or the plugin's part. */
export function showBuiltIn(name: PluginReplaceName, on: boolean) {
	const next = new Set(builtIn);
	if (on) next.add(name);
	else next.delete(name);
	builtIn = next;
	changed();
}

export const useShowsBuiltIn = (name: PluginReplaceName) => useSyncExternalStore(subscribe, () => builtIn.has(name));

let problems: PluginScreenProblem[] = [];

function readProblems() {
	const next = [...screens.values()].flatMap(({ plugin, problem }) => (problem === undefined ? [] : [{ id: plugin.id, name: plugin.name, message: problem }]));
	if (JSON.stringify(next) !== JSON.stringify(problems)) problems = next;
	return problems;
}

export const usePluginScreenProblems = () => useSyncExternalStore(subscribe, readProblems);
