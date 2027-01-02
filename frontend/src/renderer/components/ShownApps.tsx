import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, ExternalLink, Loader2, RefreshCw, X } from "@/components/app-icons";
import { type DockerApps, dockerApi, openAppInBrowser, useShownApp } from "../hooks/useDocker";
import { useBrowserView } from "../hooks/useBrowserView";
import { useDocumentFlag } from "../hooks/useElementFlag";
import { useHostConnection } from "../hooks/useHostConnection";
import { useWorkspaceSession, workspaceQueryKeyForHost } from "../hooks/useWorkspaceQuery";
import { sessionUiKey } from "../lib/hosts";
import { cn } from "../lib/utils";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSession } from "../types/workspace";
import { Button } from "./ui/button";
import { Input } from "./ui/input";

/** The apps of workers that an agent opened beside this session's chat, side by side. */
export function ShownApps({ session, hostId, isActive }: { session: WorkspaceSession; hostId?: string; isActive: boolean }) {
	const queryClient = useQueryClient();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const shown = session.shownApps?.sessions ?? [];
	const close = useMutation({
		mutationFn: (id: string) => dockerApi(hostId).keepShown(session.id, shown.filter((other) => other !== id)),
		onSettled: () => queryClient.invalidateQueries({ queryKey: workspaceQueryKeyForHost(hostId) }),
		onError: (error) => showToast(error.message, undefined, "error"),
	});
	return (
		<div className="shown-apps" role="tabpanel">
			{shown.map((id) => <ShownApp hostId={hostId} isActive={isActive} key={id} onClose={() => close.mutate(id)} sessionId={id} />)}
		</div>
	);
}

const REOPEN_MS = 3_000;

const dots: Record<DockerApps["state"], string> = { ready: "bg-success", starting: "bg-working", stopped: "bg-passive", failed: "bg-error", stopping: "bg-passive" };

function pagePath(url: string): string {
	try {
		const { pathname, search, hash } = new URL(url);
		return `${pathname}${search}${hash}`;
	} catch {
		return "/";
	}
}

