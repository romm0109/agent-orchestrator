import { apiErrorException } from "./api-error-exception";
import { queryOptions } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { appI18n } from "../i18n";
import { sortedPRs, type WorkspaceSession } from "../types/workspace";
import { clientForSessionHost } from "./host-clients";
import { usesPreviewWorkspaceData as usePreviewData } from "./preview-mode";

export type PRReviewState = components["schemas"]["PRReviewState"];
export type ReviewsResponse = components["schemas"]["ListReviewsResponse"];
export type ReviewRunFacts = components["schemas"]["ReviewRun"];
export type ReviewerActivityState = ReviewsResponse["reviewerActivityState"];

/**
 * Shared query options for a session's AO review states. The query key is the
 * single source of truth for review data — the SessionInspector Reviews tab
 * and the command palette both subscribe through this, so React Query shares
 * one cache entry per session and one fetch path (including the preview mock).
 */
export const LOCAL_REVIEW_STALE_MS = 30_000;

export const sessionReviewsQueryKey = (sessionId: string, hostId?: string) =>
	hostId ? ["session-reviews", hostId, sessionId] as const : ["session-reviews", sessionId] as const;

export function sessionReviewsQueryOptions(session: WorkspaceSession, enabled: boolean, staleTime?: number, hostId = session.hostId) {
	return queryOptions({
		queryKey: sessionReviewsQueryKey(session.id, hostId),
		enabled,
		...(staleTime !== undefined ? { staleTime } : {}),
		refetchInterval: (query) => {
			const data = query.state.data as ReviewsResponse | undefined;
			// Every active run has a daemon owner and a time limit, so polling
			// while one exists always ends.
			return reviewsHaveActiveRun(data) ? 2500 : false;
		},
		queryFn: async () => {
			if (usePreviewData) return mockReviewsResponse(session);
			const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/sessions/{sessionId}/reviews", {
				params: { path: { sessionId: session.id } },
			});
			if (error) throw apiErrorException(error, "Unable to load reviews");
			return data ?? ({ reviewerHandleId: "", reviews: [], runs: [], activeReviewers: [], rounds: [], heldFeedback: [] } satisfies ReviewsResponse);
		},
	});
}

/** Whether a review's address names changes that are only on this computer. */
export const isLocalReview = (prUrl: string) => prUrl.startsWith("pullcrew-local://");

/** Review states for a session's local changes and active PRs. Open and draft PRs can be reviewed; merged/closed PRs cannot. */
export function openReviewStatesFor(session: WorkspaceSession, reviewStates: PRReviewState[]): PRReviewState[] {
	const openPRURLs = new Set(
		sortedPRs(session)
			.filter((pr) => pr.state === "open" || pr.state === "draft")
			.map((pr) => pr.url),
	);
	return reviewStates.filter((reviewState) => isLocalReview(reviewState.prUrl) || openPRURLs.has(reviewState.prUrl));
}

export type ReviewRunStatus = ReviewRunFacts["status"];

/** Run states the daemon still owns: each one has a time limit and always ends. */
export function reviewRunIsActive(status: ReviewRunStatus | undefined): boolean {
	return status === "queued" || status === "launching" || status === "running" || status === "cancelling";
}

export function reviewerPending(reviewer: { status: ReviewsResponse["rounds"][number]["reviewers"][number]["status"] }): boolean {
	return reviewer.status === "waiting" || reviewer.status === "running";
}

function reviewsHaveActiveRun(data: ReviewsResponse | undefined): boolean {
	if (!data) return false;
	return (
		(data.reviews ?? []).some((review) => review.status === "running" || reviewRunIsActive(review.latestRun?.status)) ||
		(data.runs ?? []).some((run) => reviewRunIsActive(run.status)) ||
		(data.rounds ?? []).some((round) => round.status === "open" && (round.reviewers.some(reviewerPending) || round.plugins.some((plugin) => plugin.status === "running")))
	);
}

export function reviewIsRunning(openReviewStates: PRReviewState[]): boolean {
	return openReviewStates.some((reviewState) => reviewState.status === "running");
}

/** What the review is doing right now, read from the run state alone. */
export type ReviewPhase = "starting" | "reviewing" | "waiting_input" | "stopping";

export function reviewPhase(
	openReviewStates: PRReviewState[],
	reviewerActivityState: ReviewerActivityState | undefined,
	reviewerActivityHarness?: string,
): ReviewPhase | null {
	const running = openReviewStates
		.filter((reviewState) => reviewState.status === "running")
		.map((reviewState) => reviewState.latestRun);
	if (running.length === 0) return null;
	const reviewing = running.filter((run) => run?.status === "running" || run === undefined);
	if (reviewing.length > 0) {
		// The daemon keeps a run alive while its reviewer waits for input, so say
		// so instead of implying it is working. The activity state belongs to
		// one reviewer; another reviewer's running pass must not borrow it.
		const waiting =
			reviewerActivityState === "waiting_input" &&
			Boolean(reviewerActivityHarness) &&
			reviewing.some((run) => run?.harness === reviewerActivityHarness);
		return waiting ? "waiting_input" : "reviewing";
	}
	const statuses = running.map((run) => run?.status);
	if (statuses.some((status) => status === "queued" || status === "launching")) return "starting";
	return "stopping";
}

