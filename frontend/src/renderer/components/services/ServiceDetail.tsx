import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft } from "@/components/app-icons";
import { useLocalServiceLogs, type LocalService, type LocalServicesApi } from "../../hooks/useLocalServices";
import { useCopyToClipboard } from "../SessionContextMenuItems";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "../ui/tabs";
import { ServiceDot, ServiceState, type ServiceActions } from "./ServiceCard";
import { ServiceForm } from "./ServiceForm";

function ServiceLogs({ projectId, hostId, service, isActive }: { projectId: string; hostId?: string; service: LocalService; isActive: boolean }) {
	const { t } = useTranslation();
	const copy = useCopyToClipboard();
	const logs = useLocalServiceLogs(projectId, service.id, isActive, hostId);
	const [search, setSearch] = useState("");
	const box = useRef<HTMLDivElement>(null);
	const following = useRef(true);
	const wanted = search.trim().toLowerCase();
	const lines = (logs.data ?? []).filter((line) => wanted === "" || line.text.toLowerCase().includes(wanted));
	const last = lines.at(-1)?.seq;
	useEffect(() => {
		if (following.current && box.current) box.current.scrollTop = box.current.scrollHeight;
	}, [last]);
	const live = service.state === "running" || service.state === "starting" || service.state === "not_answering";
	return (
		<>
			<div className="flex shrink-0 items-center gap-2">
				<Input aria-label={t("services.searchLogs")} placeholder={t("services.searchLogs")} type="search" value={search} onChange={(event) => setSearch(event.target.value)} />
				<Button disabled={lines.length === 0} variant="secondary" onClick={() => copy(lines.map((line) => line.text).join("\n"))}>
					{t("services.copy")}
				</Button>
			</div>
			<div
				className="min-h-0 flex-1 overflow-auto rounded-lg bg-card p-3 font-mono text-caption whitespace-pre-wrap text-foreground select-text"
				data-testid="service-log"
				ref={box}
				onScroll={(event) => {
					const { scrollHeight, scrollTop, clientHeight } = event.currentTarget;
					following.current = scrollHeight - scrollTop - clientHeight < 24;
				}}
			>
				{lines.map((line) => (
					<div key={line.seq}>{line.text || "\u00a0"}</div>
				))}
				{lines.length === 0 && logs.data ? <p className="font-sans text-xs text-muted-foreground">{wanted ? t("services.noMatch") : t("services.noLogs")}</p> : null}
				{logs.isError ? <p className="font-sans text-xs text-destructive">{logs.error.message}</p> : null}
			</div>
			<p className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
				<ServiceDot state={service.state} />
				{live ? t("services.live") : t("services.notLive")}
			</p>
		</>
	);
}

export function ServiceDetail({
	service,
	tab,
	projectId,
	hostId,
	api,
	actions,
	isActive,
	onTab,
	onBack,
}: {
	service: LocalService;
	tab: "logs" | "settings";
	projectId: string;
	hostId?: string;
	api: LocalServicesApi;
	actions: ServiceActions;
	isActive: boolean;
	onTab: (tab: "logs" | "settings") => void;
	onBack: () => void;
}) {
	const { t } = useTranslation();
	const live = service.state === "running" || service.state === "not_answering";
	return (
		<Tabs className="flex h-full min-h-0 flex-col" value={tab} onValueChange={(value) => onTab(value === "settings" ? "settings" : "logs")}>
			<div className="flex min-h-0 flex-1 flex-col gap-3 p-3">
			<div className="flex shrink-0 items-center gap-2">
				<Button aria-label={t("services.back")} size="icon-sm" variant="quiet" onClick={onBack}>
					<ArrowLeft aria-hidden="true" />
				</Button>
				<ServiceDot state={service.state} />
				<h2 className="min-w-0 truncate text-sm font-medium text-foreground">{service.name}</h2>
				<span className="shrink-0 text-xs text-muted-foreground">
					<ServiceState state={service.state} />
				</span>
				<span className="ml-auto flex shrink-0 items-center gap-1">
					{live ? (
						<>
							<Button disabled={actions.busy(service.id)} size="sm" variant="secondary" onClick={() => actions.run({ restart: true }, [service.id])}>
								{t("services.restart")}
							</Button>
							<Button disabled={actions.busy(service.id)} size="sm" variant="secondary" onClick={() => actions.stop(service)}>
								{t("services.stop")}
							</Button>
						</>
					) : service.state === "starting" ? null : (
						<Button disabled={actions.busy(service.id)} size="sm" variant="secondary" onClick={() => actions.run({}, [service.id])}>
							{t("services.start")}
						</Button>
					)}
				</span>
			</div>
			<TabsList className="shrink-0" variant="segmented">
				<TabsTrigger value="logs">{t("services.logs")}</TabsTrigger>
				<TabsTrigger value="settings">{t("services.settings")}</TabsTrigger>
			</TabsList>
			<TabsContent className="min-h-0 flex-1 data-[state=inactive]:hidden" value="logs">
				<div className="flex h-full flex-col gap-3">
				<ServiceLogs hostId={hostId} isActive={isActive && tab === "logs"} projectId={projectId} service={service} />
				</div>
			</TabsContent>
			<TabsContent className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden" value="settings">
				<ServiceForm api={api} hostId={hostId} key={service.id} service={service} onCancel={onBack} onDone={onBack} />
			</TabsContent>
			</div>
		</Tabs>
	);
}
