import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import type { components } from "../../api/schema";
import { modelCatalogScope } from "../lib/cloud-agents";
import { agentModelEffortsQueryOptions } from "./useAgentModelsQuery";

type Model = components["schemas"]["AgentModelInfo"];

/**
 * OpenCode lists effort levels only for its current model. For any other one
 * this asks the agent, and returns the models with the answer filled in.
 */
export function useProbedModelEfforts<T extends Model>(
	models: T[],
	{ agentId, scope, model, hostId, enabled = true }: { agentId: string; scope: string; model: string; hostId?: string; enabled?: boolean },
): T[] {
	const listed = models.find((item) => item.id === model);
	const wanted = enabled && modelCatalogScope(scope) === "" &&
		(agentId === "opencode" || agentId === "opencode-v2") &&
		listed !== undefined && !listed.isDefault && listed.efforts === undefined;
	const { data } = useQuery({ ...agentModelEffortsQueryOptions(agentId, scope, model, hostId), enabled: wanted });
	return useMemo(
		() => wanted && data
			? models.map((item) => item.id === model ? { ...item, efforts: data.efforts, defaultEffort: data.defaultEffort } : item)
			: models,
		[data, model, models, wanted],
	);
}
