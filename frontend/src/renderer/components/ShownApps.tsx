import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Check, CircleAlert, ExternalLink, Loader2, MousePointer2, RefreshCw, X } from "@/components/app-icons";
import { type DockerApps, dockerApi, openAppInBrowser, useShownApp } from "../hooks/useDocker";
import { type BrowserViewModel, useBrowserView } from "../hooks/useBrowserView";
import { useDocumentFlag } from "../hooks/useElementFlag";
import { useHostConnection } from "../hooks/useHostConnection";
import { useWorkspaceSession, workspaceQueryKeyForHost } from "../hooks/useWorkspaceQuery";
import { describeBrowserAnnotation, type BrowserAnnotationSubmitPayload } from "../../shared/browser-annotations";
import { sessionUiKey } from "../lib/hosts";
import { sendPageRequests, undoPageRequest } from "../lib/page-requests";
import { cn } from "../lib/utils";
import { usePageRequestStore, useWorkerPageRequests, type PageRequestPhase } from "../stores/page-request-store";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSession } from "../types/workspace";
import { Button } from "./ui/button";
import { Input } from "./ui/input";

/** The apps of workers that an agent opened beside this session's chat, side by side. */
export function ShownApps({ session, hostId, isActive }: { session: WorkspaceSession; hostId?: string; isActive: boolean }) {
	const queryClient = useQueryClient();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const shown = session.shownApps?.sessions ?? [];
	const pointer = usePagePointer(session.id, hostId, shown);
	const close = useMutation({
		mutationFn: (id: string) => dockerApi(hostId).keepShown(session.id, shown.filter((other) => other !== id)),
		onSettled: () => queryClient.invalidateQueries({ queryKey: workspaceQueryKeyForHost(hostId) }),
		onError: (error) => showToast(error.message, undefined, "error"),
	});
	return (
		<div className="flex h-full min-h-0 flex-col" role="tabpanel">
			<PointBar pointer={pointer} />
			<div className="shown-apps min-h-0 flex-1">
				{shown.map((id) => (
					<ShownApp hostId={hostId} isActive={isActive} key={id} nextNumber={pointer.nextNumber} onClose={() => close.mutate(id)} onPage={pointer.onPage} onPointAgain={pointer.start} pointing={pointer.pointing} sending={pointer.sending} sessionId={id} viewerId={session.id} />
				))}
			</div>
		</div>
	);
}

/** What the row above the pages needs from one open page. */
type OpenPage = Pick<BrowserViewModel, "viewId" | "setAnnotationMode" | "annotationAction"> & { live: boolean; pending: number; lastNumber: number; fromHost: boolean; activityBefore?: string };
const SUBMIT_WAIT_MS = 8_000;

