import * as React from "react";
import { clientForSessionHost, labelForHost } from "../../lib/host-clients";
import { queryClient } from "../../lib/query-client";
import { agentLabel } from "../../lib/agent-options";
import { apiErrorException } from "../../lib/api-error-exception";
import { publishCreatedSession, refreshAfterCreate } from "../../lib/created-session";
import { sessionNavigateTarget } from "../../lib/navigate-to-session";
import { AoError } from "../../../../../packages/shared/telemetry/ao-error";
import { coversScreen, type ScreenHooks } from "../../lib/plugin-screens";
import type { PluginUi } from "../../lib/plugin-ui";
import { cn } from "../../lib/utils";
import { useAgentReadinessQuery } from "../../hooks/useAgentReadinessQuery";
import { agentModelsQueryOptions } from "../../hooks/useAgentModelsQuery";
import { useConnectedHosts } from "../../hooks/useHostConnection";
import { useRemoteHostWorkspacesQuery, useWorkspaceQuery } from "../../hooks/useWorkspaceQuery";
import { isArchivedSession } from "../../lib/standalone-archive";
import { CLOUD_PROJECT_KIND, STANDALONE_PROJECT_KIND, toKanbanColumn, workerSessions, type WorkspaceSession, type WorkspaceSummary } from "../../types/workspace";
import { useQuery } from "@tanstack/react-query";
import type { components } from "../../../api/schema";
import { ChatMarkdown } from "../chat/ChatMarkdown";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogTitle } from "../ui/dialog";
import { Input } from "../ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "../ui/select";
import { Textarea } from "../ui/textarea";
import { pluginIcon } from "./plugin-icons";

type Scope = { projectId?: string; hostId?: string };
type StartWorker = {
	projectId: string;
	hostId?: string;
	prompt: string;
	agent?: string;
	model?: string;
	effort?: string;
	branch?: string;
	baseBranch?: string;
	place?: "docker" | "worktree";
};
type Agent = components["schemas"]["DelegateTaskRequest"]["agent"];
type Navigate = (target: ReturnType<typeof sessionNavigateTarget>) => void;

const NOTHING: WorkspaceSummary[] = [];
const NOT_CHOSEN = "\u0000";

let clicks = 0;
let usedClicks = 0;
let navigate: Navigate | undefined;

/** Counts a real click or key press in a plugin's part. Each lets its code start one worker. */
export const countPluginClick = (event: React.SyntheticEvent) => {
	if (event.nativeEvent.isTrusted) clicks += 1;
};

export const setPluginNavigate = (next: Navigate) => {
	navigate = next;
};

function useProjectList(plugin: PluginUi, hostId?: string): WorkspaceSummary[] {
	const local = useWorkspaceQuery({ enabled: !hostId, includeCloud: false }).data;
	const remote = useRemoteHostWorkspacesQuery(hostId ?? "").data;
	const all = (hostId ? remote : local) ?? NOTHING;
	return React.useMemo(
		() => all.filter((project) => project.kind !== CLOUD_PROJECT_KIND && (hostId || !project.hostId) && coversScreen(plugin, { projectId: project.id, ...(hostId ? { hostId } : {}) })),
		[all, hostId, plugin],
	);
}

function toWorker(session: WorkspaceSession, hostId?: string) {
	return {
		workerId: session.id,
		workerName: session.title,
		projectId: session.workspaceId,
		hostId,
		agent: session.provider,
		agentName: agentLabel(session.provider),
		status: session.status,
		step: session.displayStatus ?? session.status,
		column: toKanbanColumn(session.kanbanColumn, session.status),
		starting: session.provisionState === "provisioning",
		failed: session.provisionState === "failed" ? (session.provisionError ?? "") : undefined,
		queuePosition: session.workerQueue?.position,
		lastText: session.latestMessage,
		branch: session.branchNaming ? undefined : session.branch,
		commits: session.branchState?.commits,
		prs: session.prs.map(({ url, number, state, ci }) => ({ url, number, state, ci })),
		createdAt: session.createdAt,
		updatedAt: session.updatedAt,
	};
}

