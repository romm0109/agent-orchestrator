import { useRouterState } from "@tanstack/react-router";
import { memo, useLayoutEffect, useMemo, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { useWorkspaceQuery } from "../../hooks/useWorkspaceQuery";
import { type PluginAnchorSpot, pluginAnchorKey, pluginAnchorSpots, setPluginAnchors, watchPluginAnchors } from "../../lib/plugin-anchors";
import { type PlacedPart, type PluginContext, usePluginParts, useStableContext, workerContext } from "../../lib/plugin-ui";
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
	return placed.flatMap((one) =>
		(spots.get(pluginAnchorKey(one)) ?? []).map((spot) => {
			const context = anchorContext(spot, projects ?? [], pathname);
			return context && createPortal(<AnchoredPart context={context} placed={one} />, spot.host, String(spot.id));
		}),
	);
}

const AnchoredPart = memo(function AnchoredPart({ placed: { plugin, part }, context }: { placed: PlacedPart; context: PluginContext }) {
	const stable = useStableContext(context);
	const covered = useMemo(() => stable.projectId === undefined || plugin.allProjects || plugin.projectIds.includes(stable.projectId), [plugin, stable]);
	return covered ? <PluginPartView context={stable} density="inline" name={plugin.name} part={part.id} plugin={plugin.id} /> : null;
}, (before, after) => before.placed === after.placed && JSON.stringify(before.context) === JSON.stringify(after.context));

const pageNames: Record<string, string> = { projects: "board" };

/** What the element is about; null for something on Cloud or on another computer. */
function anchorContext({ about }: PluginAnchorSpot, projects: WorkspaceSummary[], pathname: string): PluginContext | null {
	const local = projects.filter((project) => !project.hostId && project.kind !== CLOUD_PROJECT_KIND);
	if (about.workerId !== undefined) {
		const worker = workerContext(local.flatMap((project) => project.sessions).find((session) => session.id === about.workerId));
		if (!worker || about.messageId === undefined) return worker;
		return { ...worker, messageId: about.messageId, messageRole: about.messageRole === "user" ? "user" : "agent" };
	}
	const [, area = "", id] = pathname.split("/");
	if (area === "host" && !about.sidebar) return null;
	const projectId = about.projectId ?? (area === "projects" && !about.sidebar && id ? decodeURIComponent(id) : undefined);
	if (projectId !== undefined) {
		const project = local.find((candidate) => candidate.id === projectId);
		if (!project) return null;
		if (project.kind !== STANDALONE_PROJECT_KIND) return about.sidebar ? { projectId } : { projectId, page: pageNames[area] ?? area };
	}
	return about.sidebar || !area ? {} : { page: pageNames[area] ?? area };
}
