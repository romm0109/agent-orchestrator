import { useEffect, useMemo } from "react";
import { create } from "zustand";
import type { BrowserSavedAnnotation } from "../../shared/browser-annotations";
import type { WorkspaceSession } from "../types/workspace";

/** How long a worker stays idle before its page reloads: between two turns it is idle for a moment. */
const SETTLE_MS = 3_000;
const MAX_REQUESTS = 50;

export type PageRequestNote = { id: string; pageUrl: string; annotation: BrowserSavedAnnotation };
/** One worker's part of what the user sent from the open pages. */
export type WorkerPageRequest = {
	requestId: string;
	sessionKey: string;
	/** What the page still marks as sent. */
	notes: PageRequestNote[];
	/** When the worker entered the state it was in before the request; a later one means that it has worked since. */
	activityBefore?: string;
	/** The page reloads once after the worker stops, to show what it changed. */
	reload: "waiting" | "due" | "over";
};

type State = {
	requests: WorkerPageRequest[];
	add: (request: Omit<WorkerPageRequest, "reload">) => void;
	setReload: (sessionKey: string, from: WorkerPageRequest["reload"], to: WorkerPageRequest["reload"], requestIds?: string[]) => void;
	removeNote: (noteId: string) => void;
	clearNotes: (sessionKeys: string[]) => void;
};

/** What the user sent workers from their pages since the app started. */
export const usePageRequestStore = create<State>((set) => ({
	requests: [],
	add: (request) => set(({ requests }) => ({ requests: [...requests, { ...request, reload: "waiting" as const }].slice(-MAX_REQUESTS) })),
	setReload: (sessionKey, from, to, requestIds) => set(({ requests }) => ({
		requests: requests.map((request) => request.sessionKey === sessionKey && request.reload === from && (requestIds?.includes(request.requestId) ?? true)
			? { ...request, reload: to }
			: request),
	})),
	removeNote: (noteId) => set(({ requests }) => ({
		requests: requests.map((request) => (request.notes.some((note) => note.id === noteId) ? { ...request, notes: request.notes.filter((note) => note.id !== noteId) } : request)),
	})),
	clearNotes: (sessionKeys) => set(({ requests }) => ({
		requests: requests.map((request) => (sessionKeys.includes(request.sessionKey) ? { ...request, notes: [] } : request)),
	})),
}));

/** What the user sent one worker. */
export function useWorkerPageRequests(sessionKey: string, worker: WorkspaceSession | undefined): WorkerPageRequest[] {
	const all = usePageRequestStore((state) => state.requests);
	const setReload = usePageRequestStore((state) => state.setReload);
	const requests = useMemo(() => all.filter((request) => request.sessionKey === sessionKey), [all, sessionKey]);
	const idleSince = worker?.activity?.state === "idle" ? worker.activity.lastActivityAt : undefined;
	useEffect(() => {
		const over = requests.filter((request) => request.reload === "waiting" && idleSince && idleSince !== request.activityBefore).map((request) => request.requestId);
		if (over.length === 0) return;
		const timer = window.setTimeout(() => setReload(sessionKey, "waiting", "due", over), SETTLE_MS);
		return () => window.clearTimeout(timer);
	}, [requests, idleSince, setReload, sessionKey]);
	return requests;
}
