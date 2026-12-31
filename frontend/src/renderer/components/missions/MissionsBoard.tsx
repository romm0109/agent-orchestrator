import { useState, type DragEvent, type ReactNode, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "@tanstack/react-router";
import { Plus } from "@/components/app-icons";
import { useMissions, useMissionsApi, type Mission, type NewMission } from "../../hooks/useMissions";
import type { ProjectOrchestratorAction } from "../../hooks/useProjectOrchestratorAction";
import { boardSearchTokens } from "../../lib/board-search";
import { missionColumns, missionDrop, reorderMissions, type MissionAction, type MissionColumn } from "../../lib/missions";
import { sessionNavigateTarget } from "../../lib/navigate-to-session";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import { PageTopbar } from "../PageTopbar";
import { ToolbarSearch } from "../PageToolbar";
import { ProjectBoardActions } from "../ProjectBoardActions";
import { Button } from "../ui/button";
import { Tabs, TabsList, TabsTrigger } from "../ui/tabs";
import { MissionCard } from "./MissionCard";
import { MissionDetailDialog, MissionFormDialog } from "./MissionDialogs";

type Whose = "all" | Mission["assignee"];

const NEXT_STATE = { add: "todo", dismiss: "dismissed", done: "done", remove: "dismissed", reopen: "todo", take: "in_progress" } as const;

export function MissionsBoard({ actions, hostId, lead, projectId, searchInputRef }: {
	actions: ProjectOrchestratorAction;
	hostId?: string;
	lead: ReactNode;
	projectId: string;
	searchInputRef: RefObject<HTMLInputElement | null>;
}) {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const query = useMissions(projectId, hostId);
	const api = useMissionsApi(projectId, hostId);
	const [whose, setWhose] = useState<Whose>("all");
	const [search, setSearch] = useState("");
	const [form, setForm] = useState<{ mission?: Mission }>();
	const [openId, setOpenId] = useState<string>();
	const [busy, setBusy] = useState<ReadonlySet<string>>(new Set());
	const [dragId, setDragId] = useState<string>();
	const [over, setOver] = useState<MissionColumn>();

	const missions = query.data ?? [];
	const words = boardSearchTokens(search);
	const shown = missions.filter((mission) => {
		const text = `${mission.title} ${mission.details ?? ""}`.toLowerCase();
		return (whose === "all" || mission.assignee === whose) && words.every((word) => text.includes(word));
	});
	const openCount = (assignee: Mission["assignee"]) => missions.filter((mission) => mission.assignee === assignee && mission.state !== "done").length;
	const opened = missions.find((mission) => mission.id === openId);
	const dragged = missions.find((mission) => mission.id === dragId);

	const fail = (cause: unknown) => useUiStore.getState().showGlobalToast(t("missions.failed"), cause instanceof Error ? cause.message : String(cause), "error");
	const track = async (id: string, work: () => Promise<unknown>) => {
		setBusy((now) => new Set(now).add(id));
		try {
			await work();
			return true;
		} catch (cause) {
			fail(cause);
			return false;
		} finally {
			setBusy((now) => {
				const next = new Set(now);
				next.delete(id);
				return next;
			});
		}
	};
	const announceStart = () =>
		useUiStore.getState().showGlobalToast(t("missions.started"), undefined, { tone: "success", action: { label: t("missions.seeOnBoard"), run: () => useUiStore.getState().setBoardView("sessions") } });

	const act = async (mission: Mission, action: MissionAction) => {
		setOpenId(undefined);
		if (action === "start" || action === "startAgain") {
			if (await track(mission.id, () => api.start(mission.id))) announceStart();
			return;
		}
		const ok = await track(mission.id, () => api.update(mission.id, { state: NEXT_STATE[action] }));
		if (ok && (action === "dismiss" || action === "remove")) {
			useUiStore.getState().showGlobalToast(t(action === "dismiss" ? "missions.dismissed" : "missions.removed"), mission.title, {
				action: { label: t("missions.undo"), run: () => void track(mission.id, () => api.update(mission.id, { state: mission.state })) },
			});
		}
	};
	const save = async (draft: NewMission, start: boolean) => {
		const editing = form?.mission;
		if (editing) {
			await api.update(editing.id, editing.state === "in_progress" ? { title: draft.title, details: draft.details } : draft);
			return;
		}
		const added = await api.add(draft);
		setSearch("");
		if (whose !== "all") setWhose(added.assignee);
		if (start && (await track(added.id, () => api.start(added.id)))) announceStart();
	};

	const drop = (event: DragEvent, column: MissionColumn) => {
		const move = dragged && missionDrop(dragged, column);
		setDragId(undefined);
		setOver(undefined);
		if (!dragged || !move) return;
		event.preventDefault();
		if (move !== "reorder") {
			void act(dragged, move);
			return;
		}
		const overId = (event.target as Element).closest("[data-mission-id]")?.getAttribute("data-mission-id");
		if (!overId || overId === dragged.id) return;
		const next = reorderMissions(missions, dragged.id, overId);
		api.show(next.missions);
		void track(dragged.id, () => api.update(dragged.id, { beforeId: next.beforeId }));
	};

	const newMission = (
		<Button aria-label={t("missions.form.new")} data-priority="primary" onClick={() => setForm({})} size="sm" type="button">
			<Plus aria-hidden="true" className="size-icon-sm" />
			<span data-compact-label="">{t("missions.mission")}</span>
		</Button>
	);
	return (
		<div className="relative flex h-full min-h-0 flex-col bg-background text-foreground" data-project-id={projectId} data-testid="missions-board">
			<PageTopbar
				actions={
					<>
						<Tabs onValueChange={(value) => setWhose(value as Whose)} value={whose}>
							<TabsList aria-label={t("missions.whose")} variant="segmented">
								<TabsTrigger value="all">{t("missions.all")}</TabsTrigger>
								<TabsTrigger value="agents">{t("missions.forAgents")} <span className="tabular-nums text-passive @max-3xl/workspace-topbar:hidden">{openCount("agents")}</span></TabsTrigger>
								<TabsTrigger value="me">{t("missions.forMe")} <span className="tabular-nums text-passive @max-3xl/workspace-topbar:hidden">{openCount("me")}</span></TabsTrigger>
							</TabsList>
						</Tabs>
						<div className="flex w-56 @max-3xl/workspace-topbar:w-32 @max-3xl/workspace-topbar:**:data-[slot=toolbar-search-shortcut]:hidden"><ToolbarSearch inputRef={searchInputRef} label={t("missions.search")} onQueryChange={setSearch} persistent query={search} shortcut="find-in-chat" /></div>
						<ProjectBoardActions actions={actions} placement="header" primary={newMission} />
					</>
				}
				lead={lead}
			/>
			{query.isError && !query.data ? (
				<div className="flex flex-col items-center gap-2 py-10 text-center">
					<p className="text-control text-muted-foreground" role="alert">{t("missions.loadFailed")}</p>
					<Button onClick={() => void query.refetch()} size="sm" type="button" variant="secondary">{t("missions.retry")}</Button>
				</div>
			) : (
				<div className="board-horizontal-scrollbar scrollbar-none min-h-0 flex-1 overflow-x-auto overflow-y-hidden">
					<div className="grid h-full min-w-5xl grid-cols-4 gap-3 px-3.5 pb-3.5 pt-1 xl:min-w-0">
						{missionColumns.map((column) => {
							const cards = shown.filter((mission) => mission.state === column.id);
							if (column.id === "done") cards.sort((left, right) => (right.doneAt ?? "").localeCompare(left.doneAt ?? ""));
							const accepts = dragged ? missionDrop(dragged, column.id) : undefined;
							return (
								<section
									aria-label={t(column.label)}
									className={cn("flex min-w-0 flex-col overflow-hidden rounded-(--radius-board-column) bg-panel", over === column.id && accepts && accepts !== "reorder" && "ring-2 ring-inset ring-primary")}
									data-column={column.id}
									key={column.id}
									onDragLeave={(event) => {
										if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setOver(undefined);
									}}
									onDragOver={(event) => {
										if (!accepts) return;
										event.preventDefault();
										setOver(column.id);
									}}
									onDrop={(event) => drop(event, column.id)}
								>
									<div className={cn("flex h-14 shrink-0 items-center gap-2.5 px-4.5", column.tone)}>
										<span aria-hidden="true" className="size-(--size-swatch) rounded-full bg-current" />
										<h2 className="text-subtitle font-bold">{t(column.label)}</h2>
										<span className="ml-auto text-subtitle font-bold leading-none tabular-nums">{cards.length}</span>
									</div>
									<div className="scrollbar-none flex min-h-0 flex-1 flex-col gap-2.5 overflow-y-auto px-2.5 pb-2.5">
										{cards.map((mission) => (
											<MissionCard
												busy={busy.has(mission.id)}
												dragging={dragId === mission.id}
												key={mission.id}
												mission={mission}
												onAction={(action) => void act(mission, action)}
												onDragEnd={() => {
													setDragId(undefined);
													setOver(undefined);
												}}
												onDragStart={(event) => {
													event.dataTransfer.effectAllowed = "move";
													event.dataTransfer.setData("text/plain", mission.title);
													setDragId(mission.id);
												}}
												onOpen={() => setOpenId(mission.id)}
											/>
										))}
										{cards.length === 0 && query.data ? (
											<p className="px-3 py-5 text-center text-control leading-relaxed text-passive">{t(words.length > 0 ? "missions.noMatches" : column.hint)}</p>
										) : null}
									</div>
								</section>
							);
						})}
					</div>
				</div>
			)}
			{form ? <MissionFormDialog assignee={whose === "me" ? "me" : "agents"} mission={form.mission} onClose={() => setForm(undefined)} onSave={save} /> : null}
			{opened && !form ? (
				<MissionDetailDialog
					busy={busy.has(opened.id)}
					mission={opened}
					onAction={(action) => void act(opened, action)}
					onClose={() => setOpenId(undefined)}
					onEdit={() => {
						setOpenId(undefined);
						setForm({ mission: opened });
					}}
					onOpenWorker={(sessionId) => void navigate(sessionNavigateTarget(projectId, sessionId, hostId))}
				/>
			) : null}
		</div>
	);
}
