import { useCallback, useMemo, useSyncExternalStore } from "react";
import type { components } from "../../api/schema";
import type { PluginNode } from "../types/plugin-ui";
import type { WorkspaceSession } from "../types/workspace";
import { apiErrorException } from "./api-error-exception";
import { getApiBaseUrl } from "./api-client";
import { baseUrlForHost, clientForSessionHost } from "./host-clients";
import { pluginsHeld, syncPluginScreens } from "./plugin-screens";

/** A running plugin. On another computer its id also names that computer (pluginKey). */
export type PluginUi = components["schemas"]["PluginUI"] & { hostId?: string };
export type PluginPart = components["schemas"]["PluginUIPart"];
/** What a part is about. hostId says on which computer and stays in the app. */
export type PluginContext = components["schemas"]["PluginUIContext"] & { hostId?: string };
export type PluginPlaceName = NonNullable<PluginPart["near"]>;
export type PluginPlacePosition = NonNullable<PluginPart["position"]>;
export type PlacedPart = { plugin: PluginUi; part: PluginPart };
export type PluginDrawing = { node?: PluginNode; error?: string; drawn: boolean };

type Entry = {
	plugin: string;
	part: string;
	context: PluginContext;
	watchers: Set<() => void>;
	drawing: PluginDrawing;
	stale: boolean;
	asked: number;
};

const NOTHING: PlacedPart[] = [];
const NOT_DRAWN: PluginDrawing = { drawn: false };
const MAX_KEPT = 2000;
const MAX_BATCH = 200;

let plugins: PluginUi[] = [];
let groups = new Map<string, PlacedPart[]>();
const listWatchers = new Set<() => void>();
const entries = new Map<string, Entry>();
const waiting = new Set<Entry>();
let drawScheduled = false;
const loads = new Map<string | undefined, number>();

export const pluginKey = (id: string, hostId?: string) => (hostId ? `${id}@${hostId}` : id);

export function pluginAt(key: string): { id: string; hostId?: string } {
	const at = key.indexOf("@");
	return at < 0 ? { id: key } : { id: key.slice(0, at), hostId: key.slice(at + 1) };
}

export function pluginPageUrl(key: string, page: string): string {
	const { id, hostId } = pluginAt(key);
	const base = hostId ? (baseUrlForHost(hostId) ?? "") : getApiBaseUrl();
	return `${base}/api/v1/plugins/${encodeURIComponent(id)}/ui/pages/${encodeURIComponent(page)}`;
}

const sent = ({ hostId: _hostId, ...context }: PluginContext) => context;

function groupOf(part: PluginPart): string {
	return part.kind === "place" ? `${part.near}:${part.position}` : part.kind;
}

function setPlugins(next: PluginUi[]) {
	if (JSON.stringify(next) === JSON.stringify(plugins)) return;
	const running = new Set(next.map((plugin) => plugin.id));
	for (const [key, entry] of entries) {
		if (!running.has(entry.plugin)) entries.delete(key);
	}
	plugins = next;
	groups = new Map();
	for (const plugin of next) {
		for (const part of plugin.parts) {
			const group = groupOf(part);
			groups.set(group, [...(groups.get(group) ?? []), { plugin, part }]);
		}
	}
	for (const watcher of listWatchers) watcher();
	syncPluginScreens(next);
}

const onOtherHosts = (hostId?: string) => plugins.filter((plugin) => plugin.hostId !== hostId);

/** Reads what every plugin running on one computer adds, and draws its parts on the screen again. */
export async function loadPluginUi(hostId?: string): Promise<void> {
	const load = (loads.get(hostId) ?? 0) + 1;
	loads.set(hostId, load);
	if (await pluginsHeld()) return setPlugins([]);
	const read = async () => clientForSessionHost(hostId).GET("/api/v1/plugins/ui");
	const { data, error } = await read().catch((failure: unknown) => ({ data: undefined, error: failure }));
	if (load !== loads.get(hostId)) return;
	if (error || !data?.plugins) return;
	const loaded = data.plugins.map((plugin) => (hostId ? { ...plugin, id: pluginKey(plugin.id, hostId), hostId } : plugin));
	setPlugins(hostId ? [...onOtherHosts(hostId), ...loaded] : [...loaded, ...onOtherHosts()]);
	for (const plugin of loaded) redrawPlugin(plugin.id);
}

/** Draws a plugin's parts again; every plugin's and every part's when left out. */
export function redrawPlugin(plugin?: string, parts: string[] = []) {
	for (const entry of entries.values()) {
		if (plugin !== undefined && entry.plugin !== plugin) continue;
		if (parts.length > 0 && !parts.includes(entry.part)) continue;
		entry.stale = true;
		if (entry.watchers.size > 0) ask(entry);
	}
}

export function clearPluginUi(hostId?: string) {
	loads.set(hostId, (loads.get(hostId) ?? 0) + 1);
	setPlugins(onOtherHosts(hostId));
}

function ask(entry: Entry) {
	entry.stale = false;
	entry.asked += 1;
	waiting.add(entry);
	if (drawScheduled) return;
	drawScheduled = true;
	queueMicrotask(() => {
		drawScheduled = false;
		const byPlugin = new Map<string, Entry[]>();
		for (const one of waiting) byPlugin.set(one.plugin, [...(byPlugin.get(one.plugin) ?? []), one]);
		waiting.clear();
		for (const [plugin, wanted] of byPlugin) {
			for (let at = 0; at < wanted.length; at += MAX_BATCH) void draw(plugin, wanted.slice(at, at + MAX_BATCH));
		}
	});
}

