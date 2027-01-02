import { useEffect, useMemo } from "react";
import { create } from "zustand";
import type { BrowserSavedAnnotation } from "../../shared/browser-annotations";
import type { WorkspaceSession } from "../types/workspace";

/** How long a worker stays idle before its change counts as made: between two turns it is idle for a moment. */
const SETTLE_MS = 3_000;
const MAX_REQUESTS = 50;

export type PageRequestNote = { id: string; pageUrl: string; annotation: BrowserSavedAnnotation };
/** One worker's part of what the user sent from the open pages. */
export type WorkerPageRequest = {
	requestId: string;
	sessionKey: string;
	notes: PageRequestNote[];
	/** When the worker entered the state it was in before the request; a later one means that it has worked since. */
	activityBefore?: string;
	undo: boolean;
	done: boolean;
	answer?: string;
	pageStale: boolean;
};
export type PageRequestPhase = "working" | "done" | "attention";

type State = {
	requests: WorkerPageRequest[];
	add: (request: Pick<WorkerPageRequest, "requestId" | "sessionKey" | "notes" | "activityBefore" | "undo">) => void;
	settle: (requestId: string, sessionKey: string, answer?: string) => void;
	pageReloaded: (sessionKey: string) => void;
	removeNote: (noteId: string) => void;
	clearDone: (sessionKeys: string[]) => void;
};

const withoutNotes = (requests: WorkerPageRequest[], gone: (note: PageRequestNote) => boolean) =>
	requests.map((request) => (request.notes.some(gone) ? { ...request, notes: request.notes.filter((note) => !gone(note)) } : request));

/** What the user sent workers from their pages since the app started, so the pages and the chat can show how it goes. */
export const usePageRequestStore = create<State>((set) => ({
	requests: [],
	add: (request) => set(({ requests }) => ({ requests: [...requests, { ...request, done: false, pageStale: false }].slice(-MAX_REQUESTS) })),
	settle: (requestId, sessionKey, answer) => set(({ requests }) => ({
		requests: requests.map((request) => request.requestId === requestId && request.sessionKey === sessionKey
			? { ...request, done: true, answer, pageStale: true, notes: request.undo ? [] : request.notes }
			: request),
	})),
	pageReloaded: (sessionKey) => set(({ requests }) => ({
		requests: requests.map((request) => request.sessionKey === sessionKey && request.pageStale ? { ...request, pageStale: false } : request),
	})),
	removeNote: (noteId) => set(({ requests }) => ({ requests: withoutNotes(requests, (note) => note.id === noteId) })),
	clearDone: (sessionKeys) => set(({ requests }) => ({
		requests: requests.map((request) => (request.done && sessionKeys.includes(request.sessionKey) ? { ...request, notes: [] } : request)),
	})),
}));

function phaseOf(request: WorkerPageRequest, worker: WorkspaceSession | undefined): PageRequestPhase {
	if (request.done) return "done";
	const state = worker?.activity?.state;
	return worker?.isTerminated || state === "exited" || state === "waiting_input" || state === "blocked" ? "attention" : "working";
}

/** A worker's page requests and how far each one is. */
export function useWorkerPageRequests(sessionKey: string, worker: WorkspaceSession | undefined): (WorkerPageRequest & { phase: PageRequestPhase })[] {
	const all = usePageRequestStore((state) => state.requests);
	const settle = usePageRequestStore((state) => state.settle);
	const requests = useMemo(() => all.filter((request) => request.sessionKey === sessionKey), [all, sessionKey]);
	const idleSince = worker?.activity?.state === "idle" ? worker.activity.lastActivityAt : undefined;
	const answer = worker?.latestMessage;
	useEffect(() => {
		const made = requests.filter((request) => !request.done && idleSince && idleSince !== request.activityBefore);
		if (made.length === 0) return;
		const timer = window.setTimeout(() => made.forEach((request) => settle(request.requestId, sessionKey, answer)), SETTLE_MS);
		return () => window.clearTimeout(timer);
	}, [requests, idleSince, answer, settle, sessionKey]);
	return useMemo(() => requests.map((request) => ({ ...request, phase: phaseOf(request, worker) })), [requests, worker]);
}
