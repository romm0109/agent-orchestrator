import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { sessionReviewsQueryKey } from "../lib/session-reviews";

export type PluginWorkflow = components["schemas"]["PluginWorkflow"];
export type PluginStep = components["schemas"]["PluginStep"];

export const pluginWorkflowsQueryRoot = ["plugin-workflows"] as const;
export const pluginWorkflowsQueryKey = (sessionId: string, hostId?: string) => [...pluginWorkflowsQueryRoot, ...(hostId ? [hostId] : []), sessionId] as const;

/** What the plugins on a computer did for one of its workers, newest first. */
export function usePluginWorkflows(sessionId: string, enabled: boolean, hostId?: string) {
	return useQuery({
		enabled,
		queryKey: pluginWorkflowsQueryKey(sessionId, hostId),
		queryFn: async ({ signal }) => {
			const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/plugins/workflows", { params: { query: { sessionId } }, signal });
			if (error || !data) throw apiErrorException(error);
			return data.workflows ?? [];
		},
	});
}

export function useRetryPluginWorkflow(sessionId: string, hostId?: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: async (workflowId: string) => {
			const { error } = await clientForSessionHost(hostId).POST("/api/v1/plugins/workflows/{workflowId}/retry", { params: { path: { workflowId } } });
			if (error) throw apiErrorException(error);
		},
		onSettled: () => Promise.all([
			queryClient.invalidateQueries({ queryKey: pluginWorkflowsQueryKey(sessionId, hostId) }),
			queryClient.invalidateQueries({ queryKey: sessionReviewsQueryKey(sessionId, hostId) }),
		]),
	});
}

export function useAnswerPluginQuestion(sessionId: string, hostId?: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: async ({ workflowId, step, answer }: { workflowId: string; step: string; answer: string }) => {
			const { error } = await clientForSessionHost(hostId).POST("/api/v1/plugins/workflows/{workflowId}/answer", { params: { path: { workflowId } }, body: { step, answer } });
			if (error) throw apiErrorException(error);
		},
		onSettled: () => Promise.all([
			queryClient.invalidateQueries({ queryKey: pluginWorkflowsQueryKey(sessionId, hostId) }),
			queryClient.invalidateQueries({ queryKey: sessionReviewsQueryKey(sessionId, hostId) }),
		]),
	});
}
