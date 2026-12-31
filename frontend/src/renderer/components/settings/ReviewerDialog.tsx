import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useAgentReadinessQuery, useEnsureAgentReadiness } from "../../hooks/useAgentReadinessQuery";
import { reviewersApi, reviewersQueryRoot, useReviewerCapabilities, type Reviewer, type ReviewerMode, type ReviewerSettings } from "../../hooks/useReviewers";
import { agentLabel } from "../../lib/agent-options";
import { cn } from "../../lib/utils";
import { ReviewerPicker } from "../ReviewerPicker";
import { reviewerTrustWarning } from "../ReviewerSelect";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../ui/dialog";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Textarea } from "../ui/textarea";
import { SettingsOptionMenu } from "./SettingsOptionMenu";

const DEFAULT_AGENT = "claude-code";
const DEFAULT_TIME_LIMIT = 60;
const MAX_TIME_LIMIT = 1440;

type Harness = ReviewerSettings["harness"];
type Permission = "commands" | "liveTesting" | "web" | "mcp";

const permissions: Permission[] = ["commands", "liveTesting", "web", "mcp"];

const commandLines = (text: string) => text.split("\n").map((line) => line.trim()).filter(Boolean);

function PermissionRow({ checked, disabled, hint, label, onChange, problem, children }: {
	checked: boolean;
	disabled: boolean;
	hint: string;
	label: string;
	onChange: (checked: boolean) => void;
	problem?: string;
	children?: ReactNode;
}) {
	const id = useId();
	return (
		<div className="flex flex-col gap-2 px-3 py-2.5">
			<div className="flex items-start gap-2.5">
				<Checkbox id={id} className="mt-0.5" checked={checked} disabled={disabled} aria-labelledby={`${id}-label`} aria-describedby={`${id}-hint`} onCheckedChange={(next) => onChange(next === true)} />
				<Label htmlFor={id} className="mt-0.5 block min-w-0 flex-1">
					<span id={`${id}-label`} className={cn("mb-1 block", disabled && "text-settings-muted")}>{label}</span>
					<span id={`${id}-hint`} className={cn("block text-pretty text-caption font-normal leading-4", checked && problem ? "text-error" : "text-settings-muted")}>{problem ?? hint}</span>
				</Label>
			</div>
			{children}
		</div>
	);
}

