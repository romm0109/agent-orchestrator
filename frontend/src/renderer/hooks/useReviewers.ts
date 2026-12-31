import { useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import type { components } from "../../api/schema";
import { agentLabel } from "../lib/agent-options";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { previewProjectReviewers, previewReviewerCapabilities, previewReviewers } from "../lib/mock-reviewers";
import { usesPreviewWorkspaceData } from "../lib/preview-mode";

export type Reviewer = components["schemas"]["ReviewerProfile"];
export type ReviewerSettings = components["schemas"]["ReviewerSettings"];
export type ReviewerMode = components["schemas"]["ProjectReviewer"]["mode"];
export type ReviewerCapabilities = components["schemas"]["ReviewerCapabilities"];
export type ReviewerCapabilitySupport = components["schemas"]["ReviewerCapabilitySupport"];
export type ProjectReviewers = components["schemas"]["ListProjectReviewersResponse"];
export type ReviewerProposal = components["schemas"]["ReviewerProposal"];

export const reviewersQueryRoot = ["reviewers"] as const;
const globalReviewersKey = (hostId?: string) => [...reviewersQueryRoot, "global", hostId ?? "local"] as const;
const projectReviewersKey = (projectId: string, hostId?: string) => [...reviewersQueryRoot, "project", hostId ?? "local", projectId] as const;
const capabilitiesKey = (hostId?: string) => [...reviewersQueryRoot, "capabilities", hostId ?? "local"] as const;
const proposalsKey = (hostId?: string) => [...reviewersQueryRoot, "proposals", hostId ?? "local"] as const;

export const reviewersApi = {
	async listGlobal(hostId?: string): Promise<Reviewer[]> {
		if (usesPreviewWorkspaceData) return previewReviewers;
		const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/reviewers");
		if (error || !data) throw apiErrorException(error);
		return data.reviewers ?? [];
	},
	async listForProject(projectId: string, hostId?: string): Promise<ProjectReviewers> {
		if (usesPreviewWorkspaceData) return previewProjectReviewers(projectId);
		const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/projects/{id}/reviewers", { params: { path: { id: projectId } } });
		if (error || !data) throw apiErrorException(error);
		return data;
	},
	async capabilities(hostId?: string): Promise<ReviewerCapabilitySupport[]> {
		if (usesPreviewWorkspaceData) return previewReviewerCapabilities;
		const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/reviewers/capabilities");
		if (error || !data) throw apiErrorException(error);
		return data.reviewers ?? [];
	},
	async create(settings: ReviewerSettings, projectId?: string, mode?: ReviewerMode, hostId?: string): Promise<void> {
		const { error } = await clientForSessionHost(hostId).POST("/api/v1/reviewers", { body: { ...settings, ...(projectId ? { projectId, mode } : {}) } });
		if (error) throw apiErrorException(error);
	},
	async update(reviewerId: string, settings: ReviewerSettings, hostId?: string): Promise<void> {
		const { error } = await clientForSessionHost(hostId).PUT("/api/v1/reviewers/{reviewerId}", { params: { path: { reviewerId } }, body: settings });
		if (error) throw apiErrorException(error);
	},
	async remove(reviewerId: string, hostId?: string): Promise<void> {
		const { error } = await clientForSessionHost(hostId).DELETE("/api/v1/reviewers/{reviewerId}", { params: { path: { reviewerId } } });
		if (error) throw apiErrorException(error);
	},
	async setForProject(projectId: string, reviewerId: string, enabled: boolean, mode: ReviewerMode, hostId?: string): Promise<void> {
		const { error } = await clientForSessionHost(hostId).PUT("/api/v1/projects/{id}/reviewers/{reviewerId}", {
			params: { path: { id: projectId, reviewerId } },
			body: enabled ? { enabled, mode } : { enabled },
		});
		if (error) throw apiErrorException(error);
	},
	async proposals(hostId?: string): Promise<ReviewerProposal[]> {
		if (usesPreviewWorkspaceData) return [];
		const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/reviewers/proposals");
		if (error || !data) throw apiErrorException(error);
		return data.proposals ?? [];
	},
	async answer(proposalId: string, approve: boolean, hostId?: string): Promise<void> {
		const params = { params: { path: { proposalId } } };
		const client = clientForSessionHost(hostId);
		const { error } = approve
			? await client.POST("/api/v1/reviewers/proposals/{proposalId}/approve", params)
			: await client.POST("/api/v1/reviewers/proposals/{proposalId}/decline", params);
		if (error) throw apiErrorException(error);
	},
};

export function useGlobalReviewers(hostId?: string, enabled = true) {
	return useQuery({ queryKey: globalReviewersKey(hostId), queryFn: () => reviewersApi.listGlobal(hostId), enabled });
}

export function useProjectReviewers(projectId: string, { hostId, enabled = true }: { hostId?: string; enabled?: boolean } = {}) {
	return useQuery({ queryKey: projectReviewersKey(projectId, hostId), queryFn: () => reviewersApi.listForProject(projectId, hostId), enabled });
}

export function useReviewerCapabilities(hostId?: string) {
	return useQuery({ queryKey: capabilitiesKey(hostId), queryFn: () => reviewersApi.capabilities(hostId) });
}

export function useReviewerProposals(hostId?: string) {
	return useQuery({
		queryKey: proposalsKey(hostId),
		queryFn: () => reviewersApi.proposals(hostId),
		refetchInterval: hostId ? 10_000 : false,
	});
}

export function reviewerSettingsOf({ name, instructions, harness, model, effort, capabilities, timeLimitMinutes }: ReviewerSettings): ReviewerSettings {
	return { name, instructions, harness, model, effort, capabilities, timeLimitMinutes };
}

export function reviewerPermissionLabels(t: TFunction, capabilities: ReviewerCapabilities | undefined): string[] {
	if (!capabilities) return [];
	return [
		capabilities.commands?.length ? t("reviewers.permission.commands") : "",
		capabilities.liveTesting ? t("reviewers.permission.liveTesting") : "",
		capabilities.web ? t("reviewers.permission.web") : "",
		capabilities.mcp ? t("reviewers.permission.mcp") : "",
	].filter(Boolean);
}

export function reviewerSummary(t: TFunction, reviewer: ReviewerSettings): string {
	return [agentLabel(reviewer.harness), reviewer.model, ...reviewerPermissionLabels(t, reviewer.capabilities)].filter(Boolean).join(" · ");
}
