import type { Mission } from "../hooks/useMissions";
import type { MessageKey } from "../i18n/messages";

export type MissionColumn = "suggested" | "todo" | "in_progress" | "done";
export type MissionAction = "dismiss" | "remove" | "add" | "start" | "startAgain" | "take" | "done" | "reopen";

export const missionColumns: { id: MissionColumn; label: MessageKey; hint: MessageKey; tone: string }[] = [
	{ id: "suggested", label: "missions.column.suggested", hint: "missions.empty.suggested", tone: "text-status-needs-you" },
	{ id: "todo", label: "missions.column.todo", hint: "missions.empty.todo", tone: "text-status-in-review" },
	{ id: "in_progress", label: "missions.column.inProgress", hint: "missions.empty.inProgress", tone: "text-status-working" },
	{ id: "done", label: "missions.column.done", hint: "missions.empty.done", tone: "text-success" },
];

const isWorkerDone = (state: Mission["workers"][number]["state"]) => state === "ready" || state === "merged";

export function missionStatus(mission: Mission): { label: MessageKey; values?: Record<string, number>; tone: string; working?: boolean } {
	const mine = mission.assignee === "me";
	switch (mission.state) {
		case "suggested":
			return { label: "missions.status.needsOk", tone: "text-status-needs-you" };
		case "todo":
			return { label: mine ? "missions.status.waitingForYou" : "missions.status.notStarted", tone: "text-muted-foreground" };
		case "done":
		case "dismissed":
			return { label: "missions.status.done", tone: "text-success" };
		case "in_progress":
			break;
	}
	if (mine) return { label: "missions.status.yours", tone: "text-status-working" };
	switch (mission.progress) {
		case "ready":
			return { label: "missions.status.ready", tone: "text-status-ready" };
		case "needs_you":
			return { label: "missions.status.needsYou", tone: "text-status-needs-you" };
		case "stopped":
			return { label: "missions.status.stopped", tone: "text-status-exited" };
		case "working":
		case undefined:
			break;
	}
	const workers = mission.workers.filter((worker) => worker.state !== "ended");
	if (workers.length < 2) return { label: "missions.status.working", tone: "text-status-working", working: true };
	return { label: "missions.status.workersDone", values: { done: workers.filter((worker) => isWorkerDone(worker.state)).length, total: workers.length }, tone: "text-status-working", working: true };
}

/** The buttons on a card, the main one last. */
export function missionActions(mission: Mission): MissionAction[] {
	const mine = mission.assignee === "me";
	switch (mission.state) {
		case "suggested":
			return ["dismiss", "add"];
		case "todo":
			return mine ? ["done"] : ["start"];
		case "in_progress":
			if (mine || mission.progress === "ready") return ["done"];
			return mission.progress === "stopped" ? ["done", "startAgain"] : [];
		default:
			return [];
	}
}

/** What dropping a card on a column does, or nothing when it can't go there. */
export function missionDrop(mission: Mission, column: MissionColumn): MissionAction | "reorder" | undefined {
	if (column === mission.state) return column === "done" ? undefined : "reorder";
	switch (column) {
		case "todo":
			return mission.state === "suggested" ? "add" : mission.state === "done" ? "reopen" : undefined;
		case "in_progress":
			if (mission.state === "done") return undefined;
			return mission.assignee === "me" ? "take" : "start";
		case "done":
			return mission.assignee === "me" || missionActions(mission).includes("done") ? "done" : undefined;
		default:
			return undefined;
	}
}

/** The missions with one dropped on another, and the one it now sits above. */
export function reorderMissions(missions: Mission[], movedId: string, overId: string): { missions: Mission[]; beforeId: string } {
	const from = missions.findIndex((mission) => mission.id === movedId);
	const over = missions.findIndex((mission) => mission.id === overId);
	const moved = missions[from];
	if (!moved || over < 0 || from === over) return { missions, beforeId: missions[from + 1]?.id ?? "" };
	const next = missions.filter((mission) => mission.id !== movedId);
	next.splice(over, 0, moved);
	return { missions: next, beforeId: next[over + 1]?.id ?? "" };
}