export function ReviewerDialog({ reviewer, projectId, hostId, onClose }: {
	reviewer?: Reviewer;
	projectId?: string;
	hostId?: string;
	onClose: () => void;
}) {
	const { t } = useTranslation();
	const ids = useId();
	const queryClient = useQueryClient();
	const agents = useAgentReadinessQuery(true, hostId);
	useEnsureAgentReadiness({ hostId });
	const support = useReviewerCapabilities(hostId);
	const [name, setName] = useState(reviewer?.name ?? "");
	const [instructions, setInstructions] = useState(reviewer?.instructions ?? "");
	const [harness, setHarness] = useState<Harness>(reviewer?.harness ?? DEFAULT_AGENT);
	const [model, setModel] = useState(reviewer?.model ?? "");
	const [effort, setEffort] = useState(reviewer?.effort ?? "");
	const [mode, setMode] = useState<ReviewerMode>("on_demand");
	const [timeLimit, setTimeLimit] = useState(String(reviewer?.timeLimitMinutes ?? DEFAULT_TIME_LIMIT));
	const [commands, setCommands] = useState(reviewer?.capabilities?.commands?.join("\n") ?? "");
	const [chosen, setChosen] = useState<ReadonlySet<Permission>>(() => new Set(permissions.filter((permission) =>
		permission === "commands" ? Boolean(reviewer?.capabilities?.commands?.length) : reviewer?.capabilities?.[permission] === true)));

	const agentSupport = support.data?.find((entry) => entry.harness === harness);
	const unavailable = (permission: Permission): string | undefined => {
		if (support.isPending) return undefined;
		const status = agentSupport?.[permission];
		return status?.supported ? undefined : status?.reason || t("reviewers.dialog.unsupported", { agent: agentLabel(harness) });
	};
	const hints: Record<Permission, string> = {
		commands: t("reviewers.dialog.commandsHint"),
		liveTesting: t("reviewers.dialog.liveTestingHint"),
		web: t("reviewers.dialog.webHint"),
		mcp: t("reviewers.dialog.mcpHint"),
	};
	const labels: Record<Permission, string> = {
		commands: t("reviewers.permission.commands"),
		liveTesting: t("reviewers.permission.liveTesting"),
		web: t("reviewers.permission.web"),
		mcp: t("reviewers.permission.mcp"),
	};

	const minutes = Number(timeLimit);
	const validTime = Number.isInteger(minutes) && minutes >= 1 && minutes <= MAX_TIME_LIMIT;
	const listed = commandLines(commands);
	const conflict = [...chosen].some((permission) => unavailable(permission) !== undefined);
	const ready = name.trim() !== "" && validTime && !conflict && (!chosen.has("commands") || listed.length > 0) && !(chosen.size > 0 && support.isPending);
	const trustWarning = reviewerTrustWarning(harness);

	const save = useMutation({
		mutationFn: async () => {
			const settings: ReviewerSettings = {
				name: name.trim(),
				instructions: instructions.trim() || undefined,
				harness,
				model: model || undefined,
				effort: effort || undefined,
				timeLimitMinutes: minutes,
				capabilities: {
					...(chosen.has("commands") ? { commands: listed } : {}),
					...(chosen.has("liveTesting") ? { liveTesting: true } : {}),
					...(chosen.has("web") ? { web: true } : {}),
					...(chosen.has("mcp") ? { mcp: true } : {}),
				},
			};
			if (reviewer) await reviewersApi.update(reviewer.id, settings, hostId);
			else await reviewersApi.create(settings, projectId, mode, hostId);
		},
		onSuccess: () => {
			void queryClient.invalidateQueries({ queryKey: reviewersQueryRoot });
			onClose();
		},
	});

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !save.isPending) onClose(); }}>
			<DialogContent className="max-h-11/12" showCloseButton={false} data-reviewer-dialog aria-describedby={undefined}>
				<DialogHeader>
					<DialogTitle>
						{reviewer ? t("reviewers.dialog.editTitle", { name: reviewer.name }) : projectId ? t("reviewers.dialog.addProjectTitle") : t("reviewers.dialog.addGlobalTitle")}
					</DialogTitle>
				</DialogHeader>
				<form
					className="flex min-h-0 flex-col gap-4"
					onSubmit={(event) => {
						event.preventDefault();
						event.stopPropagation();
						if (ready && !save.isPending) save.mutate();
					}}
				>
					<div className="settings-thin-scrollbar -mx-1 grid auto-rows-max grid-cols-1 content-start gap-4 overflow-y-auto px-1">
						<div className="flex flex-col gap-1.5">
							<Label htmlFor={`${ids}-name`}>{t("reviewers.dialog.name")}</Label>
							<Input id={`${ids}-name`} autoFocus={!reviewer} maxLength={80} value={name} placeholder={t("reviewers.dialog.namePlaceholder")} onChange={(event) => setName(event.target.value)} />
						</div>
						<div className="flex flex-col gap-1.5">
							<Label htmlFor={`${ids}-instructions`}>{t("reviewers.dialog.instructions")}</Label>
							<Textarea id={`${ids}-instructions`} rows={5} value={instructions} placeholder={t("reviewers.dialog.instructionsPlaceholder")} onChange={(event) => setInstructions(event.target.value)} />
							<p className="text-caption leading-4 text-settings-muted">{t("reviewers.dialog.instructionsHint")}</p>
						</div>
						<div className="settings-grouped-rows flex flex-col divide-y divide-border">
							<div className="flex items-center justify-between gap-3 px-3 py-2">
								<span className="text-sm text-settings-label">{t("inspector.agent")}</span>
								<ReviewerPicker
									ariaLabel={t("inspector.selectReviewerAgent")}
									agents={agents.data?.agents}
									defaultHarness={DEFAULT_AGENT}
									value={harness}
									model={model}
									mode=""
									effort={effort}
									projectId={projectId ?? ""}
									onAgentChange={(next) => {
										setHarness((next || DEFAULT_AGENT) as Harness);
										setModel("");
										setEffort("");
									}}
									onConfigChange={(next) => {
										setModel(next.model ?? "");
										setEffort(next.effort ?? "");
									}}
								/>
							</div>
							{projectId && !reviewer ? (
								<div className="flex items-center justify-between gap-3 px-3 py-2">
									<span className="text-sm text-settings-label">{t("reviewers.runs")}</span>
									<ReviewerModeMenu label={t("reviewers.runs")} value={mode} onChange={setMode} />
								</div>
							) : null}
							<div className="flex items-center justify-between gap-3 px-3 py-2">
								<Label htmlFor={`${ids}-time`}>{t("reviewers.dialog.timeLimit")}</Label>
								<Input id={`${ids}-time`} type="number" min={1} max={MAX_TIME_LIMIT} step={1} className="w-24 text-right" aria-invalid={!validTime} value={timeLimit} onChange={(event) => setTimeLimit(event.target.value)} />
							</div>
						</div>
						{trustWarning ? <p className="text-caption leading-4 text-warning">{trustWarning}</p> : null}
						<fieldset className="flex min-w-0 flex-col gap-1.5">
							<legend className="mb-1.5 text-sm leading-none font-medium">{t("reviewers.dialog.permissions")}</legend>
							<p className="text-caption leading-4 text-settings-muted">{t("reviewers.dialog.permissionsHint")}</p>
							<div className="settings-grouped-rows flex flex-col divide-y divide-border">
								{permissions.map((permission) => {
									const checked = chosen.has(permission);
									const problem = unavailable(permission);
									return (
										<PermissionRow
											key={permission}
											checked={checked}
											disabled={!checked && (problem !== undefined || support.isPending)}
											hint={hints[permission]}
											label={labels[permission]}
											problem={problem}
											onChange={(next) => setChosen((current) => {
												const out = new Set(current);
												if (next) out.add(permission);
												else out.delete(permission);
												return out;
											})}
										>
											{permission === "commands" && checked ? (
												<Textarea
													rows={3}
													spellCheck={false}
													className="min-h-16"
													aria-label={t("reviewers.dialog.commandList")}
													placeholder="npm test"
													value={commands}
													onChange={(event) => setCommands(event.target.value)}
												/>
											) : null}
										</PermissionRow>
									);
								})}
							</div>
						</fieldset>
						{conflict ? <p role="alert" className="text-caption leading-4 text-error">{t("reviewers.dialog.conflict", { agent: agentLabel(harness) })}</p> : null}
						{support.error ? <p role="alert" className="text-caption leading-4 text-error">{support.error.message}</p> : null}
						{save.error ? <p role="alert" className="text-caption leading-4 text-error">{save.error.message}</p> : null}
					</div>
					<div className="flex justify-end gap-2">
						<Button type="button" variant="secondary" disabled={save.isPending} onClick={onClose}>{t("confirm.cancel")}</Button>
						<Button type="submit" variant="primary" loading={save.isPending} loadingLabel={t("reviewers.dialog.saving")} disabled={!ready}>
							{reviewer ? t("settings.project.saveChanges") : t("reviewers.dialog.create")}
						</Button>
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}

export function ReviewerModeMenu({ disabled, label, onChange, value }: { disabled?: boolean; label: string; onChange: (mode: ReviewerMode) => void; value: ReviewerMode }) {
	const { t } = useTranslation();
	return (
		<SettingsOptionMenu<ReviewerMode>
			aria-label={label}
			disabled={disabled}
			value={value}
			onChange={onChange}
			options={[
				{ value: "on_demand", label: t("reviewers.mode.onDemand") },
				{ value: "automatic", label: t("reviewers.mode.automatic") },
			]}
		/>
	);
}
