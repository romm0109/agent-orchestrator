import { type QueryClient, useQuery } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { AoError } from "../../../../packages/shared/telemetry/ao-error";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { invalidateAgentModelCatalogs, refreshAgentModels } from "./useAgentModelsQuery";
import { useConnectedHosts } from "./useHostConnection";

export type ServerConnections = components["schemas"]["ServerConnectionsResponse"];
export type ServerConnectionsInput = components["schemas"]["ServerConnectionsRequest"];
export type ServerConnectionsCheck = components["schemas"]["ServerConnectionsCheckResponse"];

const RESTART_POLL_MS = 1_500;
const RESTART_LIMIT_MS = 180_000;

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export const serverConnectionsApi = (hostId: string) => ({
	check: (body: ServerConnectionsInput) => answer(clientForSessionHost(hostId).POST("/api/v1/server-connections/check", { body })),
	save: (body: ServerConnectionsInput) => answer(clientForSessionHost(hostId).PUT("/api/v1/server-connections", { body })),
	/** Resolves once the server runs again with what was saved. */
	restarted: async () => {
		const end = Date.now() + RESTART_LIMIT_MS;
		while (Date.now() < end) {
			await new Promise((resolve) => setTimeout(resolve, RESTART_POLL_MS));
			try {
				const { data } = await clientForSessionHost(hostId).GET("/api/v1/server-connections");
				if (data && !data.restarting) return;
			} catch {
				continue;
			}
		}
		throw new AoError("REMOTE_HOST_DISCONNECTED", "Remote host disconnected");
	},
});

/** Null for a computer that is not a PullCrew server, or has an older version. */
export function useServerConnections(hostId: string) {
	const connected = useConnectedHosts().includes(hostId);
	return useQuery({
		queryKey: ["server-connections", hostId],
		queryFn: async () => (await clientForSessionHost(hostId).GET("/api/v1/server-connections")).data ?? null,
		enabled: connected,
	});
}

export const openCodeConfigApi = (hostId?: string) => ({
	read: () => answer(clientForSessionHost(hostId).GET("/api/v1/opencode-config")),
	save: (body: components["schemas"]["SaveOpenCodeConfigRequest"]) => answer(clientForSessionHost(hostId).PUT("/api/v1/opencode-config", { body })),
});

/** The model pickers keep the old list until the computer reads its models again. */
export async function reloadOpenCodeModels(queryClient: QueryClient, hostId?: string): Promise<void> {
	await refreshAgentModels("opencode-v2", "", hostId).catch(() => undefined);
	await invalidateAgentModelCatalogs(queryClient, "opencode-v2", hostId);
}
