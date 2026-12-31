import { useNavigate, useRouterState } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { usePluginParts, workerContext } from "../../lib/plugin-ui";
import { CLOUD_PROJECT_KIND, STANDALONE_PROJECT_KIND, type WorkspaceSession, type WorkspaceSummary } from "../../types/workspace";
import { pluginIcon } from "./plugin-icons";
import { PluginPartMenu, PluginPlace } from "./PluginPlace";

type NavRow = { active: boolean; icon: ReactNode; label: string; onClick: () => void; tooltip: string };

/** Plugins' pages and other entries at the end of the sidebar's own ones. */
export function PluginSidebarNav({ rail, renderRow }: {
	/** The collapsed sidebar has room for the pages' icons only. */
	rail: boolean;
	renderRow: (row: NavRow) => ReactNode;
}) {
	const pages = usePluginParts("page");
	const navigate = useNavigate();
	const pathname = useRouterState({ select: (state) => state.location.pathname });
	return (
		<>
			{pages.map(({ plugin, part }) => {
				const Icon = pluginIcon(part.icon);
				const label = part.title ?? plugin.name;
				return (
					<PluginPartMenu key={`${plugin.id}/${part.id}`} name={plugin.name} plugin={plugin.id}>
						<li className="list-none" data-plugin={plugin.id} data-plugin-part={part.id}>
							{renderRow({
								active: pathname === `/plugins/${encodeURIComponent(plugin.id)}/${encodeURIComponent(part.id)}`,
								icon: <Icon aria-hidden="true" />,
								label,
								onClick: () => void navigate({ to: "/plugins/$pluginId/$pageId", params: { pluginId: plugin.id, pageId: part.id } }),
								tooltip: label,
							})}
						</li>
					</PluginPartMenu>
				);
			})}
			{rail ? null : <li className="list-none empty:hidden"><PluginPlace className="px-1" context={{}} density="row" name="sidebar.nav" position="inside-end" /></li>}
		</>
	);
}

export function SidebarWorkerPlugins({ session }: { session: WorkspaceSession }) {
	return <PluginPlace className="pr-2 pb-1 pl-7" context={workerContext(session)} name="sidebar.worker" position="inside-end" />;
}

export function SidebarProjectPlugins({ project }: { project: WorkspaceSummary }) {
	const shown = project.kind !== CLOUD_PROJECT_KIND && project.kind !== STANDALONE_PROJECT_KIND;
	return <PluginPlace className="pr-2 pb-1 pl-7" context={shown ? { projectId: project.id, ...(project.hostId ? { hostId: project.hostId } : {}) } : null} name="sidebar.project" position="inside-end" />;
}