/** Pointing at things on every open page at once, and sending all of it together. */
function usePagePointer(viewerId: string, hostId: string | undefined, shown: string[]) {
	const { t } = useTranslation();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const clearDone = usePageRequestStore((state) => state.clearDone);
	const requests = usePageRequestStore((state) => state.requests);
	const [pages, setPages] = useState<Record<string, OpenPage>>({});
	const [pointing, setPointing] = useState(false);
	const [sending, setSending] = useState(false);
	const arrived = useRef<((payload: BrowserAnnotationSubmitPayload) => void) | null>(null);
	const onPage = useCallback((id: string, page: OpenPage | undefined) => setPages(({ [id]: _old, ...others }) => (page ? { ...others, [id]: page } : others)), []);
	const open = shown.flatMap((id) => (pages[id]?.live ? [{ id, ...pages[id] }] : []));
	const waiting = open.reduce((sum, page) => sum + page.pending, 0);
	const keys = shown.map((id) => sessionUiKey(id, hostId));
	const inWork = requests.flatMap((request) => (!request.done && keys.includes(request.sessionKey) ? request.notes.map((note) => note.annotation.number) : []));
	const nextNumber = Math.max(0, ...open.map((page) => page.lastNumber), ...inWork) + 1;

	const send = async (first?: BrowserAnnotationSubmitPayload) => {
		if (arrived.current) return;
		const payloads = new Map<string, BrowserAnnotationSubmitPayload>();
		const targets = open.filter((page) => page.pending > 0 || page.viewId === first?.viewId);
		setSending(true);
		try {
			await new Promise<void>((resolve) => {
				const timer = window.setTimeout(resolve, SUBMIT_WAIT_MS);
				arrived.current = (payload) => {
					payloads.set(payload.viewId, payload);
					if (!targets.every((page) => payloads.has(page.viewId))) return;
					window.clearTimeout(timer);
					resolve();
				};
				if (first) arrived.current(first);
				for (const page of targets) {
					if (page.viewId !== first?.viewId) void page.setAnnotationMode(true).then(() => page.annotationAction?.("submit")).catch(() => undefined);
				}
			});
			const parts = targets.flatMap((page) => {
				const payload = payloads.get(page.viewId);
				return payload ? [{ payload, workerId: page.id, fromHost: page.fromHost, activityBefore: page.activityBefore, session: payload.session, snapshot: payload.snapshot }] : [];
			});
			const failures = await sendPageRequests(viewerId, hostId, parts);
			await Promise.all(parts.map(({ payload: { viewId, tabId, pageKey, sessionToken }, workerId }) =>
				window.ao?.browser.completeAnnotation({ viewId, tabId, pageKey, sessionToken, success: !failures.has(workerId) })));
			const problem = [...failures.values()][0] ?? (parts.length < targets.length ? t("browser.unableSendAnnotation") : undefined);
			if (problem) showToast(t("shown.sendFailed"), problem, "error");
		} finally {
			arrived.current = null;
			setPointing(false);
			setSending(false);
		}
	};
	const latest = useRef({ open, send });
	useEffect(() => { latest.current = { open, send }; });
	useEffect(() => {
		const mine = (viewId: string) => latest.current.open.some((page) => page.viewId === viewId);
		const offSubmit = window.ao?.browser.onAnnotationSubmit((payload) => {
			if (!mine(payload.viewId)) return;
			if (arrived.current) arrived.current(payload);
			else void latest.current.send(payload);
		});
		const offCancel = window.ao?.browser.onAnnotationCancel((payload) => {
			if (payload.reason === "escape" && mine(payload.viewId)) setPointing(false);
		});
		return () => {
			offSubmit?.();
			offCancel?.();
		};
	}, []);
	const start = useCallback(() => setPointing(true), []);
	const toggle = () => {
		if (!pointing) clearDone(keys);
		setPointing(!pointing);
	};
	return { canPoint: open.length > 0, nextNumber, onPage, pointing, send: () => void send(), sending, start, toggle, waiting };
}

function PointBar({ pointer: { canPoint, pointing, send, sending, toggle, waiting } }: { pointer: ReturnType<typeof usePagePointer> }) {
	const { t } = useTranslation();
	return (
		<div className="flex shrink-0 items-center gap-2 border-b border-border bg-background py-1 pr-1 pl-3">
			<p aria-live="polite" className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
				{waiting > 0 ? t("shown.notSent", { count: waiting }) : pointing ? t("shown.pointHint") : null}
			</p>
			{waiting > 0 || sending ? <Button disabled={sending} onClick={send} size="sm" type="button" variant="primary">{t("shown.send", { count: waiting })}</Button> : null}
			<Button aria-pressed={pointing} disabled={!canPoint || sending} onClick={toggle} size="sm" title={t("shown.pointTitle")} type="button" variant={pointing ? "secondary" : "quiet"}>
				<MousePointer2 aria-hidden="true" className="size-icon-sm" />
				{t(pointing ? "shown.stopPointing" : "shown.point")}
			</Button>
		</div>
	);
}

const phaseLook: Record<PageRequestPhase, { icon: typeof Check; className: string; iconClassName?: string }> = {
	working: { icon: Loader2, className: "text-working", iconClassName: "animate-spin" },
	done: { icon: Check, className: "text-success" },
	attention: { icon: CircleAlert, className: "text-warning" },
};

