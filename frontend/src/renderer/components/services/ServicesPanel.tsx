import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Plus } from "@/components/app-icons";
import { useLocalServices, useLocalServicesApi, type LocalClone, type LocalNeed, type LocalService, type LocalSource, type RunLocalServices } from "../../hooks/useLocalServices";
import { apiErrorCode } from "../../lib/api-client";
import { useSendToSessionWorker } from "../../hooks/useSendToSessionWorker";
import { useSessionBrowserLink } from "../../hooks/useSessionBrowserLink";
import type { WorkspaceSession } from "../../types/workspace";
import { ConfirmDialog } from "../ConfirmDialog";
import { EmptyState } from "../EmptyState";
import { Button } from "../ui/button";
import { NeedsPrompt } from "./NeedsPrompt";
import { ServiceCard, type ServiceActions } from "./ServiceCard";
import { ServiceDetail } from "./ServiceDetail";
import { ServiceForm } from "./ServiceForm";
import { problemReason, problemTitle, shortFolder, sourceName } from "./service-text";
import { TargetPicker, type PickedTarget } from "./TargetPicker";

type Shown = { kind: "list" } | { kind: "add" } | { kind: "service"; id: string; tab: "logs" | "settings" };
type Question = { request: RunLocalServices; needs: LocalNeed[]; target?: LocalSource };

const ALL = "all";
const isUp = (service: LocalService) => service.state === "running" || service.state === "starting" || service.state === "not_answering";

/** The code every folder holds, or the one task some of them hold. */
function shownSource(clones: LocalClone[]): LocalSource | undefined {
	const held = clones.filter((clone) => clone.git).map((clone) => clone.now);
	const task = held.find((source) => source.sessionId);
	if (task) return held.every((source) => !source.sessionId || source.sessionId === task.sessionId) ? task : undefined;
	return held.length > 0 && held.every((source) => source.branch && source.branch === held[0].branch) ? held[0] : undefined;
}