/**
 * The run behind the phase reviewPhase reports, so the status line names its
 * agent, commit and time: with one PR launching and another waiting for input,
 * the waiting one is the run to show.
 */
export function reviewPhaseRun(
	openReviewStates: PRReviewState[],
	phase: ReviewPhase | null,
	reviewerActivityHarness?: string,
): NonNullable<PRReviewState["latestRun"]> | undefined {
	const running = openReviewStates
		.filter((reviewState) => reviewState.status === "running")
		.flatMap((reviewState) => (reviewState.latestRun ? [reviewState.latestRun] : []));
	if (phase === "waiting_input") return running.find((run) => run.status === "running" && run.harness === reviewerActivityHarness);
	if (phase === "reviewing") return running.find((run) => run.status === "running");
	if (phase === "starting") return running.find((run) => run.status === "queued" || run.status === "launching");
	return running[0];
}

export function reviewRunDisabled(openReviewStates: PRReviewState[], isTriggering: boolean): boolean {
	return (
		isTriggering ||
		openReviewStates.length === 0 ||
		openReviewStates.every((reviewState) => reviewState.status === "ineligible")
	);
}

export function reviewSessionRunAction(reviewStates: PRReviewState[], isTriggering: boolean): string {
	if (isTriggering || reviewStates.some((reviewState) => reviewState.status === "running")) {
		return appI18n.t("inspector.review.reviewing");
	}
	if (reviewStates.some((reviewState) => reviewState.status === "needs_review")) {
		return appI18n.t("inspector.review.runLatest");
	}
	if (reviewStates.some((reviewState) => reviewState.status === "changes_requested" || reviewState.latestRun)) {
		return appI18n.t("inspector.review.rerun");
	}
	return appI18n.t("inspector.review.run");
}

/** The combined verdict of a pull request that only one reviewer looks at. */
export function combinedFromStatus(status: PRReviewState["status"]): PRReviewState["combined"] {
	switch (status) {
		case "running":
			return { state: "reviewing", done: 0, total: 1 };
		case "changes_requested":
			return { state: "changes_requested", done: 1, total: 1 };
		case "up_to_date":
			return { state: "approved", done: 1, total: 1 };
		default:
			return { state: "not_reviewed", done: 0, total: 0 };
	}
}

// Preview-only pins so the reviews section can be seen mid-run and with a verdict
// left behind by an earlier commit — neither follows from a PR's review decision.
const MOCK_RUNNING_PR = 322;
const MOCK_STALE_PR = 324;

