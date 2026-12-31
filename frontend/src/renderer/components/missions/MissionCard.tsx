import type { DragEvent } from "react";
import { useTranslation } from "react-i18next";
import { Check, LoaderCircle, User } from "@/components/app-icons";
import type { Mission } from "../../hooks/useMissions";
import type { MessageKey } from "../../i18n/messages";
import { missionActions, missionStatus, type MissionAction } from "../../lib/missions";
import { formatRelativeTime } from "../../lib/usage-format";
import { cn } from "../../lib/utils";
import { OrchestratorIcon } from "../icons";
import { Button } from "../ui/button";
import { Pressable } from "../ui/pressable";

export const missionActionLabel: Record<MissionAction, MessageKey> = {
	add: "missions.action.add",
	dismiss: "missions.action.dismiss",
	done: "missions.action.done",
	remove: "missions.action.remove",
	reopen: "missions.action.reopen",
	start: "missions.action.start",
	startAgain: "missions.action.startAgain",
	take: "missions.action.start",
};

export function MissionButtons({ actions, busy, mission, onAction, size = "xs" }: {
	actions: MissionAction[];
	busy: boolean;
	mission: Mission;
	onAction: (action: MissionAction) => void;
	size?: "xs" | "default";
}) {
	const { t } = useTranslation();
	return actions.map((action, index) => (
		<Button
			aria-label={size === "xs" ? t("missions.action.on", { action: t(missionActionLabel[action]), title: mission.title }) : undefined}
			className={size === "xs" ? "relative z-10" : undefined}
			disabled={busy}
			key={action}
			onClick={() => onAction(action)}
			size={size}
			type="button"
			variant={action === "dismiss" || action === "remove" || action === "reopen" ? "quiet" : index === actions.length - 1 && action !== "add" ? "primary" : "secondary"}
		>
			{t(missionActionLabel[action])}
		</Button>
	));
}

export function MissionStatusLabel({ mission }: { mission: Mission }) {
	const { t } = useTranslation();
	const status = missionStatus(mission);
	return (
		<span className="inline-flex min-w-0 items-center gap-1 text-caption font-medium">
			{status.working ? <span aria-hidden="true" className="block size-icon-xs shrink-0 animate-spin motion-reduce:animate-none"><LoaderCircle className="size-full" /></span> : null}
			{mission.state === "done" ? <Check aria-hidden="true" className="size-icon-sm shrink-0" /> : null}
			<span className="truncate">{t(status.label, status.values)}</span>
		</span>
	);
}

export function MissionCard({ busy, dragging, mission, onAction, onDragEnd, onDragStart, onOpen }: {
	busy: boolean;
	dragging: boolean;
	mission: Mission;
	onAction: (action: MissionAction) => void;
	onDragEnd: () => void;
	onDragStart: (event: DragEvent) => void;
	onOpen: () => void;
}) {
	const { i18n, t } = useTranslation();
	const mine = mission.assignee === "me";
	const actions = missionActions(mission);
	return (
		<div
			className={cn("group relative w-full shrink-0 overflow-hidden rounded-(--radius-board-card) border border-transparent bg-board-card hover:bg-board-card-hover has-[:focus-visible]:border-ring", dragging && "opacity-50")}
			data-mission-id={mission.id}
			data-testid="mission-card"
			draggable={!busy}
			onDragEnd={onDragEnd}
			onDragStart={onDragStart}
		>
			<Pressable aria-label={mission.title} className="absolute inset-0" onClick={onOpen} />
			<div className="flex flex-col items-start gap-2 px-3.5 pb-2.5 pt-2.5">
				<div className="line-clamp-3 text-label font-semibold leading-tight tracking-tight text-foreground">{mission.title}</div>
				<span className={cn("inline-flex items-center gap-1.5 text-caption", mine ? "rounded-full bg-primary/20 px-2 py-0.5 font-medium text-foreground" : "text-muted-foreground")} data-mission-assignee={mission.assignee}>
					{mine ? <User aria-hidden="true" className="size-icon-xs" /> : <OrchestratorIcon aria-hidden="true" className="size-icon-sm" />}
					{t(mine ? "missions.forMe" : "missions.forAgents")}
				</span>
			</div>
			<div className={cn("board-card-strip flex min-h-10 min-w-0 items-center gap-2 py-1.5 pl-3.5 pr-2", missionStatus(mission).tone)}>
				<span className="flex min-w-0 flex-1"><MissionStatusLabel mission={mission} /></span>
				<span className="flex shrink-0 items-center gap-1">
					<MissionButtons actions={actions} busy={busy} mission={mission} onAction={onAction} />
					{mission.state === "done" && mission.doneAt ? <span className="pr-1.5 text-caption tabular-nums text-muted-foreground">{formatRelativeTime(mission.doneAt, new Date(), i18n.language)}</span> : null}
				</span>
			</div>
		</div>
	);
}