export function ServicesPanel({ session, isActive, hostId }: { session: WorkspaceSession; isActive: boolean; hostId?: string }) {
	const { t } = useTranslation();
	const projectId = session.workspaceId;
	const query = useLocalServices(projectId, isActive, hostId);
	const api = useLocalServicesApi(projectId, hostId);
	const send = useSendToSessionWorker(session, hostId);
	const openInBrowserTab = useSessionBrowserLink(session);
	const [shown, setShown] = useState<Shown>({ kind: "list" });
	const [question, setQuestion] = useState<Question>();
	const [stopping, setStopping] = useState<LocalService>();
	const [note, setNote] = useState<string>();
	const [error, setError] = useState<string>();
	const [working, setWorking] = useState<string[]>([]);
	const busy = working.includes(ALL);
	const [asked, setAsked] = useState<ReadonlySet<string>>(new Set());
	const [askedToSetUp, setAskedToSetUp] = useState(false);

	const services = query.data?.services ?? [];
	const clones = query.data?.clones ?? [];

	const attempt = async (action: () => Promise<unknown>, on: string[] = [ALL]) => {
		setWorking((before) => [...before, ...on]);
		setError(undefined);
		setNote(undefined);
		try {
			await action();
		} catch (cause) {
			if (apiErrorCode(cause) === "CHAT_CONTROLLER_NOT_READY") setError(t("services.notRunning"));
			else setError(cause instanceof Error ? cause.message : String(cause));
		} finally {
			setWorking((before) => {
				const left = [...before];
				for (const id of on) left.splice(left.indexOf(id), 1);
				return left;
			});
		}
	};

	const run = (request: RunLocalServices, target?: LocalSource) =>
		attempt(async () => {
			const result = await api.run(request);
			setAsked(new Set());
			if (result.needs.length > 0) {
				setQuestion({ request, needs: result.needs, target });
				setShown({ kind: "list" });
				return;
			}
			setQuestion((open) => {
				const ids = request.serviceIds;
				return ids && open?.request.serviceIds?.every((id) => !ids.includes(id)) ? open : undefined;
			});
			if (target && result.unchanged.length > 0) {
				const names = services.filter((service) => result.unchanged.includes(service.id)).map((service) => service.name);
				setNote(t("services.keepTheirs", { names: names.join(", "), target: sourceName(target, t) }));
			}
		}, request.serviceIds);

	const agree = () => {
		if (!question) return;
		const kinds = new Set(question.needs.map((need) => need.kind));
		void run(
			{
				...question.request,
				putAside: question.request.putAside || kinds.has("unfinished") || undefined,
				evenIfWorker: question.request.evenIfWorker || kinds.has("worker") || undefined,
				stopOther: question.request.stopOther || kinds.has("address") || undefined,
				allow: [...(question.request.allow ?? []), ...question.needs.flatMap((need) => (need.allow ? [need.allow] : []))],
			},
			question.target,
		);
	};

	const actions: ServiceActions = {
		busy: (id) => busy || working.includes(id),
		run: (request, serviceIds, picked) => void run({ ...request, serviceIds }, picked?.source),
		stop: (service) => {
			if (service.state === "outside") setStopping(service);
			else void attempt(() => api.stop({ serviceIds: [service.id] }), [service.id]);
		},
		cancel: (service) => void attempt(() => api.cancel([service.id]), [service.id]),
		putBack: (id) => void attempt(() => api.putBack(id)),
		askToFix: (service, clone) =>
			void attempt(async () => {
				const problem = service.problem ?? clone?.switch?.problem;
				if (!problem) return;
				await send(
					t("services.fixMessage", {
						name: service.name,
						target: sourceName(clone?.now, t),
						problem: `${problemTitle(problem, t)}. ${problemReason(problem, service, t)}`,
						folder: shortFolder(service.folder),
						command: service.command,
						lines: problem.lines.join("\n"),
					}),
					t("services.sendFailed"),
				);
				setAsked((before) => new Set(before).add(service.id));
			}, [service.id]),
		asked,
		open: (service, tab) => setShown({ kind: "service", id: service.id, tab }),
	};

	const confirmStop = (
		<ConfirmDialog
			busy={busy}
			confirmLabel={t("services.stop")}
			description={
				stopping?.outside?.folder
					? t("services.startedOutsideFrom", { folder: shortFolder(stopping.outside.folder), branch: sourceName(stopping.outside.source, t) })
					: t("services.startedOutside")
			}
			destructive
			initialFocus="cancel"
			open={stopping !== undefined}
			title={t("services.stopOutsideTitle", { port: stopping?.port })}
			onConfirm={() =>
				void attempt(async () => {
					if (stopping) await api.stop({ serviceIds: [stopping.id], outside: true });
				}).then(() => setStopping(undefined))
			}
			onOpenChange={(open) => (open ? undefined : setStopping(undefined))}
		/>
	);
	const errorLine = error ? (
		<p className="text-xs text-destructive" role="alert">
			{error}
		</p>
	) : null;

	const opened = shown.kind === "service" ? services.find((service) => service.id === shown.id) : undefined;
	if (shown.kind === "service" && opened) {
		return (
			<div className="flex h-full min-h-0 flex-col">
				{errorLine ? <div className="px-3 pt-3">{errorLine}</div> : null}
				<div className="min-h-0 flex-1">
					<ServiceDetail
						actions={actions}
						api={api}
						hostId={hostId}
						isActive={isActive}
						projectId={projectId}
						service={opened}
						tab={shown.tab}
						onBack={() => setShown({ kind: "list" })}
						onTab={(tab) => setShown({ ...shown, tab })}
					/>
				</div>
				{confirmStop}
			</div>
		);
	}

	if (shown.kind === "add") {
		return (
			<div className="flex h-full flex-col gap-3 overflow-y-auto p-3">
				<div className="flex items-center gap-2">
					<Button aria-label={t("services.back")} size="icon-sm" variant="quiet" onClick={() => setShown({ kind: "list" })}>
						<ArrowLeft aria-hidden="true" />
					</Button>
					<h2 className="text-sm font-medium text-foreground">{t("services.addTitle")}</h2>
				</div>
				<ServiceForm api={api} hostId={hostId} onCancel={() => setShown({ kind: "list" })} onDone={() => setShown({ kind: "list" })} />
			</div>
		);
	}

	if (!query.data) {
		return (
			<div className="p-4 text-xs text-muted-foreground">
				{query.isError ? (
					<div className="flex flex-col items-start gap-2">
						<p className="text-destructive">{query.error.message}</p>
						<Button size="sm" variant="secondary" onClick={() => void query.refetch()}>
							{t("services.tryAgain")}
						</Button>
					</div>
				) : (
					t("services.loading")
				)}
			</div>
		);
	}

	if (services.length === 0) {
		return (
			<div className="flex h-full flex-col justify-center overflow-y-auto p-6">
				<EmptyState
					actions={
						<>
							<Button size="sm" onClick={() => setShown({ kind: "add" })}>
								{t("services.addTitle")}
							</Button>
							<Button
								disabled={askedToSetUp || busy}
								size="sm"
								variant="secondary"
								onClick={() =>
									void attempt(async () => {
										await send(t("services.setUpMessage"), t("services.sendFailed"));
										setAskedToSetUp(true);
									})
								}
							>
								{askedToSetUp ? t("services.askedToFix") : t("services.askToSetUp")}
							</Button>
						</>
					}
					description={t("services.emptyDescription")}
					drawing
					size="panel"
					title={t("services.emptyTitle")}
				>
					{errorLine}
				</EmptyState>
			</div>
		);
	}

	const folders = new Set(question?.needs.map((need) => need.folder));
	const askedIn = question && folders.size === 1 ? services.find((service) => service.clone === question.needs[0].folder || service.id === question.needs[0].serviceId)?.id : undefined;
	const prompt = question ? (
		<NeedsPrompt busy={question.request.serviceIds?.some(actions.busy) ?? busy} needs={question.needs} target={question.target} onAgree={agree} onDecline={() => setQuestion(undefined)} />
	) : null;
	const idle = services.filter((service) => service.state === "stopped" || service.state === "failed");
	const pickAll = (picked: PickedTarget) => void run(picked.request, picked.source);

	return (
		<div className="flex h-full flex-col gap-3 overflow-y-auto p-3" data-testid="services-panel">
			<div className="flex items-center gap-2">
				<span className="shrink-0 text-xs text-muted-foreground">{t("services.run")}</span>
				<TargetPicker disabled={busy} hostId={hostId} label={t("services.pick.all")} placeholder={t("services.pick.choose")} projectId={projectId} value={shownSource(clones)} onPick={pickAll} />
				<span className="ml-auto flex shrink-0 items-center gap-1">
					<Button size="sm" variant="quiet" onClick={() => setShown({ kind: "add" })}>
						<Plus aria-hidden="true" />
						{t("services.add")}
					</Button>
					{idle.length > 0 ? (
						<Button disabled={busy} size="sm" variant="secondary" onClick={() => void run({ serviceIds: idle.map((service) => service.id) })}>
							{t("services.startAll")}
						</Button>
					) : null}
					{services.some(isUp) ? (
						<Button disabled={busy} size="sm" variant="secondary" onClick={() => void attempt(() => api.stop({}))}>
							{t("services.stopAll")}
						</Button>
					) : null}
				</span>
			</div>
			{errorLine}
			{note ? <p className="text-xs text-muted-foreground">{note}</p> : null}
			{askedIn ? null : prompt}
			<ul className="flex flex-col gap-2">
				{services.map((service) => {
					const clone = clones.find((candidate) => candidate.folder === service.clone);
					return (
						<ServiceCard
							openAddress={hostId ? openInBrowserTab : undefined}
							actions={actions}
							clone={clone}
							hostId={hostId}
							key={service.id}
							projectId={projectId}
							service={service}
							shared={services.filter((other) => other.id !== service.id && other.clone === service.clone && clone?.switch?.serviceIds.includes(other.id)).map((other) => other.name)}
						>
							{askedIn === service.id ? prompt : null}
						</ServiceCard>
					);
				})}
			</ul>
			{confirmStop}
		</div>
	);
}