function PagePhase({ phase }: { phase: PageRequestPhase }) {
	const { t } = useTranslation();
	const { icon: Icon, className, iconClassName } = phaseLook[phase];
	return (
		<span className={cn("flex shrink-0 items-center gap-1 text-xs", className)} role="status">
			<Icon aria-hidden="true" className={cn("size-icon-xs", iconClassName)} />
			{t(`shown.phase.${phase}`)}
		</span>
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

function ShownApp({ sessionId, viewerId, hostId, isActive, pointing, sending, nextNumber, onClose, onPage, onPointAgain }: {
	sessionId: string;
	viewerId: string;
	hostId?: string;
	isActive: boolean;
	pointing: boolean;
	sending: boolean;
	nextNumber: number;
	onClose: () => void;
	onPage: (id: string, page: OpenPage | undefined) => void;
	onPointAgain: () => void;
}) {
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
	const requests = useWorkerPageRequests(sessionUiKey(sessionId, hostId), worker);
	const shownRequests = requests.filter((request) => request.notes.length > 0 || !request.done);
	const phase = (["attention", "working", "done"] as const).find((each) => shownRequests.some((request) => request.phase === each));
	usePageOverlay({ view, live, pointing, sending, nextNumber, requests, name, sessionId, viewerId, hostId, worker, onPage, onPointAgain });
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
				{phase ? <PagePhase phase={phase} /> : null}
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

/** Keeps one page's overlay in step with pointing and with the requests its worker has. */
function usePageOverlay({ view, live, pointing, sending, nextNumber, requests, name, sessionId, viewerId, hostId, worker, onPage, onPointAgain }: {
	view: BrowserViewModel;
	live: boolean;
	pointing: boolean;
	sending: boolean;
	nextNumber: number;
	requests: ReturnType<typeof useWorkerPageRequests>;
	name: string;
	sessionId: string;
	viewerId: string;
	hostId?: string;
	worker?: WorkspaceSession;
	onPage: (id: string, page: OpenPage | undefined) => void;
	onPointAgain: () => void;
}) {
	const { t } = useTranslation();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const { viewId, annotationMode, annotationState, setAnnotationMode, annotationAction, reload } = view;
	const pending = annotationState?.pending ?? 0;
	const lastNumber = annotationState?.lastNumber ?? 0;
	const pageTab = view.tabs.find((tab) => tab.active)?.id;
	const loading = view.navState.isLoading;
	const fromHost = Boolean(worker?.previewUrl);
	const activityBefore = worker?.activity?.lastActivityAt;
	useEffect(
		() => onPage(sessionId, { viewId, setAnnotationMode, annotationAction, live, pending, lastNumber, fromHost, activityBefore }),
		[onPage, sessionId, viewId, setAnnotationMode, annotationAction, live, pending, lastNumber, fromHost, activityBefore],
	);
	useEffect(() => () => onPage(sessionId, undefined), [onPage, sessionId]);
	useEffect(() => {
		if (live && !loading && !sending && annotationMode !== pointing) void setAnnotationMode(pointing).catch(() => undefined);
	}, [live, loading, sending, annotationMode, pointing, setAnnotationMode]);

	const marks = JSON.stringify({
		nextNumber,
		labels: { recipient: t("shown.for", { name }), placeholder: t("shown.whatToChange"), undo: t("shown.undo"), more: t("shown.changeMore"), hide: t("shown.hide") },
		marks: requests.flatMap((request) => request.notes.map(({ id, pageUrl, annotation }) => ({
			id, number: annotation.number, state: request.phase, url: pageUrl, target: annotation.target, body: describeBrowserAnnotation(annotation),
			status: request.phase === "done" && request.answer ? request.answer : t(`shown.noteStatus.${request.phase}`, { name }),
		}))),
	});
	useEffect(() => {
		if (viewId && pageTab && live) void window.ao?.browser.setPageMarks({ viewId, ...JSON.parse(marks) }).catch(() => undefined);
	}, [viewId, pageTab, live, marks]);

	const stale = requests.some((request) => request.pageStale);
	const pageReloaded = usePageRequestStore((state) => state.pageReloaded);
	useEffect(() => {
		if (!stale || !live || pointing || sending || pending > 0) return;
		pageReloaded(sessionUiKey(sessionId, hostId));
		void reload();
	}, [stale, live, pointing, sending, pending, pageReloaded, sessionId, hostId, reload]);

	const act = useRef({ requests, fromHost, activityBefore, onPointAgain });
	useEffect(() => { act.current = { requests, fromHost, activityBefore, onPointAgain }; });
	const removeNote = usePageRequestStore((state) => state.removeNote);
	useEffect(() => window.ao?.browser.onPageMarkAction(({ viewId: from, id, action }) => {
		const note = act.current.requests.flatMap((request) => request.notes).find((each) => each.id === id);
		if (from !== viewId || !note) return;
		if (action === "more") return act.current.onPointAgain();
		if (action === "hide") return removeNote(id);
		const { fromHost: proxied, activityBefore: before } = act.current;
		void undoPageRequest(viewerId, hostId, { workerId: sessionId, fromHost: proxied, activityBefore: before }, note).then((failures) => {
			const problem = failures.get(sessionId);
			if (problem) showToast(t("shown.sendFailed"), problem, "error");
			else removeNote(id);
		});
	}), [viewId, viewerId, hostId, sessionId, removeNote, showToast, t]);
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
