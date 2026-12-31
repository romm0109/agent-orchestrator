import { useTranslation } from "react-i18next";
import { Check, Circle, CircleX } from "@/components/app-icons";
import { useLoopbackReach } from "../../hooks/useHostLoopback";
import type { LocalClone, LocalService, LocalStep, RunLocalServices } from "../../hooks/useLocalServices";
import { cn } from "../../lib/utils";
import { AppLink } from "../AppLink";
import { Button } from "../ui/button";
import { Spinner } from "../ui/spinner";
import { problemReason, problemTitle, shortFolder, sourceName, stepName } from "./service-text";
import { TargetPicker, type PickedTarget } from "./TargetPicker";

export type ServiceActions = {
	busy: (serviceId: string) => boolean;
	run: (request: RunLocalServices, serviceIds: string[], picked?: PickedTarget) => void;
	stop: (service: LocalService) => void;
	cancel: (service: LocalService) => void;
	putBack: (id: string) => void;
	askToFix: (service: LocalService, clone: LocalClone | undefined) => void;
	asked: ReadonlySet<string>;
	open: (service: LocalService, tab: "logs" | "settings") => void;
};

const DOTS: Record<LocalService["state"], string> = {
	stopped: "bg-passive",
	starting: "bg-status-working",
	running: "bg-success",
	failed: "bg-destructive",
	not_answering: "bg-caution",
	outside: "bg-caution",
};

export function ServiceDot({ state }: { state: LocalService["state"] }) {
	return state === "starting" ? <span className="grid shrink-0 place-items-center text-status-working *:size-icon-sm"><Spinner /></span> : <span aria-hidden="true" className={cn("size-2 shrink-0 rounded-full", DOTS[state])} />;
}

const STATE_LABELS = {
	stopped: "services.state.stopped",
	starting: "services.state.starting",
	running: "services.state.running",
	failed: "services.state.failed",
	not_answering: "services.state.notAnswering",
	outside: "services.state.outside",
} as const satisfies Record<LocalService["state"], string>;

export function ServiceState({ state }: { state: LocalService["state"] }) {
	const { t } = useTranslation();
	return <>{t(STATE_LABELS[state])}</>;
}

export function LogLines({ lines }: { lines: string[] }) {
	return <pre className="max-h-40 overflow-auto rounded-md bg-background p-2 font-mono text-caption whitespace-pre-wrap text-muted-foreground select-text">{lines.join("\n")}</pre>;
}

function StepRow({ step, name }: { step: LocalStep; name: string }) {
	const { t } = useTranslation();
	const seconds = step.startedAt && step.finishedAt ? Math.round((Date.parse(step.finishedAt) - Date.parse(step.startedAt)) / 1000) : 0;
	return (
		<li className={cn("flex items-center gap-2", step.state === "waiting" || step.state === "skipped" ? "text-muted-foreground" : "text-foreground")}>
			<span className="grid size-icon-md shrink-0 place-items-center">
				{step.state === "running" ? (
					<span className="grid place-items-center text-status-working *:size-icon-sm"><Spinner /></span>
				) : step.state === "failed" ? (
					<CircleX aria-label={t("services.step.failed")} className="size-icon-sm text-destructive" />
				) : step.state === "waiting" ? (
					<Circle aria-hidden="true" className="size-icon-xs text-passive" />
				) : (
					<Check aria-label={t("services.step.done")} className="size-icon-sm text-success" />
				)}
			</span>
			<span className="min-w-0 flex-1">{name}</span>
			{seconds > 0 ? <span className="shrink-0 tabular-nums text-muted-foreground">{t("services.step.seconds", { seconds })}</span> : null}
		</li>
	);
}

