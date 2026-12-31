import { useId, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Mission, NewMission } from "../../hooks/useMissions";
import { missionActions, missionStatus, type MissionAction } from "../../lib/missions";
import { getDisplayStatusLabel } from "@aoagents/product-ui";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "../ui/dialog";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Pressable } from "../ui/pressable";
import { RadioGroup, RadioGroupItem } from "../ui/radio-group";
import { Textarea } from "../ui/textarea";
import { MissionButtons, MissionStatusLabel } from "./MissionCard";

const MAX_TITLE = 200;

export function MissionFormDialog({ assignee, mission, onClose, onSave }: {
	assignee: Mission["assignee"];
	mission?: Mission;
	onClose: () => void;
	onSave: (mission: NewMission, start: boolean) => Promise<void>;
}) {
	const { t } = useTranslation();
	const id = useId();
	const [title, setTitle] = useState(mission?.title ?? "");
	const [details, setDetails] = useState(mission?.details ?? "");
	const [who, setWho] = useState(mission?.assignee ?? assignee);
	const [saving, setSaving] = useState<"save" | "start">();
	const [error, setError] = useState<string>();
	const heading = t(mission ? "missions.form.edit" : "missions.form.new");
	const canStart = !mission && who === "agents";
	const canSave = title.trim() !== "" && !saving;

	const save = async (start: boolean) => {
		if (!canSave) return;
		setSaving(start ? "start" : "save");
		setError(undefined);
		try {
			await onSave({ title: title.trim(), details: details.trim(), assignee: who }, start);
			onClose();
		} catch (cause) {
			setError(cause instanceof Error ? cause.message : String(cause));
			setSaving(undefined);
		}
	};

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !saving) onClose(); }}>
			<DialogContent aria-describedby={undefined} className="max-h-svh overflow-y-auto" showCloseButton={false}>
				<form
					className="flex flex-col gap-4"
					onSubmit={(event: FormEvent) => {
						event.preventDefault();
						void save(false);
					}}
				>
					<DialogTitle>{heading}</DialogTitle>
					<div className="flex flex-col gap-4">
						<div className="flex flex-col gap-1.5">
							<Label htmlFor={`${id}-title`}>{t("missions.form.title")}</Label>
							<Input autoComplete="off" autoFocus id={`${id}-title`} maxLength={MAX_TITLE} onChange={(event) => setTitle(event.target.value)} placeholder={t("missions.form.titleExample")} required value={title} />
						</div>
						<div className="flex flex-col gap-1.5">
							<Label htmlFor={`${id}-details`}>{t("missions.form.details")}</Label>
							<Textarea id={`${id}-details`} onChange={(event) => setDetails(event.target.value)} rows={4} value={details} />
						</div>
						{mission?.state === "in_progress" ? null : (
							<RadioGroup aria-label={t("missions.who")} className="grid-cols-2" onValueChange={(value) => setWho(value as Mission["assignee"])} value={who}>
								{(["agents", "me"] as const).map((value) => (
									<label className={cn("flex min-w-0 items-start gap-2.5 rounded-(--radius-control) border p-3", who === value ? "border-primary" : "border-border hover:bg-interactive-hover")} htmlFor={`${id}-${value}`} key={value}>
										<RadioGroupItem className="mt-0.5" id={`${id}-${value}`} value={value} />
										<span className="flex min-w-0 flex-col gap-0.5">
											<span className="text-sm text-foreground">{t(value === "me" ? "missions.forMe" : "missions.forAgents")}</span>
											<span className="text-caption text-muted-foreground">{t(value === "me" ? "missions.form.forMeHint" : "missions.form.forAgentsHint")}</span>
										</span>
									</label>
								))}
							</RadioGroup>
						)}
						{error ? <p className="text-xs text-destructive" role="alert">{error}</p> : null}
					</div>
					<div className="flex flex-wrap items-center justify-end gap-2">
						<Button disabled={Boolean(saving)} onClick={onClose} type="button" variant="secondary">{t("confirm.cancel")}</Button>
						<Button disabled={!canSave} loading={saving === "save"} type="submit" variant={canStart ? "secondary" : "primary"}>{t(mission ? "missions.form.save" : "missions.form.addToTodo")}</Button>
						{canStart ? <Button disabled={!canSave} loading={saving === "start"} onClick={() => void save(true)} type="button">{t("missions.form.addAndStart")}</Button> : null}
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}

function Fact({ children, label }: { children: ReactNode; label: string }) {
	return (
		<div className="flex gap-3 text-sm">
			<dt className="w-28 shrink-0 text-muted-foreground">{label}</dt>
			<dd className="min-w-0 flex-1 break-words text-foreground">{children}</dd>
		</div>
	);
}

export function MissionDetailDialog({ busy, mission, onAction, onClose, onEdit, onOpenWorker }: {
	busy: boolean;
	mission: Mission;
	onAction: (action: MissionAction) => void;
	onClose: () => void;
	onEdit: () => void;
	onOpenWorker: (sessionId: string) => void;
}) {
	const { t } = useTranslation();
	const extra: MissionAction[] = mission.state === "todo" ? ["remove"] : mission.state === "done" ? ["reopen"] : [];
	return (
		<Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
			<DialogContent {...(mission.details ? {} : { "aria-describedby": undefined })} className="max-h-svh overflow-y-auto">
				<div className="flex flex-col gap-1 pr-8">
					<DialogTitle className="break-words">{mission.title}</DialogTitle>
					<div className={missionStatus(mission).tone}><MissionStatusLabel mission={mission} /></div>
				</div>
				<div className="flex flex-col gap-4">
					{mission.details ? <DialogDescription className="whitespace-pre-wrap break-words">{mission.details}</DialogDescription> : null}
					<dl className="flex flex-col gap-2">
						<Fact label={t("missions.who")}>{t(mission.assignee === "me" ? "missions.me" : "missions.agents")}</Fact>
						<Fact label={t("missions.createdBy")}>{t(mission.createdBy === "user" ? "missions.me" : "shell.orchestrator")}</Fact>
						{mission.reason ? <Fact label={t("missions.why")}>{mission.reason}</Fact> : null}
					</dl>
					{mission.workers.length > 0 ? (
						<ul aria-label={t("missions.workers")} className="flex flex-col gap-1.5">
							{mission.workers.map((worker) => (
								<li key={worker.sessionId}>
									<Pressable className="flex w-full items-center gap-3 rounded-(--radius-control) bg-board-card px-3 py-2 text-sm text-foreground hover:bg-board-card-hover focus-visible:ring-2 focus-visible:ring-ring" onClick={() => onOpenWorker(worker.sessionId)}>
										<span className="min-w-0 flex-1 truncate">{worker.title}</span>
										<span className="shrink-0 text-caption text-muted-foreground">{getDisplayStatusLabel(worker.status, (key, values) => t(key as never, values))}</span>
									</Pressable>
								</li>
							))}
						</ul>
					) : null}
				</div>
				<div className="flex flex-wrap items-center justify-end gap-2">
					{mission.state === "done" ? null : <Button className="mr-auto" onClick={onEdit} type="button" variant="quiet">{t("missions.action.edit")}</Button>}
					<MissionButtons actions={[...extra, ...missionActions(mission)]} busy={busy} mission={mission} onAction={onAction} size="default" />
				</div>
			</DialogContent>
		</Dialog>
	);
}
