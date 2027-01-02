import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2, Plus } from "@/components/app-icons";
import type { components } from "../../api/schema";
import { useAgentReadinessQuery, useEnsureAgentReadiness } from "../hooks/useAgentReadinessQuery";
import { reviewersApi, reviewersQueryRoot, reviewerSummary, useProjectReviewers, type Reviewer, type ReviewerMode } from "../hooks/useReviewers";
import { workspaceQueryKeyForHost } from "../hooks/useWorkspaceQuery";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";
import { workerDefaultReviewer } from "../lib/reviewer-harnesses";
import { useUiStore } from "../stores/ui-store";
import { AgentAvatar } from "./AgentAvatar";
import { InstructionsField } from "./ProjectInstructionsSettings";
import type { ProjectSettingsSaveState } from "./ProjectSettingsForm";
import { ReviewerPicker } from "./ReviewerPicker";
import { PendingReviewerRequests } from "./ReviewerProposalCard";
import { ReviewerActions } from "./settings/ReviewerActions";
import { ReviewerDialog, ReviewerModeMenu } from "./settings/ReviewerDialog";
import { SettingsRow } from "./settings/SettingsRow";
import { SettingsSaveFooter } from "./settings/SettingsSaveFooter";
import { SettingsSection } from "./settings/SettingsSection";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Switch } from "./ui/switch";

type Project = components["schemas"]["Project"];
type ProjectConfig = components["schemas"]["ProjectConfig"];
type Draft = { maxReviewers: string; maxWorkers: string; liveTestInstructions: string };

const draftOf = (config: ProjectConfig | undefined): Draft => ({
	maxReviewers: config?.maxReviewers ? String(config.maxReviewers) : "",
	maxWorkers: config?.maxWorkers ? String(config.maxWorkers) : "",
	liveTestInstructions: config?.liveTestInstructions ?? "",
});
const sameDraft = (a: Draft, b: Draft) => a.maxReviewers === b.maxReviewers && a.maxWorkers === b.maxWorkers && a.liveTestInstructions.trim() === b.liveTestInstructions.trim();
const validLimit = (text: string) => text === "" || (/^\d+$/.test(text) && Number.isSafeInteger(Number(text)) && Number(text) > 0);

const projectKey = (projectId: string, hostId?: string) => (hostId ? ["project", hostId, projectId] : ["project", projectId]);

export async function readProject(projectId: string, hostId?: string): Promise<Project> {
	const { data, error } = await clientForSessionHost(hostId).GET("/api/v1/projects/{id}", { params: { path: { id: projectId } } });
	if (error || data?.status !== "ok") throw apiErrorException(error);
	return data.project as Project;
}

export async function changeConfig(projectId: string, change: (config: ProjectConfig) => ProjectConfig, hostId?: string): Promise<void> {
	const latest = await readProject(projectId, hostId);
	const { error } = await clientForSessionHost(hostId).PUT("/api/v1/projects/{id}", {
		params: { path: { id: projectId } },
		body: { displayName: latest.name, config: change(latest.config ?? {}) },
	});
	if (error) throw apiErrorException(error);
}

export function ProjectReviewersSettings({ projectId, hostId, onSaveState }: { projectId: string; hostId?: string; onSaveState?: (state: ProjectSettingsSaveState) => void }) {
	const project = useQuery({ queryKey: projectKey(projectId, hostId), queryFn: () => readProject(projectId, hostId) });
	return (
		<div className="flex flex-1 flex-col gap-(--size-settings-section-gap)">
			<PendingReviewerRequests hostId={hostId} projectId={projectId} />
			<ProjectReviewerLists hostId={hostId} projectId={projectId} config={project.data?.config} />
			{project.data ? (
				<ReviewLimitsForm key={projectId} hostId={hostId} projectId={projectId} initial={draftOf(project.data.config)} onSaveState={onSaveState} />
			) : project.error ? (
				<p role="alert" className="px-(--settings-row-inset) text-sm text-error">{project.error.message}</p>
			) : null}
		</div>
	);
}

export function useRefreshProject(projectId: string, hostId?: string) {
	const queryClient = useQueryClient();
	return () => Promise.all([
		queryClient.invalidateQueries({ queryKey: reviewersQueryRoot }),
		queryClient.invalidateQueries({ queryKey: projectKey(projectId, hostId) }),
		queryClient.invalidateQueries({ queryKey: hostId ? ["project-config", hostId, projectId] : ["project-config", projectId] }),
		queryClient.invalidateQueries({ queryKey: workspaceQueryKeyForHost(hostId) }),
	]);
}

