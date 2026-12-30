import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef } from "react";
import type { components } from "../../api/schema";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { sessionReviewsQueryKey, sessionReviewsQueryOptions, type ReviewsResponse } from "../lib/session-reviews";
import { subscribeWorkspaceFileChanges } from "../lib/workspace-file-events";
import { usesPreviewWorkspaceData } from "../lib/preview-mode";
import type { WorkspaceSession } from "../types/workspace";
import { sessionWorkspaceFilesQueryOptions } from "./useSessionWorkspaceFiles";

export type LocalReview = components["schemas"]["LocalReview"];
export type LocalReviewComment = LocalReview["comments"][number];
export type LocalReviewedRepo = LocalReview["changes"][number];

type LocalReviewAction = "refresh" | "publish" | "release" | "cancel" | "trigger";

async function runAction(sessionId: string, hostId: string | undefined, action: LocalReviewAction, reviewer?: string): Promise<ReviewsResponse | undefined> {
	const client = clientForSessionHost(hostId);
	const params = { path: { sessionId } };
	if (action === "refresh") return unwrap(await client.POST("/api/v1/sessions/{sessionId}/reviews/local/refresh", { params }));
	if (action === "publish") return unwrap(await client.POST("/api/v1/sessions/{sessionId}/reviews/local/publish", { params }));
	const { error } = action === "release" ? await client.POST("/api/v1/sessions/{sessionId}/reviews/release", { params })
		: action === "cancel" ? await client.POST("/api/v1/sessions/{sessionId}/reviews/cancel", { params })
		: await client.POST("/api/v1/sessions/{sessionId}/reviews/trigger", { params, body: { ...(reviewer ? { reviewer } : {}), rerun: true } });
	if (error) throw apiErrorException(error);
	return undefined;
}

function unwrap({ data, error }: { data?: ReviewsResponse; error?: unknown }): ReviewsResponse {
	if (error || !data) throw apiErrorException(error);
	return data;
}

export function useLocalReviewAction(sessionId: string, hostId?: string) {
	const queryClient = useQueryClient();
	return useMutation({
		mutationFn: ({ action, reviewer }: { action: LocalReviewAction; reviewer?: string }) => runAction(sessionId, hostId, action, reviewer),
		onSuccess: (data) => {
			const queryKey = sessionReviewsQueryKey(sessionId, hostId);
			if (data) queryClient.setQueryData(queryKey, data);
			else void queryClient.invalidateQueries({ queryKey });
		},
	});
}

/** A worker's local review, whose changes follow the worker's files while this is mounted. */
export function useLocalReview(session: WorkspaceSession, hostId?: string) {
	const queryClient = useQueryClient();
	const reviews = useQuery(sessionReviewsQueryOptions(session, true, undefined, hostId));
	const local = Boolean(reviews.data?.local);
	const manifest = useQuery({ ...sessionWorkspaceFilesQueryOptions(session.id, undefined, hostId), enabled: local });
	useEffect(() => (local && !usesPreviewWorkspaceData ? subscribeWorkspaceFileChanges(session.id, queryClient, hostId) : undefined), [hostId, local, queryClient, session.id]);
	const refresh = useLocalReviewAction(session.id, hostId);
	const { isPending, mutate } = refresh;
	const refreshed = useRef<string | undefined>(undefined);
	const version = local && manifest.data ? `${session.id}:${manifest.data.workspaceVersion ?? ""}:${session.localClones?.length ? session.activity?.lastActivityAt : ""}` : undefined;
	const reviewing = reviews.data?.local?.state === "reviewing";
	useEffect(() => {
		if (usesPreviewWorkspaceData || !version || reviewing || isPending || refreshed.current === version) return;
		refreshed.current = version;
		mutate({ action: "refresh" });
	}, [isPending, mutate, reviewing, version]);
	const retry = useCallback(() => mutate({ action: "refresh" }), [mutate]);
	return { reviews, local: reviews.data?.local, manifest: manifest.data, refreshing: isPending, error: reviews.error ?? refresh.error, retry };
}
