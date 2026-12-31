import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2, Plus } from "@/components/app-icons";
import { reviewerSummary, useGlobalReviewers, type Reviewer } from "../../hooks/useReviewers";
import { AgentAvatar } from "../AgentAvatar";
import { EmptyState } from "../EmptyState";
import { PendingReviewerRequests } from "../ReviewerProposalCard";
import { Button } from "../ui/button";
import { ReviewerActions } from "./ReviewerActions";
import { ReviewerDialog } from "./ReviewerDialog";
import { SettingsHostOffline, useSettingsHost } from "./SettingsHost";
import { SettingsRow } from "./SettingsRow";
import { SettingsSection } from "./SettingsSection";

export function ReviewersSection({ titleHidden, hostId: initialHostId }: { titleHidden?: boolean; hostId?: string }) {
	const { t } = useTranslation();
	const { hostId, isOffline, menu } = useSettingsHost(initialHostId);
	const query = useGlobalReviewers(hostId, !isOffline);
	const [editing, setEditing] = useState<Reviewer | "new" | null>(null);
	const reviewers = query.data ?? [];
	return (
		<div className="flex flex-col gap-(--size-settings-section-gap)">
			{isOffline ? null : <PendingReviewerRequests hostId={hostId} />}
			<SettingsSection
				title={t("settings.reviewers")}
				titleHidden={titleHidden}
				sectionId="reviewers"
				grouped
				action={(
					<>
						{menu}
						<Button disabled={isOffline} type="button" variant="ghost" size="sm" onClick={() => setEditing("new")}>
							<Plus aria-hidden="true" />
							{t("reviewers.add")}
						</Button>
					</>
				)}
			>
				{isOffline ? <SettingsHostOffline /> : query.isLoading ? (
					<div className="settings-row-bar text-caption text-settings-muted">
						<span className="flex items-center gap-2"><Loader2 className="size-icon-xs animate-spin" aria-hidden="true" /> {t("reviewers.loading")}</span>
					</div>
				) : query.error && !query.data ? (
					<div className="settings-row-bar text-caption text-error" role="alert">{query.error.message}</div>
				) : reviewers.length === 0 ? (
					<EmptyState className="px-6 py-8" size="panel" title={t("reviewers.emptyGlobal")} description={t("reviewers.emptyGlobalBody")} />
				) : (
					<div role="list" className="divide-y divide-border">
						{reviewers.map((reviewer) => (
							<SettingsRow
								key={reviewer.id}
								role="listitem"
								leading={<AgentAvatar provider={reviewer.harness} className="size-7" decorative />}
								label={reviewer.name}
								description={reviewerSummary(t, reviewer)}
							>
								<ReviewerActions hostId={hostId} reviewer={reviewer} onEdit={() => setEditing(reviewer)} />
							</SettingsRow>
						))}
					</div>
				)}
			</SettingsSection>
			<p className="px-(--settings-row-inset) text-control leading-4 text-settings-muted">{t("reviewers.globalNote")}</p>
			{editing ? <ReviewerDialog hostId={hostId} reviewer={editing === "new" ? undefined : editing} onClose={() => setEditing(null)} /> : null}
		</div>
	);
}