function ProjectReviewerLists({ projectId, hostId, config }: { projectId: string; hostId?: string; config?: ProjectConfig }) {
	const { t } = useTranslation();
	const query = useProjectReviewers(projectId, { hostId });
	const agents = useAgentReadinessQuery(true, hostId);
	useEnsureAgentReadiness({ hostId });
	const openGlobalSettings = useUiStore((state) => state.openGlobalSettings);
	const refresh = useRefreshProject(projectId, hostId);
	const [editing, setEditing] = useState<Reviewer | "new" | null>(null);
	const use = useMutation({
		mutationFn: ({ id, enabled, mode }: { id: string; enabled: boolean; mode: ReviewerMode }) => reviewersApi.setForProject(projectId, id, enabled, mode, hostId),
		onSettled: refresh,
	});
	const builtIn = useMutation({
		mutationFn: (change: (config: ProjectConfig) => ProjectConfig) => changeConfig(projectId, change, hostId),
		onSettled: refresh,
	});
	const error = use.error ?? builtIn.error;

	if (query.isLoading) {
		return <p className="flex items-center gap-2 px-(--settings-row-inset) text-caption text-settings-muted"><Loader2 className="size-icon-xs animate-spin" aria-hidden="true" /> {t("reviewers.loading")}</p>;
	}
	if (!query.data) return <p role="alert" className="px-(--settings-row-inset) text-sm text-error">{query.error?.message}</p>;
	const own = query.data.reviewers.filter(({ reviewer }) => reviewer.projectId);
	const global = query.data.reviewers.filter(({ reviewer }) => !reviewer.projectId);
	const saved = config?.reviewers?.[0];
	const agentConfig = saved?.agentConfig;

	return (
		<>
			<SettingsSection
				title={t("reviewers.project.title")}
				description={t("reviewers.project.description")}
				grouped
				action={(
					<Button type="button" variant="ghost" size="sm" onClick={() => setEditing("new")}>
						<Plus aria-hidden="true" />
						{t("reviewers.add")}
					</Button>
				)}
			>
				<div role="list" className="divide-y divide-border">
					<SettingsRow
						role="listitem"
						leading={<AgentAvatar provider={query.data.builtIn.harness} className="size-7" decorative />}
						label={t("reviewers.builtIn")}
						description={t("reviewers.builtInDescription")}
					>
						<div className="flex min-w-0 items-center gap-2">
							<ReviewerPicker
								ariaLabel={t("inspector.selectReviewerAgent")}
								agents={agents.data?.agents}
								defaultHarness={workerDefaultReviewer(config?.worker?.agent ?? "", config?.dockerMode) ?? query.data.builtIn.harness}
								value={saved?.harness ?? ""}
								model={agentConfig?.model ?? ""}
								mode={agentConfig?.mode ?? ""}
								effort={agentConfig?.effort ?? ""}
								projectId={projectId}
								hostId={hostId}
								disabled={!config || builtIn.isPending}
								onAgentChange={(harness) => builtIn.mutate((current) => ({
									...current,
									reviewers: harness ? [{ harness }, ...(current.reviewers ?? []).slice(1)] : undefined,
								}))}
								onConfigChange={(next) => builtIn.mutate((current) => ({
									...current,
									reviewers: [
										{
											...current.reviewers?.[0],
											harness: current.reviewers?.[0]?.harness ?? query.data.builtIn.harness,
											agentConfig: { ...current.reviewers?.[0]?.agentConfig, model: next.model, mode: next.mode, effort: next.effort },
										},
										...(current.reviewers ?? []).slice(1),
									],
								}))}
							/>
							<ReviewerModeMenu
								label={t("reviewers.runsNamed", { name: t("reviewers.builtIn") })}
								disabled={!config || builtIn.isPending}
								value={query.data.builtIn.mode}
								onChange={(mode) => builtIn.mutate((current) => ({ ...current, autoReview: mode === "automatic" }))}
							/>
						</div>
					</SettingsRow>
					{own.map(({ reviewer, mode }) => (
						<SettingsRow
							key={reviewer.id}
							role="listitem"
							leading={<AgentAvatar provider={reviewer.harness} className="size-7" decorative />}
							label={reviewer.name}
							description={reviewerSummary(t, reviewer)}
						>
							<div className="flex items-center gap-2">
								<ReviewerModeMenu label={t("reviewers.runsNamed", { name: reviewer.name })} disabled={use.isPending} value={mode} onChange={(next) => use.mutate({ id: reviewer.id, enabled: true, mode: next })} />
								<ReviewerActions hostId={hostId} reviewer={reviewer} onEdit={() => setEditing(reviewer)} />
							</div>
						</SettingsRow>
					))}
				</div>
			</SettingsSection>
			<SettingsSection
				title={t("reviewers.global.title")}
				grouped
				action={<Button type="button" variant="ghost" size="sm" onClick={() => openGlobalSettings("reviewers", { hostId, preserveProject: true })}>{t("reviewers.global.manage")}</Button>}
			>
				{global.length === 0 ? (
					<div className="settings-row-bar text-caption text-settings-muted">{t("reviewers.emptyGlobal")}</div>
				) : (
					<div role="list" className="divide-y divide-border">
						{global.map(({ reviewer, enabled, mode }) => (
							<SettingsRow
								key={reviewer.id}
								role="listitem"
								leading={<AgentAvatar provider={reviewer.harness} className="size-7" decorative />}
								label={reviewer.name}
								description={reviewerSummary(t, reviewer)}
							>
								<div className="flex items-center gap-2">
									{enabled ? <ReviewerModeMenu label={t("reviewers.runsNamed", { name: reviewer.name })} disabled={use.isPending} value={mode} onChange={(next) => use.mutate({ id: reviewer.id, enabled: true, mode: next })} /> : null}
									<Switch
										aria-label={t("reviewers.global.useAria", { name: reviewer.name })}
										checked={enabled}
										disabled={use.isPending}
										onCheckedChange={(next) => use.mutate({ id: reviewer.id, enabled: next, mode })}
									/>
								</div>
							</SettingsRow>
						))}
					</div>
				)}
			</SettingsSection>
			{error ? <p role="alert" className="px-(--settings-row-inset) text-caption text-error">{error.message}</p> : null}
			{editing ? <ReviewerDialog hostId={hostId} projectId={projectId} reviewer={editing === "new" ? undefined : editing} onClose={() => setEditing(null)} /> : null}
		</>
	);
}

