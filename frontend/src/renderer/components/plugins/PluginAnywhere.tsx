import { useRouterState } from "@tanstack/react-router";
import { memo, useLayoutEffect, useMemo, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { useRemoteHostWorkspacesQuery, useWorkspaceQuery } from "../../hooks/useWorkspaceQuery";
import { type PluginAnchorSpot, pluginAnchorKey, pluginAnchorSpots, setPluginAnchors, watchPluginAnchors } from "../../lib/plugin-anchors";
import { type PlacedPart, type PluginContext, pluginCovers, usePluginParts, useStableContext, workerContext } from "../../lib/plugin-ui";
import { CLOUD_PROJECT_KIND, STANDALONE_PROJECT_KIND, type WorkspaceSummary } from "../../types/workspace";
import { PluginFloating } from "./PluginFloating";
import { PluginPartView } from "./PluginPlace";
import { PluginPlacePicker } from "./PluginPlacePicker";

/** Plugins' parts next to anything, their floating boxes, and the way to pick a place. */
export function PluginAnywhere() {
	return (
		<>
			<PluginAnchors />
			<PluginFloating />
			<PluginPlacePicker />
		</>
	);
}

function PluginAnchors() {
	const placed = usePluginParts("anywhere");
	useLayoutEffect(() => {
		setPluginAnchors(placed.map((one) => ({ key: pluginAnchorKey(one), selector: one.part.selector ?? "", position: one.part.position ?? "after" })));
	}, [placed]);
	useLayoutEffect(() => () => setPluginAnchors([]), []);
	const spots = useSyncExternalStore(watchPluginAnchors, pluginAnchorSpots);
	return placed.length === 0 ? null : <AnchoredParts placed={placed} spots={spots} />;
}

function AnchoredParts({ placed, spots }: { placed: PlacedPart[]; spots: ReadonlyMap<string, PluginAnchorSpot[]> }) {
	const projects = useWorkspaceQuery().data;
	const pathname = useRouterState({ select: (state) => state.location.pathname });
	const hostId = hostPage(pathname)?.hostId;
	const remote = useRemoteHostWorkspacesQuery(hostId ?? "", { enabled: hostId !== undefined }).data;
	return placed.flatMap((one) =>
		(spots.get(pluginAnchorKey(one)) ?? []).map((spot) => {
			const context = anchorContext(spot, projects ?? [], pathname, remote ?? []);
			return context && createPortal(<AnchoredPart context={context} placed={one} />, spot.host, String(spot.id));
		}),
	);
}

const AnchoredPart = memo(function AnchoredPart({ placed: { plugin, part }, context }: { placed: PlacedPart; context: PluginContext }) {
	const stable = useStableContext(context);
	const covered = useMemo(() => pluginCovers(plugin, stable), [plugin, stable]);
	return covered ? <PluginPartView context={stable} density="inline" name={plugin.name} part={part.id} plugin={plugin.id} /> : null;
}, (before, after) => before.placed === after.placed && JSON.stringify(before.context) === JSON.stringify(after.context));

const pageNames: Record<string, string> = { projects: "board" };

/** A project's or a worker's page on another computer: /host/{hostId}/project/{projectId}/session/{sessionId}. */
function hostPage(pathname: string) {
	const [, area, host, kind, id] = pathname.split("/");
	return area === "host" && host ? { hostId: decodeURIComponent(host), projectId: kind === "project" && id ? decodeURIComponent(id) : undefined } : undefined;
}

function hostContext({ about }: PluginAnchorSpot, { hostId, projectId }: { hostId: string; projectId?: string }, projects: WorkspaceSummary[]): PluginContext | null {
	if (about.workerId === undefined) return projectId === undefined ? null : { projectId, hostId };
	const worker = workerContext(projects.flatMap((project) => project.sessions).find((session) => session.id === about.workerId), hostId);
	if (!worker || about.messageId === undefined) return worker;
	return { ...worker, messageId: about.messageId, messageRole: about.messageRole === "user" ? "user" : "agent" };
}

/** What the element is about; null for something on Cloud, or in the sidebar on another computer. */
function anchorContext(spot: PluginAnchorSpot, projects: WorkspaceSummary[], pathname: string, remote: WorkspaceSummary[]): PluginContext | null {
	const { about } = spot;
	const page = about.sidebar ? undefined : hostPage(pathname);
	if (page) return hostContext(spot, page, remote);
	const local = projects.filter((project) => !project.hostId && project.kind !== CLOUD_PROJECT_KIND);
	if (about.workerId !== undefined) {
		const worker = workerContext(local.flatMap((project) => project.sessions).find((session) => session.id === about.workerId));
		if (!worker || about.messageId === undefined) return worker;
		return { ...worker, messageId: about.messageId, messageRole: about.messageRole === "user" ? "user" : "agent" };
	}
	const [, area = "", id] = pathname.split("/");
	const projectId = about.projectId ?? (area === "projects" && !about.sidebar && id ? decodeURIComponent(id) : undefined);
	if (projectId !== undefined) {
		const project = local.find((candidate) => candidate.id === projectId);
		if (!project) return null;
		if (project.kind !== STANDALONE_PROJECT_KIND) return about.sidebar ? { projectId } : { projectId, page: pageNames[area] ?? area };
	}
	return about.sidebar || !area ? {} : { page: pageNames[area] ?? area };
}
