import { useQuery } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { apiErrorException } from "../lib/api-error-exception";
import { apiClient } from "../lib/api-client";

export type Plugin = components["schemas"]["Plugin"];
export type PluginTurnOn = components["schemas"]["PluginTurnOnRequest"];

export const pluginsQueryKey = ["plugins"] as const;
export const pluginLogQueryKey = (id: string) => ["plugins", id, "log"] as const;

const at = (pluginId: string) => ({ params: { path: { pluginId } } });

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export const pluginsApi = {
	list: async () => (await answer(apiClient.GET("/api/v1/plugins"))).plugins,
	add: (path: string) => answer(apiClient.POST("/api/v1/plugins", { body: { path } })),
	turnOn: (id: string, body: PluginTurnOn) => answer(apiClient.POST("/api/v1/plugins/{pluginId}/on", { ...at(id), body })),
	turnOff: (id: string) => answer(apiClient.POST("/api/v1/plugins/{pluginId}/off", at(id))),
	turnAllOff: () => answer(apiClient.POST("/api/v1/plugins/off")),
	reload: (id: string) => answer(apiClient.POST("/api/v1/plugins/{pluginId}/reload", at(id))),
	remove: (id: string) => answer(apiClient.DELETE("/api/v1/plugins/{pluginId}", at(id))),
	log: async (id: string) => (await answer(apiClient.GET("/api/v1/plugins/{pluginId}/logs", { params: { path: { pluginId: id }, query: { lines: 500 } } }))).text,
};

export function usePlugins() {
	return useQuery({ queryKey: pluginsQueryKey, queryFn: pluginsApi.list });
}