async function startWorker(plugin: PluginUi, input: StartWorker): Promise<{ workerId: string }> {
	if (!plugin.screen?.startsWorkers) throw new AoError("PLUGIN_USE_NOT_LISTED", "\"startWorker\" is not in uses.actions in plugin.json");
	if (!coversScreen(plugin, input)) throw new AoError("PLUGIN_NOT_ON_FOR_PROJECT", "This plugin is not on for that project");
	if (clicks === usedClicks) throw new AoError("PLUGIN_NEEDS_CLICK", "Screen code can start one worker for each click");
	usedClicks = clicks;
	const { hostId, prompt, agent, place, ...rest } = input;
	const { data, error } = await clientForSessionHost(hostId).POST("/api/v1/orchestrators/delegate", {
		body: {
			clientRequestId: crypto.randomUUID(),
			projectId: rest.projectId,
			brief: prompt,
			...(agent ? { agent: agent as Agent } : {}),
			...(rest.model ? { model: rest.model } : {}),
			...(rest.effort ? { effort: rest.effort } : {}),
			...(rest.branch ? { branch: rest.branch } : {}),
			...(rest.baseBranch ? { baseBranch: rest.baseBranch } : {}),
			...(place ? { [place]: true } : {}),
		},
	});
	if (error) throw apiErrorException(error);
	await publishCreatedSession(queryClient, data.workerId, hostId, data.session);
	void refreshAfterCreate(queryClient, data.workerId, hostId);
	return { workerId: data.workerId };
}

function PluginSelect({ value, onChange, options, placeholder, label, className }: {
	value?: string;
	onChange: (value: string) => void;
	options: { value: string; label: string }[];
	placeholder?: string;
	label: string;
	className?: string;
}) {
	return (
		<Select onValueChange={(next) => onChange(next === NOT_CHOSEN ? "" : next)} value={value || NOT_CHOSEN}>
			<SelectTrigger aria-label={label} className={cn("w-full", className)}><SelectValue placeholder={placeholder} /></SelectTrigger>
			<SelectContent>
				{placeholder ? <SelectItem value={NOT_CHOSEN}>{placeholder}</SelectItem> : null}
				{options.map((option) => <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>)}
			</SelectContent>
		</Select>
	);
}

function PluginDialog({ open, onClose, title, children }: { open: boolean; onClose: () => void; title: string; children: React.ReactNode }) {
	return (
		<Dialog onOpenChange={(next) => !next && onClose()} open={open}>
			<DialogContent aria-describedby={undefined}>
				<DialogTitle>{title}</DialogTitle>
				{children}
			</DialogContent>
		</Dialog>
	);
}

function PluginIcon({ name, className }: { name: string; className?: string }) {
	const Icon = pluginIcon(name);
	return <Icon aria-hidden="true" className={cn("size-icon-sm shrink-0", className)} />;
}

const ui = { Button, Badge, Input, Textarea, Select: PluginSelect, Dialog: PluginDialog, Icon: PluginIcon, Markdown: ChatMarkdown };

/** Everything screen code gets. ao-plugin.d.ts describes it for authors as `ScreenAo`. */
export function makePluginScreenApi(plugin: PluginUi, hooks: ScreenHooks) {
	return Object.freeze({
		plugin: { id: plugin.id, name: plugin.name },
		React,
		h: React.createElement,
		ui,
		...hooks,
		useComputers: () => {
			const hosts = useConnectedHosts();
			return React.useMemo(() => hosts.map((hostId) => ({ hostId, name: labelForHost(hostId) ?? hostId })), [hosts]);
		},
		useProjects: (hostId?: string) => {
			const projects = useProjectList(plugin, hostId);
			return React.useMemo(() => projects.filter((project) => project.kind !== STANDALONE_PROJECT_KIND).map(({ id, name }) => ({ projectId: id, name, hostId })), [hostId, projects]);
		},
		useWorkers: ({ projectId, hostId }: Scope = {}) => {
			const projects = useProjectList(plugin, hostId);
			return React.useMemo(
				() => projects.filter((project) => projectId === undefined || project.id === projectId)
					.flatMap((project) => workerSessions(project.sessions).filter((session) => !isArchivedSession(session)).map((session) => toWorker(session, hostId))),
				[hostId, projectId, projects],
			);
		},
		useAgents: (hostId?: string) => {
			const agents = useAgentReadinessQuery(true, hostId).data?.agents;
			return React.useMemo(() => (agents ?? []).filter((agent) => agent.installation.state === "installed").map((agent) => ({ agent: agent.id, name: agentLabel(agent.id) })), [agents]);
		},
		useModels: (agent: string, hostId?: string) => {
			const models = useQuery({ ...agentModelsQueryOptions(agent, "", hostId), enabled: agent !== "" }).data?.models;
			return React.useMemo(() => (agent ? (models ?? []) : []).map(({ id, label, efforts }) => ({ model: id, name: label, efforts: efforts ?? [] })), [agent, models]);
		},
		startWorker: (input: StartWorker) => startWorker(plugin, input),
		openWorker: ({ workerId, projectId, hostId }: { workerId: string; projectId: string; hostId?: string }) => navigate?.(sessionNavigateTarget(projectId, workerId, hostId)),
	});
}
