import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { apiClient } from "../lib/api-client";
import { apiErrorException } from "../lib/api-error-exception";

type Schemas = components["schemas"];
export type LocalServices = Schemas["LocalServicesResponse"];
export type LocalService = Schemas["LocalServiceStatus"];
export type LocalServiceConfig = Schemas["LocalServiceConfig"];
export type LocalClone = Schemas["LocalServiceClone"];
export type LocalSource = Schemas["LocalServiceSource"];
export type LocalTarget = Schemas["LocalServiceTarget"];
export type LocalStep = Schemas["LocalServiceStep"];
export type LocalNeed = Schemas["LocalServiceNeed"];
export type LocalProblem = Schemas["LocalServiceProblem"];
export type RunLocalServices = Schemas["RunLocalServicesRequest"];
export type LocalLogLine = Schemas["LocalServiceLogLine"];

const MAX_LOG_LINES = 5_000;

const servicesKey = (projectId: string) => ["local-services", projectId] as const;
const targetsKey = (projectId: string) => ["local-services", projectId, "targets"] as const;
const logsKey = (projectId: string, serviceId: string) => ["local-services", projectId, "logs", serviceId] as const;

const atProject = (id: string) => ({ params: { path: { id } } });
const atService = (id: string, serviceId: string) => ({ params: { path: { id, serviceId } } });

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export function useLocalServicesApi(projectId: string) {
	const queryClient = useQueryClient();
	const refresh = () => queryClient.invalidateQueries({ queryKey: servicesKey(projectId), exact: true });
	async function change<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
		try {
			return await answer(call);
		} finally {
			void refresh();
		}
	}
	return {
		add: (config: LocalServiceConfig) => change(apiClient.POST("/api/v1/projects/{id}/services", { ...atProject(projectId), body: config })),
		update: (serviceId: string, config: LocalServiceConfig) =>
			change(apiClient.PUT("/api/v1/projects/{id}/services/{serviceId}", { ...atService(projectId, serviceId), body: config })),
		remove: (serviceId: string) => change(apiClient.DELETE("/api/v1/projects/{id}/services/{serviceId}", atService(projectId, serviceId))),
		run: (request: RunLocalServices) => change(apiClient.POST("/api/v1/projects/{id}/services/run", { ...atProject(projectId), body: request })),
		stop: (request: Schemas["StopLocalServicesRequest"]) =>
			change(apiClient.POST("/api/v1/projects/{id}/services/stop", { ...atProject(projectId), body: request })),
		cancel: (serviceIds: string[]) =>
			change(apiClient.POST("/api/v1/projects/{id}/services/cancel", { ...atProject(projectId), body: { serviceIds } })),
		putBack: (id: string) => change(apiClient.POST("/api/v1/projects/{id}/services/put-back", { ...atProject(projectId), body: { id } })),
	};
}

export type LocalServicesApi = ReturnType<typeof useLocalServicesApi>;

export function useLocalServices(projectId: string, isActive: boolean) {
	return useQuery({
		queryKey: servicesKey(projectId),
		queryFn: () => answer(apiClient.GET("/api/v1/projects/{id}/services", atProject(projectId))),
		enabled: isActive,
		refetchInterval: (query) => {
			const data = query.state.data;
			const busy = data?.clones.some((clone) => clone.switch?.running) || data?.services.some((service) => service.state === "starting");
			return busy ? 1_000 : 4_000;
		},
	});
}

export function useLocalServiceTargets(projectId: string, enabled: boolean) {
	return useQuery({
		queryKey: targetsKey(projectId),
		queryFn: () => answer(apiClient.GET("/api/v1/projects/{id}/services/targets", atProject(projectId))),
		enabled,
	});
}

export function useLocalServiceLogs(projectId: string, serviceId: string, isActive: boolean) {
	const queryClient = useQueryClient();
	const queryKey = logsKey(projectId, serviceId);
	return useQuery({
		queryKey,
		queryFn: async () => {
			const had = queryClient.getQueryData<LocalLogLine[]>(queryKey) ?? [];
			const { lines } = await answer(
				apiClient.GET("/api/v1/projects/{id}/services/{serviceId}/logs", {
					params: { path: { id: projectId, serviceId }, query: { after: had.at(-1)?.seq } },
				}),
			);
			return lines.length === 0 ? had : [...had, ...lines].slice(-MAX_LOG_LINES);
		},
		enabled: isActive,
		gcTime: 0,
		refetchInterval: 1_000,
	});
}
