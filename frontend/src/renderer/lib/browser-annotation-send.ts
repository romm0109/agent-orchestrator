import {
	formatBrowserAnnotationMessage,
	isTruncatedAnnotationMessage,
	type BrowserAnnotationSession,
	type BrowserAnnotationSubmitPayload,
} from "../../shared/browser-annotations";
import { aoBridge } from "./bridge";
import { clientForSessionHost } from "./host-clients";

/** Screenshots already uploaded for a batch, so a retry does not upload them again. */
const stagedScreenshots = new WeakMap<BrowserAnnotationSession, string[]>();

type Target = { sessionId: string; hostId?: string; /** The page comes from a paired computer and is open here at another address. */ fromHost?: boolean; /** Sends no pictures, for models that cannot read them. */ inWords?: boolean };

/** Sends a batch of page notes to the session that owns the page. Throws what the daemon answered. */
export async function sendBrowserAnnotations(
	{ session, snapshot }: Pick<BrowserAnnotationSubmitPayload, "session" | "snapshot">,
	{ sessionId, hostId, fromHost, inWords = false }: Target,
): Promise<void> {
	const client = clientForSessionHost(hostId);
	let screenshotPaths = stagedScreenshots.get(session) ?? [];
	const attachments = inWords ? [] : [...session.screenshots.map(({ mimeType, data }) => ({ mimeType, data })), ...(snapshot ? [snapshot] : [])];
	if (attachments.length > 0 && screenshotPaths.length === 0) {
		const staged = await client.POST("/api/v1/sessions/{sessionId}/attachments", { params: { path: { sessionId } }, body: { attachments } });
		if (staged.error || !staged.data) throw staged.error;
		screenshotPaths = staged.data.paths;
		stagedScreenshots.set(session, screenshotPaths);
	}
	let page = session.page;
	if (hostId && fromHost) {
		// A disconnected host cannot resolve a preview capability.
		const url = await aoBridge.remotes.resolvePreviewUrl(hostId, sessionId, page.url).catch(() => "");
		page = { ...page, url };
	}
	for (const message of messagesFor({ ...session, page }, { screenshotPaths, inWords })) {
		const { error } = await client.POST("/api/v1/sessions/{sessionId}/send", { params: { path: { sessionId } }, body: { message, userAuthored: true } });
		if (error) throw error;
	}
	stagedScreenshots.delete(session);
}

/** One message, or several when the notes do not fit in one. */
function messagesFor(session: BrowserAnnotationSession, options: { screenshotPaths: string[]; inWords: boolean }): string[] {
	const message = formatBrowserAnnotationMessage({ session }, options);
	const { annotations } = session;
	if (annotations.length < 2 || !isTruncatedAnnotationMessage(message)) return [message];
	const half = Math.ceil(annotations.length / 2);
	return [annotations.slice(0, half), annotations.slice(half)].flatMap((part) => messagesFor({ ...session, annotations: part }, options));
}