function ShownApp({ sessionId, hostId, isActive, onClose }: { sessionId: string; hostId?: string; isActive: boolean; onClose: () => void }) {
	const { t } = useTranslation();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const { data: worker } = useWorkspaceSession(sessionId, hostId);
	const { baseUrl: remoteBase } = useHostConnection(hostId);
	const query = useShownApp(sessionId, isActive, hostId);
	const start = useMutation({ mutationFn: () => dockerApi(hostId).startApps(sessionId), onSettled: () => query.refetch() });
	const status = query.data;
	const state = start.isPending ? "starting" : status?.state;
	const ready = state === "ready";
	const view = useBrowserView({
		sessionId: sessionUiKey(sessionId, hostId),
		origin: hostId ? { hostId, sessionId, proxyBase: remoteBase ?? "" } : undefined,
		active: isActive && ready,
		poppedOut: false,
		sessionEnded: worker?.isTerminated,
		previewUrl: worker?.previewUrl?.trim() || undefined,
		previewRevision: worker?.previewRevision,
	});
	const pageUrl = view.navState.url;
	const agentInFront = Boolean(view.tabs.find((tab) => tab.active)?.remote);
	const hasPage = Boolean(pageUrl) && !view.navState.error && !agentInFront;
	const live = isActive && ready && hasPage;
	useDocumentFlag("data-browser-native-live", live);
	const [typed, setTyped] = useState<string | null>(null);
	const name = worker?.title || sessionId;
	const appUrl = status?.url ?? "";
	const { openPreview } = view;
	const lost = isActive && ready && Boolean(view.viewId && appUrl) && !hasPage && !view.navState.isLoading;
	useEffect(() => {
		if (!lost) return;
		const timer = window.setInterval(() => void openPreview?.(appUrl).catch(() => undefined), REOPEN_MS);
		return () => window.clearInterval(timer);
	}, [lost, openPreview, appUrl]);
	const reload = () => void (hasPage ? view.reload() : openPreview?.(appUrl).catch(() => undefined));
	const go = (event: FormEvent) => {
		event.preventDefault();
		if (typed !== null && appUrl) void view.navigate(new URL(typed.replace(/^\/*/, "/"), appUrl).href);
		setTyped(null);
	};
	const openOutside = () => {
		const ports = (status?.apps ?? []).flatMap((app) => (app.url ? [Number(new URL(app.url).port)] : []));
		void openAppInBrowser(pageUrl || appUrl, ports, hostId).catch(() => showToast(t("shown.openFailed"), t("shown.openFailedHint"), "error"));
	};
	return (
		<section aria-label={name} className="browser-panel" data-browser-native-page={live ? "live" : "empty"} data-shown-app={state ?? "unknown"}>
			<header className="flex shrink-0 items-center gap-2 border-b border-border bg-background py-1 pr-1 pl-3 text-sm">
				<span aria-hidden="true" className={cn("size-dot-sm shrink-0 rounded-full", dots[state ?? "stopped"])} />
				<span className="min-w-0 flex-1 truncate font-medium text-foreground">{name}</span>
				<Button aria-label={t("shown.close", { name })} onClick={onClose} size="icon-sm" type="button" variant="quiet"><X aria-hidden="true" className="size-icon-md" /></Button>
			</header>
			{ready ? (
				<form className="flex shrink-0 items-center gap-1 border-b border-border bg-background px-1 py-1" onSubmit={go}>
					<Button aria-label={t("browser.back")} disabled={!view.navState.canGoBack} onClick={() => void view.goBack()} size="icon-sm" type="button" variant="quiet"><ArrowLeft aria-hidden="true" className="size-icon-md" /></Button>
					<Button aria-label={t("browser.reload")} onClick={reload} size="icon-sm" type="button" variant="quiet"><RefreshCw aria-hidden="true" className="size-icon-md" /></Button>
					{status?.configuration ? <span className="shrink-0 pl-1 text-xs text-muted-foreground">{status.configuration}</span> : null}
					<Input
						aria-label={t("shown.path")}
						className="h-6 min-w-0 flex-1"
						onBlur={() => setTyped(null)}
						onChange={(event) => setTyped(event.target.value)}
						value={typed ?? pagePath(pageUrl || appUrl)}
					/>
					<Button aria-label={t("shown.openOutside")} onClick={openOutside} size="icon-sm" title={t("shown.openOutside")} type="button" variant="quiet"><ExternalLink aria-hidden="true" className="size-icon-md" /></Button>
				</form>
			) : null}
			<div className="browser-panel__viewport" data-placeholder={live ? undefined : "true"}>
				<div className="browser-panel__slot" ref={view.slotRef} />
				{live ? null : <ShownAppState error={start.error?.message ?? query.error?.message} name={name} onStart={() => start.mutate()} page={ready} state={state} status={status} />}
			</div>
		</section>
	);
}

function ShownAppState({ error, name, onStart, page, state, status }: {
	error?: string;
	name: string;
	onStart: () => void;
	/** The app runs and its page is still loading. */
	page: boolean;
	state?: DockerApps["state"];
	status?: DockerApps;
}) {
	const { t } = useTranslation();
	const problem = error ?? (state === "failed" ? status?.error : undefined);
	if (!problem && (page || state === "starting" || state === undefined)) {
		return (
			<div className="absolute inset-0 flex flex-col items-center justify-center gap-2 p-5 text-center text-sm text-muted-foreground" role="status">
				<Loader2 aria-hidden="true" className="size-icon-lg animate-spin" />
				<p>{t(page ? "shown.opening" : "shown.starting", { name })}</p>
				{status?.step && state === "starting" ? <p className="text-xs">{status.step}</p> : null}
			</div>
		);
	}
	return (
		<div className="absolute inset-0 board-scrollbar flex flex-col gap-3 overflow-y-auto p-4 text-sm">
			<div>
				<p className="font-medium text-foreground">{t(problem ? "shown.failed" : "shown.stopped", { name })}</p>
				{problem ? <p className="mt-1 text-muted-foreground">{t("shown.failedHint")}</p> : null}
			</div>
			<ul className="flex flex-col gap-1">
				{(status?.apps ?? []).map((app) => (
					<li className="flex items-center gap-2 text-xs" key={app.name}>
						<span aria-hidden="true" className={cn("size-dot-sm shrink-0 rounded-full", dots[app.state])} />
						<span className="min-w-0 flex-1 truncate text-foreground">{app.name}</span>
						<span className="text-muted-foreground">{t(`docker.app.${app.state}`)}</span>
					</li>
				))}
			</ul>
			<div><Button onClick={onStart} size="sm" type="button" variant="secondary">{t(problem ? "docker.tryAgain" : "docker.app.start")}</Button></div>
			{problem ? <pre className="rounded-md bg-muted p-3 text-xs break-words whitespace-pre-wrap text-foreground">{[problem, ...(status?.logs ?? [])].join("\n")}</pre> : null}
		</div>
	);
}
