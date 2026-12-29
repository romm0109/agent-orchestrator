import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { InspectorSection } from "@aoagents/product-ui";
import { ChevronDown, Plug, Settings2 } from "@/components/app-icons";
import type { components } from "../../../api/schema";
import { useRetryPluginWorkflow } from "../../hooks/usePluginWorkflows";
import { useProjectReviewers } from "../../hooks/useReviewers";
import { apiErrorException } from "../../lib/api-error-exception";
import { clientForSessionHost } from "../../lib/host-clients";
import { isLocalReview, sessionReviewsQueryKey, type PRReviewState, type ReviewsResponse } from "../../lib/session-reviews";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import { AgentAvatar } from "../AgentAvatar";
import { Button } from "../ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "../ui/dropdown-menu";

type RoundReviewer = components["schemas"]["RoundReviewer"];
type RoundPlugin = components["schemas"]["RoundPlugin"];
type CombinedReview = components["schemas"]["CombinedReview"];
type HeldFeedback = components["schemas"]["HeldFeedback"];

export const BUILT_IN_REVIEWER = "default";

export const reviewerName = (t: TFunction, reviewer: Pick<RoundReviewer, "name">) => reviewer.name || t("reviewers.builtIn");

function combinedText(t: TFunction, combined: CombinedReview | undefined): { label: string; tone: string } {
	switch (combined?.state) {
		case "reviewing":
			return { label: t("reviewers.verdict.reviewing", { done: combined.done, total: combined.total }), tone: "text-foreground" };
		case "changes_requested":
			return { label: t("inspector.review.changesRequested"), tone: "text-warning" };
		case "incomplete":
			return { label: t("reviewers.verdict.incomplete"), tone: "text-warning" };
		case "approved":
			return { label: t("inspector.review.approved"), tone: "text-success" };
		default:
			return { label: t("inspector.review.notReviewedYet"), tone: "text-muted-foreground" };
	}
}

export function reviewerStatus(t: TFunction, reviewer: RoundReviewer): { label: string; tone: string } {
	switch (reviewer.status) {
		case "waiting":
			return {
				label: reviewer.retryAt
					? t("reviewers.status.retryAt", { time: new Date(reviewer.retryAt).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) })
					: reviewer.queuePosition ? t("reviewers.status.queued", { position: reviewer.queuePosition }) : t("reviewers.status.waiting"),
				tone: "text-muted-foreground",
			};
		case "running":
			return { label: t("inspector.review.reviewing"), tone: "text-working" };
		case "approved":
			return { label: t("inspector.review.approved"), tone: "text-success" };
		case "changes_requested":
			return { label: t("inspector.review.changesRequested"), tone: "text-warning" };
		case "failed":
			return { label: t("reviewers.status.failed"), tone: "text-error" };
		case "skipped":
			return { label: t("reviewers.status.skipped"), tone: "text-muted-foreground" };
		case "cancelled":
			return { label: t("inspector.review.cancelled"), tone: "text-muted-foreground" };
	}
}

const PLUGIN_STATUS = {
	running: { label: "pluginWorkflow.state.running", tone: "text-working" },
	asking: { label: "pluginWorkflow.state.waiting", tone: "text-warning" },
	passed: { label: "pluginWorkflow.state.passed", tone: "text-success" },
	changes_requested: { label: "pluginWorkflow.state.sentBack", tone: "text-warning" },
	failed: { label: "pluginWorkflow.state.failed", tone: "text-error" },
	cancelled: { label: "pluginWorkflow.state.cancelled", tone: "text-muted-foreground" },
} as const;

export const canRetryReviewer = (reviewer: RoundReviewer) => reviewer.status === "failed" || reviewer.status === "skipped" || reviewer.status === "cancelled";

export async function retryReviews(sessionId: string, body: { reviewer?: string; prUrl?: string }, hostId?: string): Promise<ReviewsResponse> {
	const { data, error } = await clientForSessionHost(hostId).POST("/api/v1/sessions/{sessionId}/reviews/retry", {
		params: { path: { sessionId } },
		body,
	});
	if (error || !data) throw apiErrorException(error);
	return data;
}

