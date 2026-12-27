import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import type { AgentId } from "../lib/agent-options";
import { apiClient } from "../lib/api-client";
import { apiErrorException } from "../lib/api-error-exception";
import { isWindowsPlatform } from "../lib/platform";

type DockerAgents = components["schemas"]["DockerAgentsResponse"];
export type DockerAgent = DockerAgents["agents"][number] & { agent: AgentId };
type DockerAgentReport = Omit<DockerAgents, "agents" | "pending"> & { agents: DockerAgent[]; pending: AgentId[] };
export type DockerSetup = components["schemas"]["DockerSetup"];
export type DockerTry = components["schemas"]["DockerTry"];
export type DockerRemovable = components["schemas"]["PortsDockerRemovable"];
export type DockerApps = components["schemas"]["PreviewServerStatusResponse"];

/** Docker mode is not offered on Windows yet. */
export const dockerModeOffered = () => !isWindowsPlatform();

const dockerQueryKey = ["docker"] as const;
const statusKey = [...dockerQueryKey, "status"] as const;
const agentsKey = [...dockerQueryKey, "agents"] as const;
const setupKey = (projectId: string) => [...dockerQueryKey, "setup", projectId] as const;
const appsKey = (sessionId: string) => [...dockerQueryKey, "apps", sessionId] as const;

const atProject = (id: string) => ({ params: { path: { id } } });
const atSession = (sessionId: string) => ({ params: { path: { sessionId } } });

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export const dockerApi = {
	status: () => answer(apiClient.GET("/api/v1/docker/status")),
	clean: (what: { images?: boolean; logins?: boolean }) => answer(apiClient.POST("/api/v1/docker/clean", { body: what })),
	agents: async () => (await answer(apiClient.GET("/api/v1/docker/agents"))) as DockerAgentReport,
	sync: (agents?: AgentId[]) => answer(apiClient.POST("/api/v1/docker/agents/sync", { body: agents ? { agents } : {} })),
	signIn: async (agent: AgentId) => (await answer(apiClient.POST("/api/v1/docker/agents/{agent}/sign-in/terminal", { params: { path: { agent } } }))).shellTerminal,
	setup: (projectId: string) => answer(apiClient.GET("/api/v1/projects/{id}/docker-setup", atProject(projectId))),
	tryOut: (projectId: string, setup: DockerSetup) => answer(apiClient.POST("/api/v1/projects/{id}/docker-setup/try", { ...atProject(projectId), body: { setup } })),
	approve: (projectId: string, digest: string) => answer(apiClient.POST("/api/v1/projects/{id}/docker-setup/approve", { ...atProject(projectId), body: { digest } })),
	decline: (projectId: string, digest: string) => answer(apiClient.POST("/api/v1/projects/{id}/docker-setup/decline", { ...atProject(projectId), body: { digest } })),
	write: async (projectId: string, change: string) => (await answer(apiClient.POST("/api/v1/projects/{id}/docker-setup/write", { ...atProject(projectId), body: change ? { change } : {} }))).session,
	useWorktree: (sessionId: string) => answer(apiClient.POST("/api/v1/sessions/{sessionId}/docker-worktree", atSession(sessionId))),
	apps: (sessionId: string) => answer(apiClient.GET("/api/v1/sessions/{sessionId}/preview/server", atSession(sessionId))),
	startApps: (sessionId: string) => answer(apiClient.POST("/api/v1/sessions/{sessionId}/preview/server", { ...atSession(sessionId), body: {} })),
	stopApps: (sessionId: string) => answer(apiClient.DELETE("/api/v1/sessions/{sessionId}/preview/server", atSession(sessionId))),
};

export function useDockerStatus() {
	return useQuery({ queryKey: statusKey, queryFn: dockerApi.status, refetchInterval: 15_000 });
}

export function useDockerAgents({ enabled = true, watch = false }: { enabled?: boolean; watch?: boolean } = {}) {
	return useQuery({
		queryKey: agentsKey,
		queryFn: dockerApi.agents,
		enabled: enabled && dockerModeOffered(),
		refetchInterval: (query) => (query.state.data?.running || watch ? 2_000 : false),
	});
}

export function useDockerSetup(projectId: string) {
	return useQuery({
		queryKey: setupKey(projectId),
		queryFn: () => dockerApi.setup(projectId),
		refetchInterval: (query) => (query.state.data?.try?.state === "running" ? 2_000 : 5_000),
	});
}

export function useDockerApps(sessionId: string, enabled: boolean) {
	return useQuery({
		queryKey: appsKey(sessionId),
		queryFn: () => dockerApi.apps(sessionId),
		enabled,
		refetchInterval: (query) => (query.state.data?.state === "starting" ? 2_000 : 10_000),
	});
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
