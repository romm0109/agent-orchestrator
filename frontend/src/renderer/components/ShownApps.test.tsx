import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { WorkspaceSession } from "../types/workspace";
import { ShownApps } from "./ShownApps";

const { view, app } = vi.hoisted(() => ({
	view: {
		viewId: "v1", slotRef: () => undefined, tabs: [] as { active: boolean; remote?: { tabId: string } }[],
		navState: { viewId: "v1", url: "", title: "", canGoBack: false, canGoForward: false, isLoading: false } as Record<string, unknown>,
		openPreview: vi.fn(async () => undefined), reload: vi.fn(async () => undefined),
	},
	app: { state: "ready", url: "http://localhost:3000/", apps: [] },
}));
vi.mock("../hooks/useBrowserView", () => ({ useBrowserView: () => view }));
vi.mock("../hooks/useHostConnection", () => ({ useHostConnection: () => ({}) }));
vi.mock("../hooks/useWorkspaceQuery", () => ({ useWorkspaceSession: () => ({ data: { title: "Green" } }), workspaceQueryKeyForHost: () => ["w"] }));
vi.mock("../hooks/useDocker", () => ({ dockerApi: vi.fn(), openAppInBrowser: vi.fn(), useShownApp: () => ({ data: app, refetch: vi.fn() }) }));

const shown = () => (
	<QueryClientProvider client={new QueryClient()}>
		<ShownApps isActive session={{ id: "o", shownApps: { sessions: ["w1"] } } as unknown as WorkspaceSession} />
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
