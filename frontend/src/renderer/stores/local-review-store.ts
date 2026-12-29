import { create } from "zustand";
import type { FileAnnotationTarget } from "../../shared/file-annotations";

const STORAGE_KEY = "ao.local-review.comments";
const MAX_SESSIONS = 100;
const MAX_SENT = 100;

/** A comment the user wrote on a worker's local changes. Nothing is sent until they press Send. */
export type OwnReviewComment = {
	id: string;
	/** LocalReviewedRepo.url and headSha: the changes the comment's line belongs to. */
	url: string;
	headSha: string;
	target: FileAnnotationTarget;
	body: string;
	sentAt?: string;
};

type Stored = Record<string, OwnReviewComment[]>;

function load(): Stored {
	try {
		const saved: unknown = JSON.parse(window.localStorage.getItem(STORAGE_KEY) ?? "null");
		if (saved && typeof saved === "object" && !Array.isArray(saved)) return saved as Stored;
	} catch {}
	return {};
}

type LocalReviewStore = {
	comments: Stored;
	/** The session whose review screen is open. */
	openFor: string | null;
	open: (sessionKey: string) => void;
	close: () => void;
	save: (sessionKey: string, comment: OwnReviewComment) => void;
	remove: (sessionKey: string, id: string) => void;
	markSent: (sessionKey: string, ids: readonly string[]) => void;
};

export const useLocalReviewStore = create<LocalReviewStore>((set, get) => {
	const write = (sessionKey: string, change: (comments: OwnReviewComment[]) => OwnReviewComment[]) => {
		const { [sessionKey]: existing = [], ...others } = get().comments;
		const changed = change(existing);
		const extra = changed.filter((comment) => comment.sentAt).length - MAX_SENT;
		const dropped = new Set(changed.filter((comment) => comment.sentAt).slice(0, Math.max(0, extra)));
		const comments = {
			...Object.fromEntries(Object.entries(others).slice(-(MAX_SESSIONS - 1))),
			[sessionKey]: changed.filter((comment) => !dropped.has(comment)),
		};
		try {
			window.localStorage.setItem(STORAGE_KEY, JSON.stringify(comments));
		} catch {}
		set({ comments });
	};
	return {
		comments: load(),
		openFor: null,
		open: (sessionKey) => set({ openFor: sessionKey }),
		close: () => set({ openFor: null }),
		save: (sessionKey, comment) => write(sessionKey, (comments) =>
			comments.some((entry) => entry.id === comment.id)
				? comments.map((entry) => (entry.id === comment.id ? comment : entry))
				: [...comments, comment]),
		remove: (sessionKey, id) => write(sessionKey, (comments) => comments.filter((comment) => comment.id !== id)),
		markSent: (sessionKey, ids) => {
			const sentAt = new Date().toISOString();
			write(sessionKey, (comments) => comments.map((comment) => (ids.includes(comment.id) ? { ...comment, sentAt } : comment)));
		},
	};
});

const none: OwnReviewComment[] = [];

export function useOwnReviewComments(sessionKey: string): OwnReviewComment[] {
	return useLocalReviewStore((state) => state.comments[sessionKey] ?? none);
}