async function draw(plugin: string, wanted: Entry[]) {
	const asked = wanted.map((entry) => entry.asked);
	const { id, hostId } = pluginAt(plugin);
	const render = async () => clientForSessionHost(hostId).POST("/api/v1/plugins/{pluginId}/ui/render", {
		params: { path: { pluginId: id } },
		body: { requests: wanted.map(({ part, context }) => ({ part, context: sent(context) })) },
	});
	const { data, error } = await render().catch((failure: unknown) => ({ data: undefined, error: failure }));
	wanted.forEach((entry, index) => {
		if (entry.asked !== asked[index]) return;
		const result = data?.results[index];
		if (!result) {
			// The plugin stopped or reloaded: the change event for that decides what is shown next.
			entry.stale = true;
			if (!error || entry.drawing.drawn) return;
		}
		const next: PluginDrawing = result ? { node: (result.node ?? undefined) as PluginNode | undefined, error: result.error, drawn: true } : NOT_DRAWN;
		if (JSON.stringify(next) === JSON.stringify(entry.drawing)) return;
		entry.drawing = next;
		for (const watcher of entry.watchers) watcher();
	});
}

function watchPart(plugin: string, part: string, context: PluginContext, watcher: () => void) {
	const key = entryKey(plugin, part, context);
	let entry = entries.get(key);
	if (!entry) {
		entry = { plugin, part, context, watchers: new Set(), drawing: NOT_DRAWN, stale: true, asked: 0 };
		if (entries.size >= MAX_KEPT) {
			for (const [oldKey, old] of entries) {
				if (old.watchers.size > 0) continue;
				entries.delete(oldKey);
				if (entries.size < MAX_KEPT) break;
			}
		}
	} else {
		entries.delete(key);
	}
	entries.set(key, entry);
	const watched = entry;
	watched.watchers.add(watcher);
	if (watched.stale) ask(watched);
	return () => watched.watchers.delete(watcher);
}

function entryKey(plugin: string, part: string, context: PluginContext) {
	return JSON.stringify([plugin, part, context]);
}

function subscribeList(watcher: () => void) {
	listWatchers.add(watcher);
	return () => listWatchers.delete(watcher);
}

/** Whether a plugin adds to something: a place about no project takes every computer's plugins. */
export function pluginCovers(plugin: PluginUi, { projectId, hostId }: PluginContext) {
	return projectId === undefined || (plugin.hostId === hostId && (plugin.allProjects || plugin.projectIds.includes(projectId)));
}

function useGroup(group: string, { projectId, hostId }: PluginContext = {}): PlacedPart[] {
	const placed = useSyncExternalStore(subscribeList, () => groups.get(group) ?? NOTHING);
	return useMemo(() => {
		const covered = ({ plugin }: PlacedPart) => pluginCovers(plugin, { projectId, hostId });
		return placed.every(covered) ? placed : placed.filter(covered);
	}, [placed, projectId, hostId]);
}

export function usePlacedParts(name: PluginPlaceName, position: PluginPlacePosition, context?: PluginContext) {
	return useGroup(`${name}:${position}`, context);
}

export function usePluginParts(kind: "page" | "panel" | "settings" | "anywhere" | "floating", context?: PluginContext) {
	return useGroup(kind, context);
}

/** The same object for the same values, so a caller can build its context inline. */
export function useStableContext(context: PluginContext): PluginContext {
	const key = JSON.stringify(context);
	return useMemo(() => JSON.parse(key) as PluginContext, [key]);
}

export function usePluginDrawing(plugin: string, part: string, context: PluginContext): PluginDrawing {
	const subscribe = useCallback((watcher: () => void) => watchPart(plugin, part, context, watcher), [plugin, part, context]);
	const key = useMemo(() => entryKey(plugin, part, context), [plugin, part, context]);
	return useSyncExternalStore(subscribe, () => entries.get(key)?.drawing ?? NOT_DRAWN);
}

export async function actOnPlugin(plugin: string, part: string, context: PluginContext, call: number, value?: unknown): Promise<void> {
	const { id, hostId } = pluginAt(plugin);
	const { error } = await clientForSessionHost(hostId).POST("/api/v1/plugins/{pluginId}/ui/act", {
		params: { path: { pluginId: id } },
		body: { part, context: sent(context), call, ...(value === undefined ? {} : { value }) },
	});
	if (error) throw apiErrorException(error);
}

export async function turnPluginOff(plugin: string): Promise<void> {
	const { id, hostId } = pluginAt(plugin);
	const { error } = await clientForSessionHost(hostId).POST("/api/v1/plugins/{pluginId}/off", { params: { path: { pluginId: id } } });
	if (error) throw apiErrorException(error);
}

/** What a part beside a worker knows. Plugins stay out of workers on Cloud. */
export function workerContext(session: WorkspaceSession | undefined, hostId = session?.hostId): PluginContext | null {
	if (!session || session.cloud || session.provisionState === "provisioning") return null;
	return { projectId: session.workspaceId, workerId: session.id, workerName: session.title, ...(hostId ? { hostId } : {}) };
}
