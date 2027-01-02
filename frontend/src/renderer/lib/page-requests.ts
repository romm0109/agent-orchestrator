import {
	annotationElementKind,
	createBrowserAnnotationSession,
	describeBrowserAnnotation,
	type BrowserAnnotationSubmitPayload,
} from "../../shared/browser-annotations";
import { usePageRequestStore, type PageRequestNote } from "../stores/page-request-store";
import { appI18n } from "../i18n";
import { apiErrorMessage } from "./api-client";
import { sendBrowserAnnotations } from "./browser-annotation-send";
import { clientForSessionHost } from "./host-clients";
import { sessionUiKey } from "./hosts";

type Part = Pick<BrowserAnnotationSubmitPayload, "session" | "snapshot"> & { workerId: string; fromHost: boolean; activityBefore?: string; undo?: boolean };

const MAX_TEXT = 200;

/**
 * Sends each worker its own notes, then shows what was sent in the chat the pages are open beside, which also tells
 * that chat's orchestrator. Returns what went wrong for each worker that did not get its notes.
 */
export async function sendPageRequests(viewerId: string, hostId: string | undefined, parts: Part[]): Promise<Map<string, string>> {
	const requestId = crypto.randomUUID();
	const failures = new Map<string, string>();
	await Promise.all(parts.map(async ({ workerId, fromHost, activityBefore, session, snapshot, undo = false }) => {
		try {
			await sendBrowserAnnotations({ session, snapshot }, { sessionId: workerId, hostId, fromHost });
			usePageRequestStore.getState().add({
				requestId, sessionKey: sessionUiKey(workerId, hostId), undo, activityBefore,
				notes: session.annotations.map((annotation) => ({ id: `${requestId}:${workerId}:${annotation.number}`, pageUrl: session.page.url, annotation })),
			});
		} catch (error) {
			failures.set(workerId, apiErrorMessage(error, appI18n.t("browser.unableSendAnnotation")));
		}
	}));
	const workers = parts.filter(({ workerId }) => !failures.has(workerId)).map(({ workerId, session }) => ({
		sessionId: workerId,
		changes: session.annotations.map((annotation) => {
			const { context } = annotation.target;
			return {
				number: annotation.number,
				kind: annotationElementKind(context),
				text: (context.selectedText || context.visibleText || context.ariaLabel || "").replace(/\s+/g, " ").trim().slice(0, MAX_TEXT),
				comment: describeBrowserAnnotation(annotation),
			};
		}),
	}));
	if (workers.length > 0) {
		const { error } = await clientForSessionHost(hostId).POST("/api/v1/sessions/{sessionId}/page-requests", {
			params: { path: { sessionId: viewerId } },
			body: { id: requestId, workers },
		});
		if (error) console.error("show a page request in its chat", error);
	}
	return failures;
}

/** Asks the worker to take back what it changed for a note. */
export function undoPageRequest(viewerId: string, hostId: string | undefined, worker: Pick<Part, "workerId" | "fromHost" | "activityBefore">, note: PageRequestNote) {
	const session = createBrowserAnnotationSession(note.pageUrl);
	session.annotations.push({
		...note.annotation, kind: "comment", adjustments: [],
		body: appI18n.t("shown.undoRequest", { request: describeBrowserAnnotation(note.annotation) }),
	});
	return sendPageRequests(viewerId, hostId, [{ ...worker, session, undo: true }]);
}