function ReviewLimitsForm({ projectId, hostId, initial, onSaveState }: { projectId: string; hostId?: string; initial: Draft; onSaveState?: (state: ProjectSettingsSaveState) => void }) {
	const { t } = useTranslation();
	const refresh = useRefreshProject(projectId, hostId);
	const [draft, setDraft] = useState(initial);
	const [saved, setSaved] = useState(initial);
	const [savedOnce, setSavedOnce] = useState(false);
	const upstream = useRef(initial);
	const dirty = !sameDraft(draft, saved);
	const valid = validLimit(draft.maxReviewers) && validLimit(draft.maxWorkers);
	const save = useMutation({
		mutationFn: (values: Draft) => changeConfig(projectId, (config) => ({
			...config,
			maxReviewers: values.maxReviewers ? Number(values.maxReviewers) : undefined,
			maxWorkers: values.maxWorkers ? Number(values.maxWorkers) : undefined,
			liveTestInstructions: values.liveTestInstructions.trim() || undefined,
		}), hostId),
		onSuccess: (_data, values) => {
			setSaved(values);
			setSavedOnce(true);
			void refresh();
		},
	});
	const { error, isError, isPending } = save;

	useEffect(() => {
		if (dirty || isPending || sameDraft(upstream.current, initial)) return;
		upstream.current = initial;
		setSaved(initial);
		setDraft(initial);
	}, [dirty, initial, isPending]);

	useEffect(() => {
		onSaveState?.({
			phase: isPending ? "saving" : isError ? "failed" : savedOnce && !dirty ? "saved" : "idle",
			dirty,
			unsaveable: dirty && !valid,
			requestPending: isPending,
			error: error?.message,
		});
	}, [dirty, error, isError, isPending, onSaveState, savedOnce, valid]);
	useEffect(() => () => onSaveState?.({ phase: "idle" }), [onSaveState]);

	const update = (change: Partial<Draft>) => {
		setDraft((current) => ({ ...current, ...change }));
		if (isError) save.reset();
	};
	const limit = (field: "maxReviewers" | "maxWorkers", label: string, description: string) => (
		<SettingsRow label={<label htmlFor={`project-${field}`}>{label}</label>} description={description}>
			<Input
				id={`project-${field}`}
				inputMode="numeric"
				className="w-28 text-right"
				placeholder={t("reviewers.limits.unlimited")}
				aria-invalid={!validLimit(draft[field])}
				disabled={isPending}
				value={draft[field]}
				onChange={(event) => update({ [field]: event.target.value.trim() })}
			/>
		</SettingsRow>
	);

	return (
		<form
			id="project-settings-form"
			className="flex flex-1 shrink-0 flex-col gap-(--size-settings-section-gap)"
			onSubmit={(event) => {
				event.preventDefault();
				if (dirty && valid && !isPending) save.mutate(draft);
			}}
		>
			<SettingsSection title={t("reviewers.limits.title")} description={t("reviewers.limits.description")} grouped>
				{limit("maxReviewers", t("reviewers.limits.reviewers"), t("reviewers.limits.reviewersHint"))}
				{limit("maxWorkers", t("reviewers.limits.workers"), t("reviewers.limits.workersHint"))}
			</SettingsSection>
			<InstructionsField htmlFor="projectLiveTestInstructions" label={t("reviewers.liveTest.title")} hint={<p>{t("reviewers.liveTest.hint")}</p>}>
				<textarea
					id="projectLiveTestInstructions"
					className="settings-field-control min-h-32 w-full px-4 py-3 text-sm"
					disabled={isPending}
					placeholder={t("reviewers.liveTest.placeholder")}
					value={draft.liveTestInstructions}
					onChange={(event) => update({ liveTestInstructions: event.target.value })}
				/>
			</InstructionsField>
			<div className="flex-1" />
			<SettingsSaveFooter dirty={dirty && valid} disabled={isPending} error={valid ? error?.message : t("reviewers.limits.invalid")} />
		</form>
	);
}
