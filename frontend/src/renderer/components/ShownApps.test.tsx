import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createBrowserAnnotationSession, type BrowserAnnotationSession, type BrowserAnnotationSubmitPayload } from "../../shared/browser-annotations";
import type { WorkspaceSession } from "../types/workspace";
import { ShownApps } from "./ShownApps";

const { view, views, app, post } = vi.hoisted(() => ({
	views: {} as Record<string, unknown>,
	post: vi.fn(async (_path: string, _options: { params: { path: { sessionId: string } }; body: Record<string, unknown> }) => ({ data: {} })),
	view: {
		viewId: "v1", slotRef: () => undefined, tabs: [] as { active: boolean; remote?: { tabId: string } }[],
		navState: { viewId: "v1", url: "", title: "", canGoBack: false, canGoForward: false, isLoading: false } as Record<string, unknown>,
		annotationMode: false, setAnnotationMode: vi.fn(async () => undefined),
		openPreview: vi.fn(async () => undefined), reload: vi.fn(async () => undefined),
	},
	app: { state: "ready", url: "http://localhost:3000/", apps: [] },
}));
vi.mock("../hooks/useBrowserView", () => ({ useBrowserView: ({ sessionId }: { sessionId: string }) => views[sessionId] ?? view }));
vi.mock("../hooks/useHostConnection", () => ({ useHostConnection: () => ({}) }));
vi.mock("../hooks/useWorkspaceQuery", () => ({ useWorkspaceSession: () => ({ data: { title: "Green" } }), workspaceQueryKeyForHost: () => ["w"] }));
vi.mock("../hooks/useDocker", () => ({ dockerApi: vi.fn(), openAppInBrowser: vi.fn(), useShownApp: () => ({ data: app, refetch: vi.fn() }) }));
vi.mock("../lib/host-clients", () => ({ clientForSessionHost: () => ({ POST: post }) }));

const shown = (sessions = ["w1"]) => (
	<QueryClientProvider client={new QueryClient()}>
		<ShownApps isActive session={{ id: "o", shownApps: { sessions } } as unknown as WorkspaceSession} />
	</QueryClientProvider>
);
beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); vi.clearAllMocks(); });

it.each([
	["is blank", { url: "" }, []],
	["did not load", { url: "http://localhost:3000/", error: "refused" }, []],
	["is behind the agent's page", { url: "http://localhost:3000/" }, [{ active: true, remote: { tabId: "R1" } }]],
])("opens a running app again when its page %s, by itself and on Reload", async (_name, nav, tabs) => {
	view.navState = { ...view.navState, error: undefined, ...nav };
	view.tabs = tabs;
	render(shown());
	expect(screen.getByText("Opening Green")).toBeInTheDocument();
	fireEvent.click(screen.getByRole("button", { name: "Reload" }));
	expect(view.openPreview).toHaveBeenCalledTimes(1);
	await act(() => vi.advanceTimersByTimeAsync(3_000));
	expect(view.openPreview).toHaveBeenCalledTimes(2);
	expect(view.openPreview).toHaveBeenLastCalledWith("http://localhost:3000/");
	expect(view.reload).not.toHaveBeenCalled();
});

it("leaves a loaded page alone", async () => {
	view.navState = { ...view.navState, error: undefined, url: "http://localhost:3000/list" };
	view.tabs = [{ active: true }];
	render(shown());
	await act(() => vi.advanceTimersByTimeAsync(10_000));
	expect(view.openPreview).not.toHaveBeenCalled();
	fireEvent.click(screen.getByRole("button", { name: "Reload" }));
	expect(view.reload).toHaveBeenCalledTimes(1);
});

it("sends each worker only its own notes, without pictures, and shows them together in the chat", async () => {
	let submitted: (payload: BrowserAnnotationSubmitPayload) => void = () => undefined;
	vi.spyOn(window.ao!.browser, "onAnnotationSubmit").mockImplementation((listener) => { submitted = listener; return () => undefined; });
	const page = (worker: string, number: number, body: string) => {
		const session = createBrowserAnnotationSession(`http://localhost:3000/${worker}`);
		session.annotations.push({ id: worker, number, kind: "comment", body, adjustments: [], target: { context: { url: session.page.url, tag: "h1", classes: [], selector: "h1", size: { width: 1, height: 1 }, rect: { x: 0, y: 0, width: 1, height: 1 }, computedStyle: {}, visibleText: worker } } } as unknown as BrowserAnnotationSession["annotations"][number]);
		views[worker] = {
			...view, viewId: worker, tabs: [{ active: true }], navState: { ...view.navState, error: undefined, url: session.page.url },
			annotationState: { pending: 1, lastNumber: number },
			annotationAction: vi.fn(async () => submitted({ viewId: worker, tabId: "t", pageKey: "p", sessionToken: "s", session, snapshot: { mimeType: "image/png", data: "iVBORw0KGgo=" } } as BrowserAnnotationSubmitPayload)),
		};
	};
	page("w1", 1, "Make this blue");
	page("w2", 2, "Make this bigger");
	render(shown(["w1", "w2"]));
	fireEvent.click(screen.getByRole("button", { name: "Send 2" }));
	await act(() => vi.advanceTimersByTimeAsync(0));
	const calls = post.mock.calls.map(([path, { params, body }]) => ({ path, to: params.path.sessionId, body }));
	const messages = Object.fromEntries(calls.filter(({ path }) => path.endsWith("/send")).map(({ to, body }) => [to, String(body.message)]));
	expect(Object.keys(messages)).toEqual(["w1", "w2"]);
	expect(messages.w1).toContain("Make this blue");
	expect(messages.w1).not.toContain("Make this bigger");
	expect(messages.w2).toContain("Make this bigger");
	expect(messages.w2).not.toContain("Make this blue");
	expect(calls.filter(({ path }) => path.endsWith("/attachments"))).toEqual([]);
	expect(calls.filter(({ path }) => path.endsWith("/page-requests"))).toEqual([expect.objectContaining({
		to: "o",
		body: expect.objectContaining({ workers: [
			{ sessionId: "w1", changes: [expect.objectContaining({ number: 1, comment: "Make this blue" })] },
			{ sessionId: "w2", changes: [expect.objectContaining({ number: 2, comment: "Make this bigger" })] },
		] }),
	})]);
});