const heldKinds = {
	merge_conflict: "reviewers.held.mergeConflict",
	ci_failure: "reviewers.held.ciFailure",
	review_finding: "reviewers.held.finding",
	comment: "reviewers.held.comment",
} as const;

function HeldList({ items }: { items: HeldFeedback[] }) {
	const { t } = useTranslation();
	return (
		<div className="flex flex-col gap-1.5 pt-2">
			<p className="text-xs font-medium text-foreground">{t("reviewers.held.title")}</p>
			<p className="text-xs leading-normal text-muted-foreground">{t("reviewers.held.body")}</p>
			<ul className="flex flex-col gap-1">
				{items.map((item, index) => (
					<li key={`${item.kind}:${index}`} className="flex min-w-0 items-baseline gap-2 text-xs">
						<span className="shrink-0 text-muted-foreground">{t(heldKinds[item.kind])}</span>
						<span className="min-w-0 truncate text-foreground" title={item.text}>{item.text}</span>
					</li>
				))}
			</ul>
		</div>
	);
}

function PluginRow({ hostId, plugin, sessionId }: { hostId?: string; plugin: RoundPlugin; sessionId: string }) {
	const { t } = useTranslation();
	const retry = useRetryPluginWorkflow(sessionId);
	const status = PLUGIN_STATUS[plugin.status];
	return (
		<li className="flex min-w-0 flex-col py-1.5">
			<div className="flex min-h-6 min-w-0 items-center gap-2 text-sm">
				<Plug aria-hidden="true" className="size-icon-md shrink-0 text-muted-foreground" />
				<span className="min-w-0 flex-1 truncate text-foreground">{plugin.name}</span>
				<span className={cn("shrink-0 text-xs", status.tone)}>{t(status.label)}</span>
				{plugin.status === "failed" && !hostId ? (
					<Button type="button" variant="ghost" size="sm" aria-label={t("reviewers.retryNamed", { name: plugin.name })} loading={retry.isPending} onClick={() => retry.mutate(plugin.workflowId)}>
						{t("inspector.review.retry")}
					</Button>
				) : null}
			</div>
			{plugin.detail ? <p className="break-words pl-6 text-xs leading-normal text-muted-foreground">{plugin.detail}</p> : null}
			{retry.error ? <p role="alert" className="pl-6 text-xs leading-normal text-error">{retry.error.message}</p> : null}
		</li>
	);
}

