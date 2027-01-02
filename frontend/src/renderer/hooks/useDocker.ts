import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import type { AgentId } from "../lib/agent-options";
import { aoBridge } from "../lib/bridge";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { LOCAL_HOST } from "../lib/hosts";
import { isWindowsPlatform } from "../lib/platform";

type DockerAgents = components["schemas"]["DockerAgentsResponse"];
export type DockerAgent = DockerAgents["agents"][number] & { agent: AgentId };
type DockerAgentReport = Omit<DockerAgents, "agents" | "pending"> & { agents: DockerAgent[]; pending: AgentId[] };
export type DockerSetup = components["schemas"]["DockerSetup"];
export type DockerTry = components["schemas"]["DockerTry"];
export type DockerRemovable = components["schemas"]["PortsDockerRemovable"];
export type DockerApps = components["schemas"]["PreviewServerStatusResponse"];

/** Containers need a computer that is not on Windows; a paired one says so itself. */
export const dockerModeOffered = (hostId?: string) => Boolean(hostId && hostId !== LOCAL_HOST) || !isWindowsPlatform();

const dockerQueryKey = ["docker"] as const;
const hostKey = (hostId?: string) => [...dockerQueryKey, hostId ?? LOCAL_HOST] as const;

const atProject = (id: string) => ({ params: { path: { id } } });
const atSession = (sessionId: string) => ({ params: { path: { sessionId } } });

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export const dockerApi = (hostId?: string) => {
	const client = () => clientForSessionHost(hostId);
	return {
		status: () => answer(client().GET("/api/v1/docker/status")),
		clean: (what: { images?: boolean; logins?: boolean }) => answer(client().POST("/api/v1/docker/clean", { body: what })),
		agents: async () => (await answer(client().GET("/api/v1/docker/agents"))) as DockerAgentReport,
		sync: (agents?: AgentId[]) => answer(client().POST("/api/v1/docker/agents/sync", { body: agents ? { agents } : {} })),
		signIn: async (agent: AgentId) => (await answer(client().POST("/api/v1/docker/agents/{agent}/sign-in/terminal", { params: { path: { agent } } }))).shellTerminal,
		setup: (projectId: string) => answer(client().GET("/api/v1/projects/{id}/docker-setup", atProject(projectId))),
		tryOut: (projectId: string, setup: DockerSetup) => answer(client().POST("/api/v1/projects/{id}/docker-setup/try", { ...atProject(projectId), body: { setup } })),
		approve: (projectId: string, digest: string) => answer(client().POST("/api/v1/projects/{id}/docker-setup/approve", { ...atProject(projectId), body: { digest } })),
		decline: (projectId: string, digest: string) => answer(client().POST("/api/v1/projects/{id}/docker-setup/decline", { ...atProject(projectId), body: { digest } })),
		write: async (projectId: string, change: string) => (await answer(client().POST("/api/v1/projects/{id}/docker-setup/write", { ...atProject(projectId), body: change ? { change } : {} }))).session,
		useWorktree: (sessionId: string) => answer(client().POST("/api/v1/sessions/{sessionId}/docker-worktree", atSession(sessionId))),
		apps: (sessionId: string) => answer(client().GET("/api/v1/sessions/{sessionId}/preview/server", atSession(sessionId))),
		startApps: (sessionId: string) => answer(client().POST("/api/v1/sessions/{sessionId}/preview/server", { ...atSession(sessionId), body: {} })),
		shownApp: (sessionId: string) => answer(client().GET("/api/v1/sessions/{sessionId}/preview/server", { params: { path: { sessionId }, query: { viewing: true } } })),
		keepShown: (sessionId: string, sessions: string[]) => answer(client().POST("/api/v1/sessions/{sessionId}/shown-apps", { ...atSession(sessionId), body: { sessions, keepAsIs: true } })),
		stopApps: (sessionId: string) => answer(client().DELETE("/api/v1/sessions/{sessionId}/preview/server", atSession(sessionId))),
	};
};

export function useDockerStatus(hostId?: string) {
	return useQuery({ queryKey: [...hostKey(hostId), "status"], queryFn: () => dockerApi(hostId).status(), refetchInterval: 15_000 });
}

export function useDockerAgents({ hostId, enabled = true, watch = false }: { hostId?: string; enabled?: boolean; watch?: boolean } = {}) {
	return useQuery({
		queryKey: [...hostKey(hostId), "agents"],
		queryFn: () => dockerApi(hostId).agents(),
		enabled: enabled && dockerModeOffered(hostId),
		refetchInterval: (query) => (query.state.data?.running || watch ? 2_000 : false),
	});
}

export function useDockerSetup(projectId: string, hostId?: string) {
	return useQuery({
		queryKey: [...hostKey(hostId), "setup", projectId],
		queryFn: () => dockerApi(hostId).setup(projectId),
		refetchInterval: (query) => (query.state.data?.try?.state === "running" ? 2_000 : 5_000),
	});
}

export function useDockerApps(sessionId: string, enabled: boolean, hostId?: string) {
	return useQuery({
		queryKey: [...hostKey(hostId), "apps", sessionId],
		queryFn: () => dockerApi(hostId).apps(sessionId),
		enabled,
		refetchInterval: (query) => (query.state.data?.state === "starting" ? 2_000 : 10_000),
	});
}

/** An app the user looks at: reading it keeps its idle container on. */
export function useShownApp(sessionId: string, enabled: boolean, hostId?: string) {
	return useQuery({
		queryKey: [...hostKey(hostId), "shown", sessionId],
		queryFn: () => dockerApi(hostId).shownApp(sessionId),
		enabled,
		refetchInterval: (query) => (query.state.data?.state === "ready" ? 10_000 : 2_000),
	});
}

/** Opens a worker's app in the user's own browser; a paired computer's ports are brought to this one first. */
export function openAppInBrowser(url: string, ports: number[], hostId?: string): Promise<void> {
	return hostId && hostId !== LOCAL_HOST ? aoBridge.app.openHostApp({ hostId, url, ports }) : aoBridge.app.openExternal(url);
}

export function useRefreshDocker() {
	const queryClient = useQueryClient();
	return () => queryClient.invalidateQueries({ queryKey: dockerQueryKey });
}

/** Whether an agent is known not to work in a container now. */
export function dockerAgentBlocked(agent: DockerAgent | undefined): boolean {
	return agent?.state === "needs_sign_in" || agent?.state === "failed" || agent?.state === "not_possible";
}

export function dockerSize(bytes: number): string {
	return bytes >= 1024 ** 3 ? `${(bytes / 1024 ** 3).toFixed(1)} GB` : `${Math.round(bytes / 1024 ** 2)} MB`;
}