function mockReviewsResponse(session: WorkspaceSession): ReviewsResponse {
	const states: PRReviewState[] = sortedPRs(session).map((pr, index) => {
		const targetSha = `demo${pr.number}${index}`;
		const reviewedAt = new Date(Date.now() - (index + 1) * 11 * 60 * 1000).toISOString();
		const latestRun =
			pr.review === "approved" || pr.review === "changes_requested"
				? {
						autoInjectReview: session.autoInjectReview ?? true,
						batchId: `demo-batch-${session.id}`,
						body:
							pr.review === "approved"
								? "Demo review **approved** the README screenshot flow.\n\n- Layout is stable\n- Browser preview opens cleanly"
								: "Demo review found **polish feedback** for the terminal presentation.\n\n- Tighten toolbar density\n- Recheck contrast",
						createdAt: reviewedAt,
						githubReviewId: `${pr.number}01`,
						harness: "codex",
						id: `demo-review-run-${pr.number}`,
						prUrl: pr.url,
						reviewId: `demo-review-${pr.number}`,
						sessionId: session.id,
						status: "completed" as const,
						targetSha,
						triggerSource: "manual" as const,
						verdict: pr.review === "approved" ? "approved" : "changes_requested",
					}
				: undefined;
	const run = (over: Record<string, unknown>) => ({
		autoInjectReview: session.autoInjectReview ?? true,
		batchId: `demo-batch-${session.id}`,
		body: "",
		triggerSource: "manual" as const,
			createdAt: reviewedAt,
			githubReviewId: "",
			harness: "codex",
			id: `demo-review-run-${pr.number}`,
			prUrl: pr.url,
			reviewId: `demo-review-${pr.number}`,
			sessionId: session.id,
			status: "completed" as const,
			targetSha,
			verdict: "",
			...over,
		});
		// A couple of PRs are pinned to states the review decision alone cannot
		// produce, so the preview shows every shape the panel can render.
		if (pr.number === MOCK_RUNNING_PR) {
			return {
				combined: { state: "reviewing", done: 1, total: 4 },
				latestRun: run({ status: "running" as const, id: `demo-review-run-${pr.number}-live` }),
				prNumber: pr.number,
				prUrl: pr.url,
				status: "running",
				targetSha,
				title: mockReviewTitle(pr.number),
			};
		}
		if (pr.number === MOCK_STALE_PR) {
			// Reviewed, then a new commit landed: the verdict is about code that
			// has since changed, so the panel demotes it to "Previous".
			return {
				combined: combinedFromStatus("needs_review"),
				previousRun: run({
					status: "completed",
					verdict: "changes_requested",
					githubReviewId: `${pr.number}09`,
					body: "Demo review asked for a tighter activity sample before the last commit.",
					targetSha: `${targetSha}-old`,
				}),
				prNumber: pr.number,
				prUrl: pr.url,
				status: "needs_review",
				targetSha,
				title: mockReviewTitle(pr.number),
			};
		}
		const status =
			pr.review === "approved"
				? "up_to_date"
				: pr.review === "changes_requested"
					? "changes_requested"
					: pr.state === "draft"
						? "ineligible"
						: "needs_review";
		return {
			combined: combinedFromStatus(status),
			latestRun,
			prNumber: pr.number,
			prUrl: pr.url,
			status,
			targetSha,
			title: mockReviewTitle(pr.number),
		};
	});
	// Earlier passes, so the history control has something to open. Two reviewers
	// on the same PR is the case the control exists for.
	const runs: ReviewRunFacts[] = states.flatMap((state) => {
		const base = {
			autoInjectReview: session.autoInjectReview ?? true,
			batchId: `demo-batch-${session.id}`,
			githubReviewId: "",
			prUrl: state.prUrl,
			triggerSource: "manual" as const,
			reviewId: `demo-review-${state.prNumber}`,
			sessionId: session.id,
			status: "completed" as const,
			targetSha: state.targetSha,
		};
		return [
			...(state.latestRun?.body?.trim() ? [state.latestRun] : []),
			{
				...base,
				id: `demo-hist-${state.prNumber}-a`,
				harness: "codex",
				verdict: "changes_requested",
				body: "Earlier codex pass asked for tests around the discount edge cases.",
				createdAt: new Date(Date.now() - 55 * 60 * 1000).toISOString(),
			},
			{
				...base,
				id: `demo-hist-${state.prNumber}-b`,
				harness: "claude-code",
				verdict: "approved",
				body: "Earlier claude-code pass found nothing blocking.",
				createdAt: new Date(Date.now() - 95 * 60 * 1000).toISOString(),
			},
		];
	});
	return { reviewerHandleId: `${session.id}-reviewer`, reviews: states, runs, activeReviewers: [], ...mockRounds(states) };
}

function mockRounds(states: PRReviewState[]): Pick<ReviewsResponse, "heldFeedback" | "rounds"> {
	const state = states.find((candidate) => candidate.prNumber === MOCK_RUNNING_PR);
	if (!state) return { heldFeedback: [], rounds: [] };
	const at = new Date(Date.now() - 4 * 60 * 1000).toISOString();
	const reviewer = { targetSha: state.targetSha, queuedAt: at, triggerSource: "auto" as const };
	return {
		heldFeedback: [
			{ prUrl: state.prUrl, kind: "ci_failure", text: "unit-tests failed" },
			{ prUrl: state.prUrl, kind: "review_finding", text: "Security: the token is written to the log" },
		],
		rounds: [{
			id: "demo-round",
			prUrl: state.prUrl,
			startedAt: at,
			status: "open",
			targetSha: state.targetSha,
			reviewers: [
				{ ...reviewer, id: "demo-round-security", profileId: "demo-security", name: "Security", harness: "codex", status: "changes_requested" },
				{ ...reviewer, id: "demo-round-built-in", harness: "claude-code", status: "running" },
				{ ...reviewer, id: "demo-round-ui", profileId: "demo-ui-tester", name: "UI tester", harness: "claude-code", status: "waiting", queuePosition: 1 },
			],
			plugins: [{ workflowId: "demo-finish-checks", pluginId: "demo.finish-checks", name: "Finish checks", status: "running", targetSha: state.targetSha, joinedAt: at }],
		}],
	};
}

function mockReviewTitle(prNumber: number): string {
	switch (prNumber) {
		case 319:
			return "Browser preview rail renders inside AO";
		case 320:
			return "Review tab keeps stacked PR rows visible";
		case 321:
			return "Draft child PR waits for parent review";
		case 318:
			return "Terminal polish feedback";
		case 323:
			return "README screenshot assets ready";
		default:
			return `Demo pull request ${prNumber}`;
	}
}