export function ReviewRounds({ heldFeedback, hostId, reviewStates, rounds, sessionId }: {
	heldFeedback: HeldFeedback[];
	hostId?: string;
	reviewStates: PRReviewState[];
	rounds: ReviewsResponse["rounds"];
	sessionId: string;
}) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const retry = useMutation({
		mutationFn: (body: { reviewer: string; prUrl: string }) => retryReviews(sessionId, body, hostId),
		onSuccess: (data) => queryClient.setQueryData(sessionReviewsQueryKey(sessionId, hostId), data),
	});
	const blocks = reviewStates.flatMap((state) => {
		const round = rounds.findLast((candidate) => candidate.prUrl === state.prUrl);
		return round && round.reviewers.length + round.plugins.length > 0 ? [{ state, round }] : [];
	});
	if (blocks.length === 0 && heldFeedback.length === 0) return null;
	return (
		<InspectorSection surface={false} title={t("inspector.review.reviewers")}>
			<div className="flex min-w-0 flex-col gap-3">
				{blocks.map(({ state, round }) => {
					const verdict = combinedText(t, state.combined);
					const missing = state.combined?.missing ?? [];
					return (
						<div key={state.prUrl} className="flex min-w-0 flex-col" data-review-round={state.prNumber}>
							<p className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 text-sm" role="status">
								{isLocalReview(state.prUrl) ? blocks.length > 1 ? <span className="text-muted-foreground">{state.title}</span> : null : <span className="tabular-nums text-muted-foreground">{`#${state.prNumber}`}</span>}
								<span className={cn("font-medium", verdict.tone)}>{verdict.label}</span>
							</p>
							{missing.length > 0 ? <p className="text-xs leading-normal text-muted-foreground">{t("reviewers.verdict.missing", { names: missing.join(", ") })}</p> : null}
							<ul className="mt-1 flex flex-col divide-y divide-border">
								{round.reviewers.map((reviewer) => {
									const status = reviewerStatus(t, reviewer);
									const target = reviewer.profileId ?? BUILT_IN_REVIEWER;
									return (
										<li key={reviewer.id} className="flex min-w-0 flex-col py-1.5">
											<div className="flex min-h-6 min-w-0 items-center gap-2 text-sm">
												<AgentAvatar className="size-4 shrink-0" decorative provider={reviewer.harness ?? "reviewer"} />
												<span className="min-w-0 flex-1 truncate text-foreground">{reviewerName(t, reviewer)}</span>
												<span className={cn("shrink-0 text-xs", status.tone)}>{status.label}</span>
												{canRetryReviewer(reviewer) ? (
													<Button
														type="button"
														variant="ghost"
														size="sm"
														aria-label={t("reviewers.retryNamed", { name: reviewerName(t, reviewer) })}
														loading={retry.isPending && retry.variables.reviewer === target && retry.variables.prUrl === state.prUrl}
														disabled={retry.isPending}
														onClick={() => retry.mutate({ reviewer: target, prUrl: state.prUrl })}
													>
														{t("inspector.review.retry")}
													</Button>
												) : null}
											</div>
											{reviewer.detail && reviewer.status !== "running" ? <p className="break-words pl-6 text-xs leading-normal text-muted-foreground">{reviewer.detail}</p> : null}
										</li>
									);
								})}
								{round.plugins.map((plugin) => <PluginRow key={plugin.workflowId} hostId={hostId} plugin={plugin} sessionId={sessionId} />)}
							</ul>
						</div>
					);
				})}
				{retry.error ? <p role="alert" className="text-xs leading-normal text-error">{retry.error.message}</p> : null}
				{heldFeedback.length > 0 ? <HeldList items={heldFeedback} /> : null}
			</div>
		</InspectorSection>
	);
}

export function RunReviewerMenu({ disabled, hostId, onRun, projectId }: {
	disabled: boolean;
	hostId?: string;
	onRun: (reviewer?: string) => void;
	projectId: string;
}) {
	const { t } = useTranslation();
	const openProjectSettings = useUiStore((state) => state.openProjectSettings);
	const reviewers = useProjectReviewers(projectId, { hostId });
	const enabled = (reviewers.data?.reviewers ?? []).filter((entry) => entry.enabled);
	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button type="button" variant="secondary" size="sm" className="shrink-0">
					{t("reviewers.run")}
					<ChevronDown aria-hidden="true" />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="end" className="min-w-52">
				<DropdownMenuItem disabled={disabled} onSelect={() => onRun()}>
					<AgentAvatar className="size-4" decorative provider={reviewers.data?.builtIn?.harness ?? "reviewer"} />
					{t("reviewers.builtIn")}
				</DropdownMenuItem>
				{enabled.map(({ reviewer }) => (
					<DropdownMenuItem key={reviewer.id} disabled={disabled} onSelect={() => onRun(reviewer.id)}>
						<AgentAvatar className="size-4" decorative provider={reviewer.harness} />
						<span className="min-w-0 truncate">{reviewer.name}</span>
					</DropdownMenuItem>
				))}
				{hostId ? null : (
					<>
						<DropdownMenuSeparator />
						<DropdownMenuItem onSelect={() => openProjectSettings(projectId, { section: "reviewers" })}>
							<Settings2 aria-hidden="true" />
							{t("reviewers.manage")}
						</DropdownMenuItem>
					</>
				)}
			</DropdownMenuContent>
		</DropdownMenu>
	);
}