export function ServiceCard({
	service,
	clone,
	shared,
	projectId,
	hostId,
	openAddress,
	actions,
	children,
}: {
	service: LocalService;
	clone?: LocalClone;
	/** Other services that switch with this one. */
	shared: string[];
	projectId: string;
	hostId?: string;
	openAddress?: (url: string) => void;
	actions: ServiceActions;
	children?: React.ReactNode;
}) {
	const { t } = useTranslation();
	const busy = actions.busy(service.id);
	const job = clone?.switch?.serviceIds.includes(service.id) ? clone.switch : undefined;
	const switching = job?.running === true;
	const problem = switching ? undefined : (service.problem ?? job?.problem);
	const steps = switching ? job.steps.filter((step) => !step.serviceId || step.serviceId === service.id) : [];
	const live = service.state === "running" || service.state === "not_answering" || service.state === "starting";
	const now = switching && job.to ? job.to : clone?.now;
	const address = `localhost:${service.port}`;
	const reach = useLoopbackReach(hostId);
	const back = clone?.home ? (
		<Button disabled={busy} size="sm" variant="secondary" onClick={() => actions.run({ target: "home" }, [service.id])}>
			{t("services.backToMine")}
		</Button>
	) : null;

	return (
		<li className="flex flex-col gap-2 rounded-lg bg-card p-3 text-xs" data-service-state={service.state}>
			<div className="flex items-center gap-2">
				<ServiceDot state={service.state} />
				<span className="min-w-0 truncate text-sm font-medium text-foreground">{service.name}</span>
				{service.port ? (
					service.state === "running" && (!hostId || reach) ? (
						<AppLink className="shrink-0 text-muted-foreground hover:text-foreground hover:underline" href={`http://${address}`} inAppOnly={hostId !== undefined} onBrowserOpen={openAddress}>{address}</AppLink>
					) : (
						<span className="shrink-0 text-muted-foreground">{address}</span>
					)
				) : null}
				<span className="sr-only">
					<ServiceState state={service.state} />
				</span>
				<span className="ml-auto flex shrink-0 items-center gap-1">
					<Button size="sm" variant="quiet" onClick={() => actions.open(service, "logs")}>
						{t("services.logs")}
					</Button>
					{switching ? null : live || service.state === "outside" ? (
						<Button aria-label={t("services.stopOne", { name: service.name })} disabled={busy} size="sm" variant="secondary" onClick={() => actions.stop(service)}>
							{t("services.stop")}
						</Button>
					) : problem ? null : (
						<Button aria-label={t("services.startOne", { name: service.name })} disabled={busy} size="sm" variant="secondary" onClick={() => actions.run({}, [service.id])}>
							{t("services.start")}
						</Button>
					)}
				</span>
			</div>

			<div className="flex min-w-0 items-center gap-2">
				{clone?.git && now ? (
					<TargetPicker
						disabled={busy || switching}
						folder={clone.folder}
						home={clone.home}
						label={t("services.pick.label", { name: service.name, target: sourceName(now, t) })}
						hostId={hostId}
						projectId={projectId}
						value={now}
						onPick={(picked) => actions.run(picked.request, [service.id], picked)}
					/>
				) : null}
				<span className="min-w-0 flex-1 truncate font-mono text-caption text-muted-foreground" title={service.folder}>
					{shortFolder(service.folder)}
				</span>
			</div>

			{switching ? (
				<div className="flex flex-col gap-2">
					{job.to ? <p className="font-medium text-foreground">{t("services.switchingTo", { target: sourceName(job.to, t) })}</p> : null}
					{shared.length > 0 ? <p className="text-muted-foreground">{t("services.together", { names: shared.join(", ") })}</p> : null}
					<ol className="flex flex-col gap-1.5">
						{steps.map((step, index) => (
							<StepRow key={index} name={stepName(step, job.to, t)} step={step} />
						))}
					</ol>
					<Button className="self-start" size="sm" variant="secondary" onClick={() => actions.cancel(service)}>
						{job.to && job.from ? t("services.cancelBack", { target: sourceName(job.from, t) }) : t("services.cancel")}
					</Button>
				</div>
			) : (
				<>
					{now?.sessionId ? (
						<div className="flex flex-wrap items-center gap-2">
							<p className="min-w-0 flex-1 text-muted-foreground">
								{t("services.filesChanged", { count: now.files ?? 0 })}
								{clone?.newer ? ` ${t("services.newer")}` : null}
							</p>
							{clone?.newer ? (
								<Button disabled={busy} size="sm" variant="secondary" onClick={() => actions.run({ target: "update" }, [service.id])}>
									{t("services.update")}
								</Button>
							) : null}
						</div>
					) : null}
					{now?.database ? <p className="text-caution">{t("services.database")}</p> : null}
					{now?.committedOnly ? <p className="text-caution">{t("services.committedOnly")}</p> : null}
					{service.askedBy ? <p className="text-foreground">{t("services.addedByOrchestrator", { command: service.command })}</p> : null}
					{clone?.workers.map((worker) => (
						<p className="text-caution" key={worker.sessionId}>
							{t("services.workerHere", { worker: sourceName(worker, t) })}
						</p>
					))}
					{clone?.putAside.map((aside) => (
						<div className="flex flex-wrap items-center gap-2" key={aside.id}>
							<p className="min-w-0 flex-1 text-muted-foreground">
								{t("services.putAside", { count: aside.files, branch: sourceName(aside.from, t) })}
								{clone.home ? ` ${t("services.putAsideReturns")}` : null}
							</p>
							{clone.home ? null : (
								<Button disabled={busy} size="sm" variant="secondary" onClick={() => actions.putBack(aside.id)}>
									{t("services.bringBack")}
								</Button>
							)}
						</div>
					))}
					{service.outside ? (
						<p className="text-muted-foreground">
							{service.outside.serviceName
								? t("services.usedBy", { name: service.outside.serviceName })
								: service.outside.folder
									? t("services.startedOutsideFrom", { folder: shortFolder(service.outside.folder), branch: sourceName(service.outside.source, t) })
									: t("services.startedOutside")}
						</p>
					) : null}
					{clone?.error ? <p className="text-destructive">{clone.error}</p> : null}
					{problem && service.state !== "outside" ? (
						<div className="flex flex-col gap-2" role="alert">
							<p>
								<span className="font-medium text-destructive">{problemTitle(problem, t)}</span>
								<span className="block text-foreground">{problemReason(problem, service, t)}</span>
							</p>
							{problem.lines.length > 0 ? <LogLines lines={problem.lines} /> : null}
							<div className="flex flex-wrap items-center gap-2">
								<Button disabled={actions.asked.has(service.id)} size="sm" onClick={() => actions.askToFix(service, clone)}>
									{actions.asked.has(service.id) ? t("services.askedToFix") : t("services.askToFix")}
								</Button>
								<Button disabled={busy} size="sm" variant="secondary" onClick={() => actions.run({ restart: true }, [service.id])}>
									{t("services.tryAgain")}
								</Button>
								{back}
							</div>
						</div>
					) : (
						back && <div>{back}</div>
					)}
				</>
			)}
			{children}
		</li>
	);
}
