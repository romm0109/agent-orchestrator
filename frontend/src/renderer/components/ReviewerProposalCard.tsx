import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { reviewersApi, reviewersQueryRoot, useReviewerProposals, type Reviewer, type ReviewerProposal } from "../hooks/useReviewers";
import { agentLabel } from "../lib/agent-options";
import { cn } from "../lib/utils";
import { SettingsSection } from "./settings/SettingsSection";
import { Button } from "./ui/button";

function proposalTitle(t: TFunction, proposal: ReviewerProposal): string {
	const name = proposal.after?.name ?? proposal.before?.name ?? "";
	if (proposal.action === "create") return t("reviewers.request.create", { name });
	if (proposal.action === "update") return t("reviewers.request.update", { name: proposal.before?.name ?? name });
	if (proposal.action === "delete") return t("reviewers.request.delete", { name });
	if (!proposal.enabled) return t("reviewers.request.turnOff", { name });
	return t(proposal.mode === "automatic" ? "reviewers.request.runAutomatic" : "reviewers.request.runOnDemand", { name });
}

type Fact = { key: string; label: string; value: string; before?: string; mono?: boolean };

function reviewerFacts(t: TFunction, reviewer: Reviewer): Fact[] {
	const { capabilities } = reviewer;
	const allowed = [
		capabilities?.liveTesting ? t("reviewers.dialog.liveTestingHint") : "",
		capabilities?.web ? t("reviewers.dialog.webHint") : "",
		capabilities?.mcp ? t("reviewers.dialog.mcpHint") : "",
	].filter(Boolean);
	return [
		{ key: "name", label: t("reviewers.dialog.name"), value: reviewer.name },
		{ key: "agent", label: t("inspector.agent"), value: [agentLabel(reviewer.harness), reviewer.model, reviewer.effort].filter(Boolean).join(" · ") },
		{ key: "instructions", label: t("reviewers.dialog.instructions"), value: reviewer.instructions ?? "" },
		{ key: "commands", label: t("reviewers.permission.commands"), value: capabilities?.commands?.join("\n") ?? "", mono: true },
		{ key: "allowed", label: t("reviewers.dialog.permissions"), value: allowed.join("\n") },
		{ key: "time", label: t("reviewers.dialog.timeLimit"), value: String(reviewer.timeLimitMinutes ?? 60) },
	];
}

function proposalFacts(t: TFunction, proposal: ReviewerProposal): Fact[] {
	const shown = proposal.after ?? proposal.before;
	if (!shown || proposal.action === "delete") return [];
	const scope: Fact = {
		key: "scope",
		label: t("reviewers.request.scope"),
		value: t(shown.projectId ? "reviewers.request.thisProject" : "reviewers.request.everyProject"),
	};
	const facts = reviewerFacts(t, shown);
	if (proposal.action === "update" && proposal.before) {
		const old = new Map(reviewerFacts(t, proposal.before).map((fact) => [fact.key, fact.value]));
		return [scope, ...facts.flatMap((fact) => {
			const before = old.get(fact.key) ?? "";
			return before === fact.value ? [] : [{ ...fact, before, value: fact.value || t("reviewers.request.none") }];
		})];
	}
	const runs = proposal.mode && proposal.action === "create" && shown.projectId
		? [{ key: "runs", label: t("reviewers.runs"), value: t(proposal.mode === "automatic" ? "reviewers.mode.automatic" : "reviewers.mode.onDemand") }]
		: [];
	return [scope, ...runs, ...facts.filter((fact) => fact.value !== "" && fact.key !== "name")];
}

export function ReviewerProposalCard({ proposal, hostId, className }: { proposal: ReviewerProposal; hostId?: string; className?: string }) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const answer = useMutation({
		mutationFn: (approve: boolean) => reviewersApi.answer(proposal.id, approve, hostId),
		onSettled: () => queryClient.invalidateQueries({ queryKey: reviewersQueryRoot }),
	});
	return (
		<div role="group" aria-label={t("reviewers.request.label")} data-reviewer-proposal={proposal.id} className={cn("flex flex-col gap-3 text-sm", className)}>
			<div className="flex flex-col gap-0.5">
				<p className="break-words font-medium text-foreground">{proposalTitle(t, proposal)}</p>
				<p className="text-xs leading-snug text-muted-foreground">{t("reviewers.request.asked")}</p>
			</div>
			<dl className="flex max-h-64 flex-col gap-2 overflow-y-auto text-xs">
				{proposalFacts(t, proposal).map((fact) => (
					<div key={fact.key} className="grid grid-cols-3 gap-2">
						<dt className="text-muted-foreground">{fact.label}</dt>
						<dd className={cn("col-span-2 min-w-0 whitespace-pre-wrap break-words text-foreground", fact.mono && "font-mono")}>
							{fact.before ? <span className="block text-muted-foreground line-through">{fact.before}</span> : null}
							{fact.value}
						</dd>
					</div>
				))}
			</dl>
			{answer.error ? <p role="alert" className="text-xs leading-snug text-destructive">{answer.error.message}</p> : null}
			<div className="flex items-center justify-end gap-2">
				<Button type="button" variant="secondary" size="sm" disabled={answer.isPending} onClick={() => answer.mutate(false)}>
					{t("chat.connectorProposal.decline")}
				</Button>
				<Button type="button" variant="accent" size="sm" loading={answer.isPending && answer.variables} loadingLabel={t("reviewers.dialog.saving")} disabled={answer.isPending} onClick={() => answer.mutate(true)}>
					{t("chat.connectorProposal.approve")}
				</Button>
			</div>
		</div>
	);
}

export function ReviewerProposalDock({ sessionId, hostId }: { sessionId: string; hostId?: string }) {
	const proposal = useReviewerProposals(hostId).data?.find((pending) => pending.sessionId === sessionId);
	if (!proposal) return null;
	return (
		<ReviewerProposalCard
			key={proposal.id}
			proposal={proposal}
			hostId={hostId}
			className="animate-in fade-in-0 slide-in-from-bottom-1 duration-moderate mb-2 rounded-(--radius-chat-composer) border border-border-strong bg-surface p-3 shadow-sm"
		/>
	);
}

export function PendingReviewerRequests({ projectId, hostId }: { projectId?: string; hostId?: string }) {
	const { t } = useTranslation();
	const proposals = (useReviewerProposals(hostId).data ?? []).filter((proposal) => !projectId || proposal.projectId === projectId);
	if (proposals.length === 0) return null;
	return (
		<SettingsSection title={t("reviewers.request.waiting")} grouped>
			{proposals.map((proposal) => (
				<div key={proposal.id} className="settings-content-row"><ReviewerProposalCard hostId={hostId} proposal={proposal} /></div>
			))}
		</SettingsSection>
	);
}
