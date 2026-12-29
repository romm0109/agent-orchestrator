import { InspectorSection } from "@aoagents/product-ui";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { useLocalReview, type LocalReview, type LocalReviewComment } from "../../hooks/useLocalReview";
import { apiErrorMessage } from "../../lib/api-client";
import { sessionUiKey } from "../../lib/hosts";
import { cn } from "../../lib/utils";
import { useLocalReviewStore } from "../../stores/local-review-store";
import type { WorkspaceSession } from "../../types/workspace";
import { Button } from "../ui/button";

const SETTLED_AFTER_MS = 20_000;
const PUBLISH_WAIT_MS = 60_000;

const idleFor = (session: WorkspaceSession, ms: number) => session.activity?.state === "idle" && Date.now() - Date.parse(session.activity.lastActivityAt) > ms;

/** The worker is opening the pull request, until it has stopped for a while without one. */
export const isPublishing = (local: LocalReview | undefined, session: WorkspaceSession) => Boolean(local?.publishing) && !idleFor(session, PUBLISH_WAIT_MS);

export const isOpenComment = (comment: LocalReviewComment) => comment.state === "not_sent" || comment.state === "sent" || comment.state === "changed";

export function localReviewText(t: TFunction, local: LocalReview, comments: readonly LocalReviewComment[], session: WorkspaceSession, unsentReviewer = 0): { title: string; body: string } {
	if (local.changes.length > 0 && local.changes.every((change) => change.pullRequestUrl)) return { title: t("localReview.state.published"), body: t("localReview.state.publishedBody") };
	if (local.publishing && !isPublishing(local, session)) return { title: t("localReview.state.notPublished"), body: t("localReview.state.notPublishedBody") };
	if (local.publishing) return { title: t("localReview.state.publishing"), body: t("localReview.state.publishingBody") };
	const automatic = session.autoReviewEnabled === true;
	switch (local.state) {
		case "no_changes":
			return { title: t("localReview.state.noChanges"), body: t("localReview.state.noChangesBody") };
		case "not_reviewed":
			return { title: t("localReview.state.notReviewed"), body: t(automatic ? "localReview.state.notReviewedAuto" : "localReview.state.notReviewedManual") };
		case "reviewing":
			return { title: t("localReview.state.reviewing"), body: t("localReview.state.reviewingBody") };
		case "incomplete":
			return { title: t("localReview.state.incomplete"), body: t("localReview.state.incompleteBody") };
		case "stuck":
			return { title: t("localReview.state.stuck"), body: t("localReview.state.stuckBody", { count: local.limit }) };
		case "approved":
			return { title: t("localReview.state.approved"), body: t(local.opensPullRequest ? "localReview.state.approvedOpens" : "localReview.state.approvedBody") };
		case "changes_requested": {
			if (unsentReviewer > 0) return { title: t("localReview.state.unsent", { count: unsentReviewer }), body: t("localReview.state.unsentBody") };
			if (comments.some((comment) => comment.state === "sent") && idleFor(session, SETTLED_AFTER_MS)) return { title: t("localReview.state.unfixed", { count: comments.filter(isOpenComment).length }), body: t("localReview.state.unfixedBody") };
			return { title: t("localReview.state.fixing", { count: comments.filter(isOpenComment).length }), body: t(automatic ? "localReview.state.fixingBody" : "localReview.state.fixingBodyManual") };
		}
	}
}

/** Where the worker's local review stands, with the way to its screen. */
export function LocalReviewSummary({ hostId, session }: { hostId?: string; session: WorkspaceSession }) {
	const { t } = useTranslation();
	const { error, local, retry } = useLocalReview(session, hostId);
	if (!local) return null;
	const unsent = session.autoInjectReview === false ? local.comments.filter((comment) => comment.state === "not_sent").length : 0;
	const { body, title } = localReviewText(t, local, local.comments, session, unsent);
	return (
		<InspectorSection surface={false} title={t("localReview.title")}>
			<div className="flex min-w-0 flex-col gap-2" data-local-review-state={local.state}>
				<div className="flex min-w-0 flex-col gap-0.5" role="status">
					<p className={cn("text-sm font-medium", local.state === "stuck" || local.state === "incomplete" ? "text-warning" : "text-foreground")}>{title}</p>
					<p className="text-xs leading-normal text-muted-foreground">{body}</p>
				</div>
				{error ? <div className="flex items-center gap-2 text-xs text-error" role="alert"><span className="min-w-0 flex-1">{apiErrorMessage(error, t("inspector.reviewRequestFailed"))}</span><Button onClick={retry} size="xs" variant="secondary">{t("files.retry")}</Button></div> : null}
				<Button className="w-full" disabled={local.state === "no_changes"} onClick={() => useLocalReviewStore.getState().open(sessionUiKey(session.id, hostId))} size="sm" variant="primary">{t("localReview.open")}</Button>
			</div>
		</InspectorSection>
	);
}
