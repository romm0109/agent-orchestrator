/**
 * The orchestrator chat draws a spawned worker as a row in a spawn tree under its
 * turn until it answers, and what workers send as messages. These pin what a reader keeps when it does:
 * a quiet reply still copies and rolls back, a reply that asks something stays a
 * full reply, and a turn with no reply still shows its work.
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, act, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { ChatWorkspace } from "./ChatWorkspace";
import { daemonTurnIds } from "./background-turns";
import { botChatItems } from "../../lib/bot-chat";
import { ChatLinkProvider, useChatLinkWorkspaces } from "./ChatMarkdown";
import { BotEraLook, BubbleReplies, ChatBotIdentity } from "./ChatTimelineItems";
import type { SubagentPanelHost } from "./SubagentPanel";
import { usePlainReferences } from "./WorkerUpdates";
import { workspaceQueryKey } from "../../hooks/useWorkspaceQuery";
import { chatFixtureEmpty } from "../../lib/chat-fixture";
import { clientForSessionHost } from "../../lib/host-clients";
import type { ConversationActivity, ConversationItem, ConversationMessage, ConversationSnapshot, OrchestratorMessageDetail } from "../../types/conversation";
import type { WorkspaceSummary } from "../../types/workspace";
import { TooltipProvider } from "../ui/tooltip";

const at = (minute: number) => `2026-10-22T03:${String(minute).padStart(2, "0")}:00Z`;

function automation(turnId: string, minute: number, text: string): ConversationMessage {
	return {
		kind: "message", id: `${turnId}-report`, turnId, sequence: minute * 10, revision: 0, role: "user", origin: "automation",
		streaming: false, createdAt: at(minute), text,
	};
}

const report = (turnId: string, minute: number, entry: string) =>
	automation(turnId, minute, `Reports since your previous turn:\n\n${entry}`);

function command(turnId: string, minute: number, text: string): ConversationActivity {
	return {
		kind: "activity", id: `${turnId}-command`, turnId, sequence: minute * 10 + 1, revision: 0, activityKind: "command",
		status: "completed", summary: text, detail: { command: text, output: "ok" }, createdAt: at(minute),
	};
}

function reply(turnId: string, minute: number, text: string): ConversationMessage {
	return {
		kind: "message", id: `${turnId}-reply`, turnId, sequence: minute * 10 + 2, revision: 0, role: "assistant", origin: "provider",
		streaming: false, createdAt: at(minute), text,
	};
}

function snapshot(items: ConversationItem[], turnState: "completed" | "running" = "completed"): ConversationSnapshot {
	const turnIds = [...new Set(items.map((item) => item.turnId).filter((id): id is string => Boolean(id)))];
	return {
		...chatFixtureEmpty,
		latestSequence: Math.max(...items.map((item) => item.sequence)),
		turns: turnIds.map((id) => ({
			id, state: turnState, providerTurnId: `provider-${id}`,
			requestedAt: items.find((item) => item.turnId === id)!.createdAt,
			completedAt: turnState === "completed" ? items.filter((item) => item.turnId === id).at(-1)!.createdAt : undefined,
		})),
		items,
	};
}

function renderOrchestrator(items: ConversationItem[], onRollback = vi.fn(), workspaces: WorkspaceSummary[] = [], sessionRole: "orchestrator" | "worker" = "orchestrator", turnState: "completed" | "running" = "completed", onSessionLinkOpen?: (url: string) => void, subagentPanel?: SubagentPanelHost, bubbles = false) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	queryClient.setQueryData(workspaceQueryKey, workspaces);
	render(
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<BubbleReplies.Provider value={bubbles}>
					<ChatWorkspace snapshot={snapshot(items, turnState)} sessionRole={sessionRole} onRollback={onRollback} onSessionLinkOpen={onSessionLinkOpen} subagentPanel={subagentPanel} />
				</BubbleReplies.Provider>
			</TooltipProvider>
		</QueryClientProvider>,
	);
	return onRollback;
}

describe("orchestrator worker updates", () => {
	const worker = (overrides: Record<string, unknown> = {}) => [{
		id: "proj", name: "proj", path: "/tmp/proj",
		sessions: [{ id: "proj-288", workspaceId: "proj", title: "Audit usage", provider: "codex", kind: "worker", status: "idle", prs: [], ...overrides }],
	}] as unknown as WorkspaceSummary[];
	const spawnCommand = (id = "proj-288", status: ConversationActivity["status"] = "completed"): ConversationActivity => ({
		...command("t1", 1, "ao spawn --project proj --name 'Audit usage'"),
		status,
		detail: { command: "ao spawn --project proj --name 'Audit usage'", ...(status === "completed" ? { output: `spawned session ${id} "Audit usage" (idle)` } : {}) },
	});
	// The daemon files the spawn under the turn whose command ran it, as soon as the session exists.
	const spawnRecord = (id = "proj-288", turnId: string | undefined = "t1", sequence = 12, status: ConversationActivity["status"] = "completed"): ConversationActivity => ({
		kind: "activity", id: `ao-action:session.spawned:${id}`, turnId, sequence, revision: 0, activityKind: "ao_action",
		status, summary: "Spawned an agent", createdAt: at(1),
		detail: { action: "session.spawned", operationId: id, targetSessionId: id },
	});
	const startedReply = { ...reply("t1", 1, "Worker started."), sequence: 13 };

	it("shows a recorded spawn as one spawn tree row under the turn's reply, outside Worked for", async () => {
		const openSession = vi.fn();
		renderOrchestrator([automation("t1", 1, "Check current usage."), spawnCommand(), spawnRecord(), startedReply], vi.fn(), worker(), "orchestrator", "completed", openSession);

		const row = screen.getByTestId("spawned-agent");
		expect(screen.getAllByTestId("spawned-agent")).toHaveLength(1);
		expect(screen.getByText("Worker started.").compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		// The reply's copy row closes the turn, under the tree.
		expect(row.compareDocumentPosition(screen.getByRole("button", { name: "Copy message as markdown" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /Spawned \d agents?/ })).not.toBeInTheDocument();
		// A reply arrow in place of the fork icon, and the worker's agent logo.
		expect(row.querySelector("svg.icon-corner-down-right")).not.toBeNull();
		expect(row.querySelector("svg.icon-split")).toBeNull();
		expect(within(row).getByRole("img", { name: "codex" })).toBeInTheDocument();
		// Logo, name and state are the session's link; the arrow stays outside it.
		const link = within(row).getByRole("link", { name: /Audit usage/ });
		expect(link).toHaveAttribute("href", "ao://sessions/proj/proj-288");
		expect(link.querySelector("svg.icon-corner-down-right")).toBeNull();
		const idle = within(row).getByText("Idle");
		expect(idle.parentElement?.querySelector('[data-testid="lattice-loader"]')).toBeNull();
		await userEvent.click(link);
		expect(openSession).toHaveBeenCalledWith("ao://sessions/proj/proj-288");
	});

	it.each(["orchestrator", "worker"] as const)("stops marking a worker's question in the %s's chat once it was answered", (role) => {
		const asked = [report("t1", 2, "[needs_input] [Audit usage](ao://sessions/proj/proj-288)\nWhich usage?"), reply("t1", 4, "Told it.")];
		const marked = () => document.querySelectorAll(".text-status-needs-you").length;
		renderOrchestrator(asked, vi.fn(), worker({ lastInteractionAt: at(1) }), role);
		expect(marked()).toBe(1);
		cleanup();
		renderOrchestrator(asked, vi.fn(), worker({ lastInteractionAt: at(3) }), role);
		expect(marked()).toBe(0);
	});

	it.each([["a worker's", false], ["a bot's", true]])("opens a worker %s chat spawned in its own session, not in the Subagents tab", async (_chat, bubbles) => {
		const openSession = vi.fn();
		const panel = { container: null, reveal: vi.fn(), onAvailableChange: vi.fn() };
		renderOrchestrator([
			automation("t1", 1, "Check current usage."), spawnRecord(),
			{ ...startedReply, text: "Started [the audit](ao://sessions/proj/proj-288)." },
		], vi.fn(), worker({ activity: { state: "active" } }), "worker", "completed", openSession, panel, bubbles);

		expect(screen.queryByTestId("subagent-team")).not.toBeInTheDocument();
		expect(panel.onAvailableChange).not.toHaveBeenCalledWith(true);
		expect(screen.getByTestId("spawned-agent")).toBeInTheDocument();
		await userEvent.click(screen.getByRole("link", { name: /Audit usage/ }));
		await userEvent.click(screen.getByRole("link", { name: /the audit/ }));
		expect(openSession.mock.calls).toEqual([["ao://sessions/proj/proj-288"], ["ao://sessions/proj/proj-288"]]);
		expect(panel.reveal).not.toHaveBeenCalled();
	});

	it("keeps the card of a worker a bot's chat spawned after it answers", () => {
		renderOrchestrator([
			automation("t1", 1, "Check current usage."), spawnRecord(), startedReply,
			report("t2", 3, "[done] [Audit usage](ao://sessions/proj/proj-288)\nFound 9 issues."),
			reply("t2", 4, "Noted."),
		], vi.fn(), worker(), "worker", "completed", undefined, undefined, true);
		expect(screen.getByTestId("spawned-agent")).toHaveTextContent("Audit usage");
	});

	it("marks a bot chat's worker card with the worker's state beside its name", () => {
		renderOrchestrator([automation("t1", 1, "Check current usage."), spawnRecord(), startedReply], vi.fn(), worker({ status: "working" }), "worker", "completed", undefined, undefined, true);
		const card = screen.getByTestId("spawned-agent");
		expect(card).toHaveTextContent(/^Audit usage, Working$/);
		expect(card.querySelector('[data-worker-state="working"]')).not.toBeNull();
	});

	it("draws a mentioned bot's later answer below the reply the turn already gave", () => {
		const answer: ConversationActivity = {
			kind: "activity", id: "bot", turnId: "t1", sequence: 13, revision: 0, activityKind: "system", status: "completed", createdAt: at(2),
			summary: "Found it.", detail: { event: "bot_reply", botReply: { name: "Bo", projectId: "web", sessionId: "web-1", status: "answered", text: "Found it." } },
		};
		renderOrchestrator([human("t1", 1, "Ask Bo."), reply("t1", 1, "Passed on."), answer], vi.fn(), [], "orchestrator", "completed", undefined, undefined, true);
		expect(screen.getByText("Passed on.").compareDocumentPosition(screen.getByText("Found it."))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
	});

	it("replaces a mentioned bot's working notice with its answer, and draws a failure as one line rather than its message", () => {
		const notice = (id: string, sequence: number, name: string, status: "working" | "answered" | "failed", text: string): ConversationActivity => ({
			kind: "activity", id, turnId: "t1", sequence, revision: 0, activityKind: "system", status: "completed", createdAt: at(2),
			summary: text, detail: { event: "bot_reply", botReply: { name, projectId: name, sessionId: `${name}-1`, status, text, mention: name } },
		});
		renderOrchestrator([
			human("t1", 1, "Ask Bo and Dee."),
			notice("bo-working", 2, "Bo", "working", "Bo is working on it."),
			notice("dee-working", 3, "Dee", "working", "Dee is working on it."),
			reply("t1", 1, "Passed on."),
			notice("bo-final", 13, "Bo", "answered", "Found it."),
		], vi.fn(), [], "orchestrator", "completed", undefined, undefined, true);
		expect(screen.getAllByText("Working on it…")).toHaveLength(1);
		expect(screen.getByText("Passed on.").compareDocumentPosition(screen.getByText("Working on it…"))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
		expect(screen.getByText("Found it.")).toBeInTheDocument();
		cleanup();

		renderOrchestrator([human("t1", 1, "Ask Dee."), notice("dee-final", 4, "Dee", "failed", "Dee could not answer: its turn failed. 500")], vi.fn(), [], "orchestrator", "completed", undefined, undefined, true);
		expect(screen.getByText("Dee didn't answer")).toBeInTheDocument();
		expect(screen.queryByText(/its turn failed/)).not.toBeInTheDocument();
		cleanup();

		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<BubbleReplies.Provider value>
						<ChatWorkspace
							snapshot={{
								...chatFixtureEmpty, latestSequence: 30,
								items: [human("t1", 1, "Work on it."), human("t2", 2, "@Bo look too."), { ...notice("bo-final", 30, "Bo", "answered", "Found it."), turnId: "t2" }],
								turns: [
									{ id: "t1", state: "running", providerTurnId: "provider-t1", requestedAt: at(1) },
									{ id: "t2", state: "queued", requestedAt: at(2) },
								],
							}}
							sessionRole="orchestrator"
						/>
					</BubbleReplies.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		expect(screen.getByText("Found it.")).toBeInTheDocument();
	});

	it("names a worker the session list does not have from its spawn record", () => {
		const record = { ...spawnRecord(), detail: { action: "session.spawned", operationId: "proj-288", targetSessionId: "proj-288", displayName: "Audit usage", harness: "codex", href: "ao://sessions/proj/proj-288" } };
		renderOrchestrator([automation("t1", 1, "Check current usage."), record, startedReply]);
		const row = screen.getByTestId("spawned-agent");
		expect(within(row).getByRole("img", { name: "codex" })).toBeInTheDocument();
		expect(within(row).getByRole("link", { name: /Audit usage/ })).toHaveAttribute("href", "ao://sessions/proj/proj-288");
		expect(row).not.toHaveTextContent("proj-288");
	});

	it("marks a hovered row by underlining its name, with no fill behind it", () => {
		renderOrchestrator([automation("t1", 1, "Check current usage."), spawnRecord(), startedReply], vi.fn(), worker());
		const row = screen.getByTestId("spawned-agent");
		const link = within(row).getByRole("link", { name: /Audit usage/ });
		expect(within(link).getByText("Audit usage")).toHaveClass("group-hover:underline");
		expect(`${row.className} ${link.className}`).not.toMatch(/\bhover:bg-|\bbg-/);
		expect(row.querySelector("svg.icon-arrow-up-right")).toBeNull();
	});

	it("draws a recorded spawn outside any turn as the worker's row", () => {
		renderOrchestrator([automation("t1", 1, "Check current usage."), spawnRecord("proj-288", undefined, 2)]);
		expect(screen.getByTestId("spawned-agent")).toHaveTextContent("proj-288");
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
	});

	it("draws a spawn filed under a rolled-back turn as the worker's row on its own", () => {
		const action: ConversationActivity = {
			kind: "activity", id: "ao-action:session.spawned:proj-9", turnId: "t2", sequence: 25, revision: 0, activityKind: "ao_action",
			status: "completed", summary: "Spawned an agent", createdAt: at(2),
			detail: { action: "session.spawned", operationId: "proj-9", targetSessionId: "proj-9" },
		};
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatWorkspace
						snapshot={{
							...chatFixtureEmpty, latestSequence: 25,
							items: [automation("t1", 1, "Check usage."), reply("t1", 1, "Checked."), action],
							turns: [
								{ id: "t1", state: "completed", providerTurnId: "provider-t1", requestedAt: at(1), completedAt: at(1) },
								{ id: "t2", state: "completed", providerTurnId: "provider-t2", requestedAt: at(2), completedAt: at(2), rolledBack: true },
							],
						}}
						sessionRole="orchestrator"
					/>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		expect(screen.getByTestId("spawned-agent")).toHaveTextContent("proj-9");
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
	});

	it("shows the row as soon as the daemon records the spawn, while the turn and its command still run", () => {
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnCommand("proj-288", "running"), spawnRecord()], vi.fn(), [], "orchestrator", "running");
		expect(screen.getByTestId("spawned-agent")).toBeInTheDocument();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
	});

	it("draws a row for a spawn only its command output names, beside a recorded one", () => {
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnCommand("proj-288"), spawnRecord("proj-289"), startedReply]);
		expect(screen.getAllByTestId("spawned-agent").map((row) => row.textContent)).toEqual([
			expect.stringContaining("proj-289"),
			expect.stringContaining("proj-288"),
		]);
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
	});

	it("folds a turn's failed spawn into Worked for, as one failed step", async () => {
		const reason = "The default account is signed out or now holds another login, and no other account is signed in.";
		const cmd = "ao spawn --project proj --name 'background config snapshot'";
		const approval: ConversationActivity = {
			kind: "activity", id: "t1-approval", turnId: "t1", sequence: 11, revision: 0, activityKind: "auto_review", status: "completed",
			summary: cmd, detail: { status: "approved", riskLevel: "medium", command: cmd }, createdAt: at(1),
		};
		const failedCall: ConversationActivity = {
			kind: "activity", id: "t1-spawn", turnId: "t1", sequence: 12, revision: 0, activityKind: "command", status: "failed",
			summary: cmd, detail: { command: cmd, exitCode: 1, output: reason }, createdAt: at(1),
		};
		const failedRecord: ConversationActivity = {
			kind: "activity", id: "ao-action:session.spawned:failed-1", turnId: "t1", sequence: 13, revision: 0, activityKind: "ao_action", status: "failed",
			summary: "Spawned an agent", createdAt: at(1), detail: { action: "session.spawned", operationId: "failed:req-1", error: reason },
		};
		renderOrchestrator([automation("t1", 1, "Check the config."), approval, failedCall, failedRecord, { ...reply("t1", 1, "I couldn't start the check."), sequence: 14 }]);

		// Folded, the turn shows only Worked for and the reply.
		expect(screen.queryByRole("button", { name: /Ran 2 tool calls/ })).not.toBeInTheDocument();
		expect(screen.queryByText(reason)).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole("button", { name: /^Worked for/ }));
		const run = await screen.findByRole("button", { name: /Ran 2 tool calls/ });
		expect(run).toHaveTextContent("1 failed");
		// The failed step stays inside its run until the run opens.
		expect(screen.queryByRole("button", { name: /Starting\s*background config snapshot\s*failed/ })).not.toBeInTheDocument();
		await userEvent.click(run);
		expect(await screen.findByRole("button", { name: /Starting\s*background config snapshot\s*failed/ })).toBeInTheDocument();
		expect(screen.getByText(reason)).toBeInTheDocument();
	});

	it("keeps a failed spawn the daemon recorded nothing for under the fold, like any failed call", () => {
		const cmd = "ao spawn --project proj --name 'background config snapshot'";
		const failedCall: ConversationActivity = {
			kind: "activity", id: "t1-spawn", turnId: "t1", sequence: 12, revision: 0, activityKind: "command", status: "failed",
			summary: cmd, detail: { command: cmd }, createdAt: at(1),
		};
		renderOrchestrator([automation("t1", 1, "Check the config."), failedCall, { ...reply("t1", 1, "I couldn't start the check."), sequence: 14 }]);
		// An older daemon, or a record that landed in another run: no step says why, so the
		// call that failed stays on screen.
		expect(screen.getByRole("button", { name: /background config snapshot/ })).toBeInTheDocument();
	});

	it("keeps a failed spawn as the action row that says so, inside Worked for", async () => {
		renderOrchestrator([automation("t1", 1, "Check current usage."), { ...spawnRecord("", undefined, 2, "failed"), detail: { action: "session.spawned", operationId: "failed:req-1", error: "project not found" } }]);
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole("button", { name: /^Worked for/ }));
		expect(await screen.findByText("Spawned an agent")).toBeInTheDocument();
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
	});

	it("drops the row once the worker reports", () => {
		renderOrchestrator([
			automation("t1", 1, "Check current usage."), spawnRecord(), startedReply,
			report("t2", 3, "[done] [Audit usage](ao://sessions/proj/proj-288)\nFound 9 issues across 6 files."),
			reply("t2", 4, "Noted."),
		], vi.fn(), worker());
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
	});

	it("leaves no empty space under the reply once every worker has answered", () => {
		renderOrchestrator([
			automation("t1", 1, "Check current usage."), spawnCommand(), spawnRecord(), startedReply,
			report("t2", 3, "[done] [Audit usage](ao://sessions/proj/proj-288)\nFound 9 issues across 6 files."),
			reply("t2", 4, "Noted."),
		], vi.fn(), worker());
		// The `ao spawn` output still names the worker, but nothing is left to wait on.
		expect(screen.queryByTestId("spawned-agents")).not.toBeInTheDocument();
		expect(document.querySelector("div.mt-2\\.5:empty")).toBeNull();
	});

	it("drops the termination of a worker its row already shows", () => {
		const terminated = { ...spawnRecord("proj-288", undefined, 20), id: "ao-action:session.terminated:proj-288", summary: "Terminated an agent", detail: { action: "session.terminated", operationId: "proj-288:generation:0", targetSessionId: "proj-288" } };
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnRecord(), startedReply, terminated], vi.fn(), worker({ status: "terminated", isTerminated: true }));
		expect(within(screen.getByTestId("spawned-agent")).getByText("Terminated")).toBeInTheDocument();
		expect(screen.queryByText("Terminated an agent")).not.toBeInTheDocument();
	});

	it("shows the kill of a worker that has already answered once, as its call", async () => {
		const terminated = { ...spawnRecord("proj-288", "t3", 52), id: "ao-action:session.terminated:proj-288", summary: "Terminated an agent", detail: { action: "session.terminated", operationId: "proj-288:generation:0", targetSessionId: "proj-288" } };
		renderOrchestrator([
			automation("t1", 1, "Check usage."), spawnRecord(), startedReply,
			report("t2", 3, "[done] [Audit usage](ao://sessions/proj/proj-288)\nFound 9 issues across 6 files."),
			reply("t2", 4, "Noted."),
			automation("t3", 5, "Stop the audit."), command("t3", 5, "ao session kill proj-288"), terminated, { ...reply("t3", 5, "Stopped it."), sequence: 53 },
		], vi.fn(), worker({ status: "terminated", isTerminated: true }));
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
		await userEvent.click(screen.getAllByRole("button", { name: /^Worked for/ }).at(-1)!);
		expect(await screen.findByText("Terminated")).toBeInTheDocument();
		// The daemon's record of the same kill would only repeat the call.
		expect(screen.queryByText("Terminated an agent")).not.toBeInTheDocument();
	});

	it("drops the record of a kill when a steer splits the turn between them", async () => {
		const steer: ConversationActivity = {
			kind: "activity", id: "steer-1", turnId: "t1", sequence: 11, revision: 0, activityKind: "system", status: "completed",
			summary: "Steer", createdAt: at(1), detail: { event: "steer", text: "Also tidy up." },
		};
		const terminated: ConversationActivity = {
			kind: "activity", id: "ao-action:session.terminated:proj-300", turnId: "t1", sequence: 12, revision: 0, activityKind: "ao_action",
			status: "completed", summary: "Terminated an agent", createdAt: at(1),
			detail: { action: "session.terminated", operationId: "proj-300:generation:0", targetSessionId: "proj-300" },
		};
		renderOrchestrator([automation("t1", 1, "Stop the audit."), command("t1", 1, "ao session kill proj-300"), steer, terminated, { ...reply("t1", 1, "Stopped it."), sequence: 13 }]);
		for (const row of screen.getAllByRole("button", { name: /^Worked for/ })) await userEvent.click(row);
		expect(await screen.findByText("Terminated")).toBeInTheDocument();
		expect(screen.queryByText("Terminated an agent")).not.toBeInTheDocument();
	});

	it("shows a termination no call in the turn made as a bare row, with only its session link", async () => {
		const terminated: ConversationActivity = {
			kind: "activity", id: "ao-action:session.terminated:proj-300", turnId: "t1", sequence: 12, revision: 0, activityKind: "ao_action",
			status: "completed", summary: "Terminated an agent", createdAt: at(1),
			detail: { action: "session.terminated", operationId: "proj-300:generation:0", targetSessionId: "proj-300", displayName: "Audit usage", harness: "claude-code", href: "ao://sessions/proj/proj-300" },
		};
		renderOrchestrator([automation("t1", 1, "Stop the audit."), command("t1", 1, "ao session ls"), terminated, { ...reply("t1", 1, "Stopped it."), sequence: 13 }]);
		await userEvent.click(screen.getByRole("button", { name: /^Worked for/ }));
		await userEvent.click(await screen.findByRole("button", { name: /^Ran 1 tool call/ }));
		const row = await screen.findByRole("button", { name: /^Terminated an agent,/ });
		expect(row).not.toHaveAttribute("aria-expanded");
		expect(screen.queryByText("claude-code")).not.toBeInTheDocument();
		expect(screen.getByRole("link", { name: "Open worker" })).toBeInTheDocument();
	});

	it("keeps a termination of a worker this chat did not spawn, and a failed one", () => {
		const terminated = (id: string, sequence: number, status: ConversationActivity["status"]): ConversationActivity => ({
			kind: "activity", id: `ao-action:session.terminated:${id}`, sequence, revision: 0, activityKind: "ao_action",
			status, summary: "Terminated an agent", createdAt: at(1),
			detail: { action: "session.terminated", operationId: `${id}:generation:0`, targetSessionId: id },
		});
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnRecord("proj-288", undefined, 2), terminated("proj-288", 3, "failed"), terminated("proj-300", 4, "completed")]);
		// The failed one says it failed; the other worker has no row to say it ended.
		expect(screen.getByText("Terminated 2 agents")).toBeInTheDocument();
	});

	it("keeps a working worker's row to its state, with the stage the daemon names on its hover card", async () => {
		const workspaces = worker({ status: "working", activity: { state: "active" }, displayStatus: "Fixing CI failures", createdAt: new Date(Date.now() - 90_000).toISOString() });
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnRecord(), startedReply], vi.fn(), workspaces);
		const row = screen.getByTestId("spawned-agent");
		expect(row).toHaveTextContent("Working");
		expect(row).not.toHaveTextContent("1m");
		// One short line per worker: the stage waits on the card.
		expect(row).not.toHaveTextContent("Fixing CI failures");
		await userEvent.hover(within(row).getByRole("link", { name: /Audit usage/ }));
		expect(await screen.findByRole("status", { name: "Audit usage, Fixing CI failures" })).toBeInTheDocument();
	});

	it("says on the hover card why a worker's start failed", async () => {
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnRecord(), startedReply], vi.fn(), worker({ provisionState: "failed", provisionError: "worktree add failed" }));
		const row = screen.getByTestId("spawned-agent");
		expect(row).toHaveTextContent("Start failed");
		expect(row).not.toHaveTextContent("worktree add failed");
		await userEvent.hover(within(row).getByRole("link", { name: /Audit usage/ }));
		expect(await screen.findByText("worktree add failed")).toBeInTheDocument();
	});

	it("does not repeat the state as the stage", () => {
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnRecord(), startedReply], vi.fn(), worker({ status: "working", activity: { state: "active" }, displayStatus: "Working" }));
		expect(within(screen.getByTestId("spawned-agent")).getAllByText(/Working/)).toHaveLength(1);
	});

	it.each([
		["provisioning", { provisionState: "provisioning" }, "Starting", true],
		["active", { status: "working", activity: { state: "active" } }, "Working", true],
		["idle", { status: "idle", activity: { state: "idle" } }, "Idle", false],
		["exited", { status: "exited", activity: { state: "exited" } }, "Exited", false],
		["terminated", { status: "terminated", isTerminated: true }, "Terminated", false],
		["terminated while waiting for input", { status: "terminated", isTerminated: true, activity: { state: "waiting_input" } }, "Terminated", false],
		["failed start", { provisionState: "failed" }, "Start failed", false],
		["status needs input", { status: "needs_input" }, "Needs input", false],
		["PR waiting input", { status: "needs_input", prs: [{ number: 94, state: "open", ci: "pending", review: "pending", mergeability: "unknown" }] }, "Needs input", false],
		["activity waiting input", { activity: { state: "waiting_input" } }, "Needs input", false],
		["activity blocked", { activity: { state: "blocked" } }, "Needs input", false],
		["checking", { statusReadiness: "checking" }, "Checking", false],
		["PR in review", { status: "idle", activity: { state: "idle" }, kanbanColumn: "needs_review", displayStatus: "Needs human review" }, "In review", false],
		["PR ready", { status: "idle", activity: { state: "idle" }, kanbanColumn: "ready", displayStatus: "Mergeable" }, "Ready to merge", false],
		["PR merged", { status: "idle", activity: { state: "idle" }, kanbanColumn: "ready", displayStatus: "Merged" }, "Merged", false],
		["PR with failing CI", { status: "idle", activity: { state: "idle" }, displayStatus: "CI failing" }, "CI failing", false],
		["working with a PR", { status: "working", activity: { state: "active" }, kanbanColumn: "needs_review", displayStatus: "Needs human review" }, "Working", true],
		["unavailable", { statusReadiness: "unavailable" }, "Status unavailable", false],
		["missing", null, "Status unavailable", false],
	] as const)("shows %s child state without a false spinner", (_case, child, label, spinning) => {
		const workspaces = child ? worker(child) : ([{ id: "proj", name: "proj", path: "/tmp/proj", sessions: [] }] as unknown as WorkspaceSummary[]);
		renderOrchestrator([automation("t1", 1, "Check usage."), spawnCommand(), startedReply], vi.fn(), workspaces);
		const line = within(screen.getByTestId("spawned-agent")).getByText(label).parentElement;
		expect(line?.querySelector('[data-testid="lattice-loader"]') !== null).toBe(spinning);
	});

	it("draws each report of a batch as its own message, and the answer as a normal reply", () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Check regressions](ao://sessions/proj/proj-288)\nOne strong candidate: #7043\n\n[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."),
			command("t1", 1, "gh pr merge 7054"),
			reply("t1", 2, "Merged [#7054](https://github.com/o/r/pull/7054). Close #7043 too?"),
		]);

		expect(screen.getAllByTestId("worker-message").map((message) => message.textContent)).toEqual([
			expect.stringContaining("Check regressions"), expect.stringContaining("Menus"),
		]);
		expect(screen.queryByText(/Reports since your previous turn/)).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: /^Worked for/ })).toBeInTheDocument();
		expect(screen.getByText("#7054").closest("[data-chat-message-role]")).toHaveAttribute("data-chat-message-role", "assistant");
	});


	it("opens a subagent's report in an ordinary chat", async () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Review](ao://sessions/proj/proj-9)\nTwo bugs."),
			reply("t1", 2, "Fixed both."),
		], vi.fn(), [], "worker");

		await userEvent.click(screen.getByRole("button", { name: "1 Agent Report" }));
		expect(screen.getByTestId("worker-update")).toHaveTextContent("Two bugs");
	});

	it("keeps an answer that asks the user something as the full reply", () => {
		renderOrchestrator([
			report("t1", 1, "[needs_input] [iOS pages](ao://sessions/proj/proj-286)\nTunnel or loopback?"),
			command("t1", 1, "ao session logs proj-286"),
			reply("t1", 2, "Checked its logs.\n\nShould it load over the tunnel?"),
		]);

		expect(screen.queryByTestId("orchestrator-reply")).not.toBeInTheDocument();
		expect(screen.getByText("Checked its logs.")).toBeInTheDocument();
		expect(screen.getByText("Should it load over the tunnel?")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: /^Worked for/ })).toBeInTheDocument();
	});

	it("draws an older worker message that names its sender only in its prefix as a row titled by the session", () => {
		const workspaces = [{
			id: "proj", name: "proj", path: "/tmp/proj",
			sessions: [{ id: "proj-187", workspaceId: "proj", title: "PR 5051 rebase", provider: "codex", kind: "worker", status: "idle", prs: [] }],
		}] as unknown as WorkspaceSummary[];
		renderOrchestrator([
			automation("t1", 1, "[from proj-187] Rebased #5051; disk full during validation, retrying."),
			reply("t1", 2, "Should I free some disk?"),
		], vi.fn(), workspaces);

		const row = screen.getByTestId("worker-message");
		expect(row).toHaveTextContent("PR 5051 rebase");
		expect(row).toHaveTextContent("Rebased #5051");
		expect(row).not.toHaveTextContent("[from");
		expect(within(row).getByRole("link", { name: "PR 5051 rebase" })).toHaveAttribute("href", "ao://sessions/proj/proj-187");
	});

	it("folds AO's task-naming prompt into a row that names the task it produced", () => {
		renderOrchestrator([
			automation("t1", 1, "AO TASK TITLE UPDATE\nChoose a concise task title from the brief and run:\nao session rename proj-150 \"<title>\""),
			command("t1", 1, 'ao session rename proj-150 "Chat Link Browser"'),
			reply("t1", 2, "Renamed the worker task to **Chat Link Browser**."),
		]);

		expect(screen.getByText(/New task named/)).toHaveTextContent("New task named Chat Link Browser");
		expect(screen.queryByText(/AO TASK TITLE UPDATE/)).not.toBeInTheDocument();
	});

	it("draws the reports sent with a human message under it", () => {
		const envelope = [
			"Reports since your previous turn:", "",
			"[needs_input] [iOS pages](ao://sessions/proj/proj-286)", "Tunnel or loopback?", "",
			"[done] [Menus](ao://sessions/proj/proj-285)", "Menus render.",
		].join("\n");
		const human: ConversationMessage = {
			kind: "message", id: "t1-human", turnId: "t1", sequence: 10, revision: 0, role: "user", origin: "human",
			streaming: false, createdAt: at(1), text: `How is it going?\n\n<ao-worker-reports>\n${envelope}\n</ao-worker-reports>`,
		};
		renderOrchestrator([human, reply("t1", 2, "Both moved.")]);

		expect(screen.getByText("How is it going?")).toBeInTheDocument();
		expect(screen.getAllByTestId("worker-message")).toHaveLength(2);
		expect(screen.getByText("needs you")).toBeInTheDocument();
		expect(screen.queryByText(/ao-worker-reports/)).not.toBeInTheDocument();
	});


	it("keeps reports a worker's steer carried under that steer after the turn settles", () => {
		const prompt: ConversationMessage = {
			kind: "message", id: "run-human", turnId: "run", sequence: 10, revision: 0, role: "user", origin: "human",
			streaming: false, createdAt: at(1), text: "How are the workers doing?",
		};
		const steer: ConversationActivity = {
			kind: "activity", id: "steer-1", turnId: "run", sequence: 12, revision: 0, activityKind: "system", status: "completed",
			summary: "Steer", createdAt: at(1), detail: { event: "steer", senderSessionId: "proj-7", senderDisplayName: "Menus", text: "Rebased." },
		};
		const carried = report("t-report", 1, "[needs_input] [iOS pages](ao://sessions/proj/proj-286)\nTunnel or loopback?");
		// Work before the steer, so the steer arrives mid-turn rather than with the prompt.
		const items: ConversationItem[] = [prompt, { ...command("run", 1, "ao status"), sequence: 11 }, steer, { ...carried, sequence: 13 }, reply("run", 2, "Both moved.")];
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatWorkspace
						snapshot={{
							...chatFixtureEmpty, latestSequence: 22, items,
							// The batched report turn is not among the snapshot's turns, as the daemon sends it.
							turns: [{ id: "run", state: "completed", providerTurnId: "provider-run", requestedAt: at(1), completedAt: at(2) }],
							batchedDeliveries: [{ turnId: "t-report", deliveredWithTurnId: "run", steerActivityId: "steer-1" }],
						}}
						sessionRole="orchestrator"
					/>
				</TooltipProvider>
			</QueryClientProvider>,
		);

		expect(screen.getByText("iOS pages")).toBeInTheDocument();
	});

	it("draws a report the user's steer carried", () => {
		const prompt: ConversationMessage = {
			kind: "message", id: "run-human", turnId: "run", sequence: 10, revision: 0, role: "user", origin: "human",
			streaming: false, createdAt: at(1), text: "How are the workers doing?",
		};
		const steer: ConversationActivity = {
			kind: "activity", id: "steer-1", turnId: "run", sequence: 12, revision: 0, activityKind: "system", status: "completed",
			summary: "Also check the docs.", createdAt: at(1), detail: { event: "steer", text: "Also check the docs." },
		};
		const carried = report("t-report", 1, "[needs_input] [iOS pages](ao://sessions/proj/proj-286)\nTunnel or loopback?");
		const items: ConversationItem[] = [prompt, { ...command("run", 1, "ao status"), sequence: 11 }, steer, { ...carried, sequence: 13 }, reply("run", 2, "Both moved.")];
		renderSnapshot({
			...chatFixtureEmpty, latestSequence: 22, items,
			turns: [{ id: "run", state: "completed", providerTurnId: "provider-run", requestedAt: at(1), completedAt: at(2) }],
			batchedDeliveries: [{ turnId: "t-report", deliveredWithTurnId: "run", steerActivityId: "steer-1" }],
		});

		expect(screen.getByTestId("worker-message")).toHaveTextContent("needs you");
	});

	it("still shows the work of a turn that answered with tools only", () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render above the browser"),
			command("t1", 1, "gh pr merge 7054"),
		]);

		expect(screen.getByTestId("worker-message")).toHaveTextContent("Menus");
		expect(screen.queryByTestId("orchestrator-reply")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: /^Worked for/ })).toBeInTheDocument();
	});
});

function human(turnId: string, minute: number, text: string): ConversationMessage {
	return {
		kind: "message", id: `${turnId}-human`, turnId, sequence: minute * 10, revision: 0, role: "user", origin: "human",
		streaming: false, createdAt: at(minute), text,
	};
}

function orchestratorView() {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	queryClient.setQueryData(workspaceQueryKey, []);
	return (value: ConversationSnapshot, request?: { id: string; text: string; messageId: string }) => (
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<ChatWorkspace snapshot={value} sessionRole="orchestrator" annotationNavigationRequest={request} />
			</TooltipProvider>
		</QueryClientProvider>
	);
}

function renderSnapshot(value: ConversationSnapshot) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	queryClient.setQueryData(workspaceQueryKey, []);
	render(
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<ChatWorkspace snapshot={value} sessionRole="orchestrator" />
			</TooltipProvider>
		</QueryClientProvider>,
	);
}

describe("worker turns in the orchestrator chat", () => {
	it("shows each worker message on one line that opens, with the orchestrator's answer under it as a normal reply", async () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render.\nThey open above the browser."),
			reply("t1", 2, "Menus are done."),
			automation("t2", 3, "[from proj-187] Rebased #5051 cleanly."),
			reply("t2", 4, "Merged the rebased #5051 after CI went green."),
			human("t3", 5, "How is the browser work going?"),
			reply("t3", 6, "Both are in."),
		]);

		const shown = ["Menus render.", "Menus are done.", "Rebased #5051 cleanly", "Merged the rebased #5051 after CI went green.", "How is the browser work going?", "Both are in."].map((text) => screen.getByText(text));
		for (const [index, node] of shown.slice(1).entries()) {
			expect(shown[index]!.compareDocumentPosition(node) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		}
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
		const message = screen.getAllByTestId("worker-message")[0]!;
		expect(message).toHaveTextContent(/Menusdone/);
		expect(within(message).queryByText(/They open above the browser/)).not.toBeInTheDocument();
		await userEvent.click(within(message).getByRole("button"));
		expect(within(message).getByText(/They open above the browser/)).toBeInTheDocument();
	});


	// A worker's report often finishes the user's plan: the turn it opens shows the
	// checklist ticked off, which is how the user sees the task is done.
	it("keeps the worker turn that completes the plan in view", () => {
		const value = snapshot([
			human("t1", 1, "Strip the fixed palette."),
			reply("t1", 2, "Started paperclip-42 on it."),
			report("t2", 3, "[done] [Palette](ao://sessions/proj/proj-42)\nPalette stripped."),
			reply("t2", 4, "Worker paperclip-42 is idle; close-out sent."),
		]);
		value.turns[0]!.plan = { spansTurns: true, superseded: true, steps: [{ text: "Strip the palette", status: "in_progress", worked: true }] };
		value.turns[1]!.plan = { spansTurns: true, steps: [{ text: "Strip the palette", status: "completed", worked: true }] };
		render(orchestratorView()(value));

		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
		expect(screen.getByText("Worker paperclip-42 is idle; close-out sent.")).toBeInTheDocument();
		expect(screen.getByText("Strip the palette")).toBeInTheDocument();
	});

	// The orchestrator answers a report by spawning another worker. That worker's line
	// is under the turn until it answers, so the turn stays in view until then.
	const spawnedFixCi: ConversationActivity = {
		kind: "activity", id: "ao-action:session.spawned:proj-290", turnId: "t1", sequence: 15, revision: 0, activityKind: "ao_action",
		status: "completed", summary: "Spawned an agent", createdAt: at(1),
		detail: { action: "session.spawned", operationId: "proj-290", targetSessionId: "proj-290", displayName: "Fix CI" },
	};
	const spawnedInBackground = [
		report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render above the browser."),
		spawnedFixCi,
		reply("t1", 2, "Started Fix CI."),
	];

	it("keeps a background turn in view while a worker it spawned has not answered", () => {
		renderOrchestrator(spawnedInBackground);
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
		expect(screen.getByTestId("spawned-agent")).toHaveTextContent("Fix CI");
	});

	it("drops that row once the worker it spawned reports", () => {
		renderOrchestrator([
			...spawnedInBackground,
			report("t2", 3, "[done] [Fix CI](ao://sessions/proj/proj-290)\nCI is green."),
			reply("t2", 4, "Noted."),
		]);
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
	});

	// A worker that is killed, exits, never starts or is deleted sends no report, so nothing
	// would ever take its row down or let its turn fold.
	const fixCi = (overrides: Record<string, unknown> | null) => [{
		id: "proj", name: "proj", path: "/tmp/proj",
		sessions: overrides ? [{ id: "proj-290", workspaceId: "proj", title: "Fix CI", provider: "codex", kind: "worker", status: "idle", prs: [], ...overrides }] : [],
	}] as unknown as WorkspaceSummary[];
	const laterTurn = [
		report("t2", 3, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus also close on Escape."),
		reply("t2", 4, "Noted."),
	];

	it.each([
		["terminated", { status: "terminated", isTerminated: true }],
		["exited", { status: "exited", activity: { state: "exited" } }],
		["never started", { provisionState: "failed" }],
		["gone from the session list", null],
	] as const)("lets go of a worker that %s without reporting once a later turn starts", (_case, session) => {
		renderOrchestrator([...spawnedInBackground, ...laterTurn], vi.fn(), fixCi(session));
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
	});

	it("puts the spawn of a worker that ended without reporting back into its turn's work", async () => {
		renderOrchestrator([
			automation("t1", 1, "Fix CI."), spawnedFixCi, { ...reply("t1", 1, "Started Fix CI."), sequence: 16 },
			automation("t2", 3, "Thanks."), reply("t2", 4, "Anytime."),
		], vi.fn(), fixCi({ status: "terminated", isTerminated: true }));
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
		await userEvent.click(screen.getAllByRole("button", { name: /^Worked for/ })[0]!);
		// The same row it had under the reply, not the record's name, harness and status.
		const row = await screen.findByTestId("spawned-agent");
		expect(within(row).getByRole("link", { name: /Fix CI/ })).toBeInTheDocument();
		expect(within(row).getByText("Terminated")).toBeInTheDocument();
		expect(row.tagName).toBe("DIV");
		expect(row.querySelector("svg.icon-corner-down-right")).not.toBeNull();
		expect(screen.queryByText("Spawned an agent")).not.toBeInTheDocument();
		expect(screen.queryByRole("link", { name: "Open worker" })).not.toBeInTheDocument();
	});

	it("keeps an ended worker's row while its turn is still the last", () => {
		renderOrchestrator(spawnedInBackground, vi.fn(), fixCi({ status: "terminated", isTerminated: true }));
		expect(within(screen.getByTestId("spawned-agent")).getByText("Terminated")).toBeInTheDocument();
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
	});

	it("keeps a worker that is still running after a later turn starts", () => {
		renderOrchestrator([...spawnedInBackground, ...laterTurn], vi.fn(), fixCi({ status: "working", activity: { state: "active" } }));
		expect(screen.getByTestId("spawned-agent")).toHaveTextContent("Fix CI");
	});

	it("shows the termination of a worker whose row has gone", async () => {
		const terminated: ConversationActivity = {
			kind: "activity", id: "ao-action:session.terminated:proj-290", turnId: "t2", sequence: 31, revision: 0, activityKind: "ao_action",
			status: "completed", summary: "Terminated an agent", createdAt: at(3),
			detail: { action: "session.terminated", operationId: "proj-290:generation:0", targetSessionId: "proj-290" },
		};
		renderOrchestrator([...spawnedInBackground, automation("t2", 3, "Stop Fix CI."), terminated, reply("t2", 4, "Stopped it.")], vi.fn(), fixCi({ status: "terminated", isTerminated: true }));
		expect(screen.queryByTestId("spawned-agent")).not.toBeInTheDocument();
		await userEvent.click(screen.getAllByRole("button", { name: /^Worked for/ }).at(-1)!);
		expect(await screen.findByText("Terminated an agent")).toBeInTheDocument();
	});

	it("merges account failures in a row under one notice", () => {
		const base = snapshot([1, 3].map((minute) => report(`t${minute}`, minute, `[checkpoint] [iOS pages](ao://sessions/proj/proj-286)\nStep ${minute}.`)));
		renderSnapshot({ ...base, turns: base.turns.map((turn) => ({ ...turn, state: "failed", errorMessage: "You've hit your usage limit.", usageLimit: { autoResume: false } })) });
		expect(screen.getByRole("button", { name: /^1 earlier update failed the same way/ })).toBeInTheDocument();
		expect(screen.getAllByTestId("usage-limit-marker")).toHaveLength(1);
	});


	it("keeps a background turn that asked the user something in view when it then failed on the account", () => {
		const base = snapshot([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."),
			reply("t1", 2, "Should I close #8906?"),
			report("t2", 3, "[done] [Docs](ao://sessions/proj/proj-287)\nDocs build."),
			reply("t2", 4, "Noted."),
		]);
		renderSnapshot({
			...base,
			turns: base.turns.map((turn) => turn.id === "t1" ? { ...turn, state: "failed", errorMessage: "You've hit your usage limit.", usageLimit: { autoResume: false } } : turn),
		});
		expect(screen.getByText("Should I close #8906?")).toBeInTheDocument();
	});

	it("merges repeated failures with the same error into one line above the latest", async () => {
		const items = [1, 3, 5].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]);
		const base = snapshot(items);
		renderSnapshot({
			...base,
			turns: base.turns.map((turn, index) => ({ ...turn, state: "failed", errorMessage: `You've hit your usage limit. Try again at 9:2${index} AM.` })),
		});

		expect(screen.getByRole("button", { name: /^2 earlier updates failed the same way/ })).toBeInTheDocument();
		expect(screen.getAllByText(/You've hit your usage limit/)).toHaveLength(1);
		expect(screen.getByText(/Try again at 9:22 AM/)).toBeInTheDocument();
	});

	it("draws the orchestrator's replacement as one notice that opens to its goodbye", async () => {
		renderOrchestrator([
			automation("t1", 1, "AO is replacing this project orchestrator. Stop coordinating new work now and hand off."),
			reply("t1", 2, "Handing off to the next orchestrator."),
		]);
		const notice = screen.getByRole("button", { name: /The orchestrator agent is being replaced/ });
		expect(screen.queryByText("Handing off to the next orchestrator.")).not.toBeInTheDocument();
		await userEvent.click(notice);
		expect(screen.getByText("Handing off to the next orchestrator.")).toBeInTheDocument();
		expect(screen.getAllByText(/The orchestrator agent is being replaced/)).toHaveLength(1);
	});

	it("keeps a reply that ends in a full-width question mark in view", () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."),
			reply("t1", 2, "#5051をマージしますか？"),
		]);
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
	});

	it("keeps a reply that ends in a question inside Japanese quotes in view", () => {
		renderOrchestrator([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."),
			reply("t1", 2, "「マージしますか？」"),
		]);
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
	});

	it("keeps a failed turn whose report still needs the user out of the merged failures", () => {
		const base = snapshot([
			report("t1", 1, "[needs_input] [iOS pages](ao://sessions/proj/proj-286)\nTunnel or loopback?"),
			report("t3", 3, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."),
		]);
		renderSnapshot({ ...base, turns: base.turns.map((turn) => ({ ...turn, state: "failed", errorMessage: "You've hit your usage limit." })) });
		expect(screen.queryByRole("button", { name: /failed the same way/ })).not.toBeInTheDocument();
		expect(screen.getByText("needs you")).toBeInTheDocument();
	});

	it("keeps a failed turn whose reply asks the user out of the merged failures", () => {
		const base = snapshot([
			report("t1", 1, "[done] [Menus](ao://sessions/proj/proj-285)\nMenus render."), reply("t1", 2, "Should I close the PR?"),
			report("t3", 3, "[done] [Menus](ao://sessions/proj/proj-285)\nStep 3."),
		]);
		renderSnapshot({ ...base, turns: base.turns.map((turn) => ({ ...turn, state: "failed", errorMessage: "Provider returned HTTP 500." })) });
		expect(screen.queryByRole("button", { name: /failed the same way/ })).not.toBeInTheDocument();
		expect(screen.getByText("Should I close the PR?")).toBeInTheDocument();
	});

	it("keeps failures whose errors differ apart", () => {
		const base = snapshot([1, 3].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]));
		renderSnapshot({ ...base, turns: base.turns.map((turn, index) => ({ ...turn, state: "failed", errorMessage: `Provider returned HTTP ${index ? 500 : 429}.` })) });
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
		expect(screen.getByText(/HTTP 429/)).toBeInTheDocument();
	});

	it("keeps failures apart when they differ only in a file position", () => {
		const base = snapshot([1, 3].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]));
		renderSnapshot({ ...base, turns: base.turns.map((turn, index) => ({ ...turn, state: "failed", errorMessage: `TypeError at worker.ts:${index ? "88:10" : "12:34"}` })) });
		expect(screen.queryByRole("button", { name: /failed the same way/ })).not.toBeInTheDocument();
	});

	it("merges failures that differ only in an ISO time", () => {
		const base = snapshot([1, 3].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]));
		renderSnapshot({ ...base, turns: base.turns.map((turn, index) => ({ ...turn, state: "failed", errorMessage: `Rate limited until 2026-11-22T10:0${index}:00.123+05:30.` })) });
		expect(screen.getByRole("button", { name: /^1 earlier update failed the same way/ })).toBeInTheDocument();
	});

	it("keeps failures apart when the field after a timestamp differs", () => {
		const base = snapshot([1, 3].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]));
		renderSnapshot({ ...base, turns: base.turns.map((turn, index) => ({ ...turn, state: "failed", errorMessage: `Provider error: {"time":"2026-11-22T10:0${index}:00Z","status":${index ? 500 : 429}}` })) });
		expect(screen.queryByRole("button", { name: /failed the same way/ })).not.toBeInTheDocument();
	});

	it("keeps paging back to a quote while older pages load", async () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		const onLoadOlder = vi.fn();
		const request = { id: "quote:1", text: "Ship it?", messageId: "t1-human" };
		const turn = (minute: number) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`), reply(`t${minute}`, minute, "Noted.")];
		const page = (minutes: number[]): ConversationSnapshot => ({ ...snapshot(minutes.flatMap(turn)), hasMoreBefore: true, oldestSequence: minutes[0]! * 10 });
		const view = (value: ConversationSnapshot) => (
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatWorkspace snapshot={value} sessionRole="orchestrator" hasOlder onLoadOlder={onLoadOlder} annotationNavigationRequest={request} />
				</TooltipProvider>
			</QueryClientProvider>
		);
		const { rerender } = render(view(page([30, 31])));
		await waitFor(() => expect(onLoadOlder).toHaveBeenCalledTimes(1));
		rerender(view(page([20, 21, 30, 31])));
		await waitFor(() => expect(onLoadOlder).toHaveBeenCalledTimes(2));
		expect(screen.queryByText(/no longer available/)).not.toBeInTheDocument();
	});

	it("keeps worker turns apart at the gap before a distant find result", async () => {
		const turn = (minute: number, text = "Noted.") => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`), reply(`t${minute}`, minute, text)];
		const old = snapshot(turn(1, "Found the needle."));
		const recent: ConversationSnapshot = { ...snapshot([...turn(5), ...turn(6)]), hasMoreBefore: true, oldestSequence: 50 };
		const hit = { messageId: "t1-reply", revision: 0, sequence: 12, block: 0, start: 10, end: 16 };
		const get = vi.fn(async (path: string) => ({ data: path.endsWith("find-window")
			? { ...old, controller: "ready", messages: old.items.filter((item) => item.kind === "message"), activities: old.items.filter((item) => item.kind === "activity") }
			: { conversationId: recent.conversationId, transcriptRevision: "gap", occurrences: [hit], total: 1 }, response: new Response() }));
		try {
			vi.spyOn(clientForSessionHost(), "GET").mockImplementation(get as never);
			vi.spyOn(HTMLElement.prototype, "getClientRects").mockReturnValue([{ top: 0, bottom: 100 }] as unknown as DOMRectList);
			vi.spyOn(Range.prototype, "getBoundingClientRect").mockReturnValue({ top: 20, bottom: 30, height: 10 } as DOMRect);
			renderSnapshot(recent);
			const log = screen.getByRole("log");
			log.focus();
			fireEvent.keyDown(log, { key: "f", ctrlKey: true });
			fireEvent.change(await screen.findByRole("searchbox"), { target: { value: "needle" } });
			await screen.findByText("Messages in between aren't loaded");
			expect(screen.getAllByTestId("worker-message")).toHaveLength(3);
		} finally { vi.restoreAllMocks(); }
	});

	it("leaves worker turns that stopped short in view without calling them failed", () => {
		const base = snapshot([1, 3].flatMap((minute) => [report(`t${minute}`, minute, `[done] [Menus](ao://sessions/proj/proj-285)\nStep ${minute}.`)]));
		renderSnapshot({ ...base, turns: base.turns.map((turn) => ({ ...turn, state: "interrupted" })) });
		expect(screen.queryByTestId("background-updates")).not.toBeInTheDocument();
	});

	it("leaves a replacement that failed in view", () => {
		const base = snapshot([automation("t1", 1, "AO is replacing this project orchestrator. Stop coordinating new work now and hand off.")]);
		renderSnapshot({ ...base, turns: base.turns.map((turn) => ({ ...turn, state: "failed", errorMessage: "Authentication required." })) });
		expect(screen.getByText(/Authentication required/)).toBeInTheDocument();
	});

});

describe("agent messages around the user's turns", () => {
	const steer = (id: string, sequence: number, text: string, sender?: string): ConversationActivity => ({
		kind: "activity", id, turnId: "h", sequence, revision: 0, activityKind: "system", status: "completed", summary: text, createdAt: at(Math.floor(sequence / 10)),
		detail: { event: "steer", text: sender ? `[from ${sender}] ${text}` : text, ...(sender ? { senderSessionId: sender } : {}) },
	});
	const withStates = (items: ConversationItem[], states: Record<string, "queued" | "running">, extra: Partial<ConversationSnapshot> = {}): ConversationSnapshot => {
		const base = snapshot(items);
		return {
			...base, ...extra,
			turns: base.turns.map((turn) => states[turn.id] === "queued"
				? { ...turn, state: "queued" as const, providerTurnId: undefined, completedAt: undefined }
				: states[turn.id] === "running" ? { ...turn, state: "running" as const, completedAt: undefined } : turn),
		};
	};
	const turnItems = (): ConversationItem[] => [
		human("h", 1, "Ship the shop changes."),
		{ ...command("h", 1, "ao status"), sequence: 11 },
		steer("s1", 20, "Design checkpoint verified.", "proj-7"),
		steer("s2", 21, "Draft PR created.", "proj-8"),
		steer("u1", 22, "Also check the logo link."),
		{ ...command("h", 2, "gh pr view 53"), id: "h-command-2", sequence: 23 },
		steer("s3", 24, "Fixes pushed.", "proj-7"),
		{
			kind: "activity", id: "ask", turnId: "h", sequence: 25, revision: 0, activityKind: "approval", status: "completed", summary: "Run a command",
			detail: { command: "npm test", decision: "approved" }, createdAt: at(2),
		} as ConversationActivity,
		steer("s4", 26, "Integration passed.", "proj-7"),
		steer("s5", 27, "Final head pushed.", "proj-7"),
	];

	it("shows agent messages that reach the user's running turn where they arrived", () => {
		renderSnapshot(withStates(turnItems(), { h: "running" }));
		expect(screen.getAllByTestId("worker-message")).toHaveLength(5);
		expect(screen.getByText("Also check the logo link.")).toBeInTheDocument();
		expect(screen.getByText("npm test")).toBeInTheDocument();
	});


	it("shows agent messages waiting behind the user's turn as queued", () => {
		renderSnapshot(withStates([
			human("h", 3, "Ship the shop changes."),
			automation("a1", 4, "[from proj-7] Checkpoint one."),
		], { h: "running", a1: "queued" }));
		expect(screen.getByTestId("worker-message")).toHaveTextContent("Checkpoint one");
		expect(screen.getByText(/^Queued/)).toBeInTheDocument();
	});


	it("shows the reports a steer carried as messages under it", () => {
		renderSnapshot(withStates([
			human("h", 1, "Ship the shop changes."),
			{ ...command("h", 1, "ao status"), sequence: 11 },
			steer("s1", 20, "Please continue\n\n<ao-worker-reports>\nReports since your previous turn:\n\n[checkpoint] [Menus](ao://sessions/proj/proj-285)\nMenus render.\n</ao-worker-reports>\n"),
			steer("v1", 30, "[via Slack #c1] Is the shop live?\n\n<ao-worker-reports>\nReports since your previous turn:\n\n[checkpoint] [Menus](ao://sessions/proj/proj-285)\nMenus render.\n</ao-worker-reports>\n"),
		], { h: "running" }));
		expect(screen.getByText("Please continue")).toBeInTheDocument();
		expect(screen.getByText(/Is the shop live\?/)).toBeInTheDocument();
		expect(screen.getAllByTestId("worker-message")).toHaveLength(2);
		expect(screen.queryByText(/ao-worker-reports/)).not.toBeInTheDocument();
	});
});

describe("agent messages in a worker chat", () => {
	const workspaces = [{
		id: "proj", name: "proj", path: "/tmp/proj",
		sessions: [
			{ id: "proj-1", workspaceId: "proj", title: "Orchestrator", provider: "codex", kind: "orchestrator", status: "working", prs: [] },
			{ id: "proj-7", workspaceId: "proj", title: "Sibling worker", provider: "codex", kind: "worker", status: "idle", prs: [] },
		],
	}] as unknown as WorkspaceSummary[];
	const sent = (text: string, sender: string): ConversationMessage => ({
		...automation("t1", 1, `[from ${sender}] ${text}`), senderSessionId: sender, senderProjectId: "proj",
	});

	it("draws the orchestrator's message under its name, linked to its session", () => {
		renderOrchestrator([sent("Keep the draft local until Dhruv approves.", "proj-1"), reply("t1", 2, "Kept it local.")], vi.fn(), workspaces, "worker");

		const message = screen.getByTestId("agent-message");
		expect(message).toHaveTextContent("Keep the draft local until Dhruv approves.");
		expect(message).not.toHaveTextContent("[from");
		expect(within(message).getByRole("link", { name: "Orchestrator" })).toHaveAttribute("href", "ao://sessions/proj/proj-1");
	});

	it("marks the paths in its plain prose as code and links the sessions it names", () => {
		renderOrchestrator([sent("Compare /tmp/proj/.ao/shot.png with proj-7, then report.", "proj-1"), reply("t1", 2, "On it.")], vi.fn(), workspaces, "worker");

		const message = screen.getByTestId("agent-message");
		expect(within(message).getByText("/tmp/proj/.ao/shot.png").tagName).toBe("CODE");
		expect(within(message).getByRole("link", { name: "proj-7" })).toHaveAttribute("href", "ao://sessions/proj/proj-7");
		expect(message).toHaveTextContent("Compare /tmp/proj/.ao/shot.png with proj-7, then report.");
	});

	it("keeps an authored reference link to its own target", () => {
		renderOrchestrator([sent("See [proj-7][target].\n\n[target]: ao://sessions/proj/proj-1", "proj-1"), reply("t1", 2, "Ok.")], vi.fn(), workspaces, "worker");

		const links = within(screen.getByTestId("agent-message")).getAllByRole("link", { name: "proj-7" });
		expect(links).toHaveLength(1);
		expect(links[0]).toHaveAttribute("href", "ao://sessions/proj/proj-1");
	});

	it("shares one plugin list until the set of sessions changes, so session events do not re-parse messages", async () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, workspaces);
		// A chat reads its link workspaces once, in its link provider.
		const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}><ChatLinkProvider>{children}</ChatLinkProvider></QueryClientProvider>;
		const { result } = renderHook(() => ({ plugins: usePlainReferences(), workspaces: useChatLinkWorkspaces() }), { wrapper });
		const first = result.current.plugins;
		expect(renderHook(usePlainReferences, { wrapper }).result.current).toBe(first);
		const [project] = workspaces;
		act(() => queryClient.setQueryData(workspaceQueryKey, [{ ...project, sessions: project!.sessions.map((entry) => ({ ...entry, status: "idle" })) }]));
		await waitFor(() => expect(result.current.workspaces).not.toBe(workspaces));
		expect(result.current.plugins).toBe(first);
		act(() => queryClient.setQueryData(workspaceQueryKey, [{ ...project, sessions: [...project!.sessions, { ...project!.sessions[1]!, id: "proj-8" }] }]));
		await waitFor(() => expect(result.current.plugins).not.toBe(first));
	});

	it("names a sibling worker by its task", () => {
		renderOrchestrator([sent("Rebased on main.", "proj-7"), reply("t1", 2, "Noted.")], vi.fn(), workspaces, "worker");

		const message = screen.getByTestId("agent-message");
		expect(message).toHaveTextContent("Rebased on main.");
		expect(within(message).getByRole("link", { name: "Sibling worker" })).toHaveAttribute("href", "ao://sessions/proj/proj-7");
	});

	it("leaves a message whose sender this chat cannot find as it was", async () => {
		const user = userEvent.setup();
		renderOrchestrator([sent("Rebased on main.", "proj-404"), reply("t1", 2, "Noted.")], vi.fn(), workspaces, "worker");

		expect(screen.queryByTestId("agent-message")).not.toBeInTheDocument();
		const disclosure = document.querySelector<HTMLButtonElement>(".cursor-chat-origin-message button");
		expect(disclosure).not.toBeNull();
		await user.click(disclosure!);
		expect(screen.getByText("Rebased on main.")).toBeInTheDocument();
	});
});

describe("messages an outside tool relayed", () => {
	const ask = "Catch me up on what is done, what is blocked and what is next.";

	it("draws an automation message under the tool's name, without its prefix or tag", () => {
		renderOrchestrator([automation("t1", 1, `[via Grok Bot #191450] ${ask}`), reply("t1", 2, "Two PRs merged.")]);

		const message = screen.getByTestId("agent-message");
		expect(message).toHaveTextContent("Grok Bot");
		expect(message).toHaveTextContent(ask);
		expect(message).not.toHaveTextContent("[via");
		expect(message).not.toHaveTextContent("191450");
		expect(screen.queryByText("automation")).not.toBeInTheDocument();
		// The orchestrator's answer stays a full reply: the tool asked, not a worker.
		expect(screen.queryByTestId("orchestrator-reply")).not.toBeInTheDocument();
	});

	it("draws one AO stored as the human's the same way, instead of as the user's bubble", () => {
		renderOrchestrator([{ ...automation("t1", 1, `[via Grok Bot] ${ask}`), origin: "human" }, reply("t1", 2, "Two PRs merged.")]);

		expect(screen.getByTestId("agent-message")).toHaveTextContent(new RegExp(`^Grok Bot.*${ask}`));
	});

	it("draws a steer it sent into a running turn the same way", () => {
		renderOrchestrator([
			{ ...automation("t1", 0, "List the open PRs."), origin: "human" },
			command("t1", 1, "gh pr list"),
			{
				kind: "activity", id: "t1-steer", turnId: "t1", sequence: 12, revision: 0, activityKind: "system", status: "completed",
				summary: "[via Grok Bot #200733] Stop that.", detail: { event: "steer", text: "[via Grok Bot #200733] Stop that." }, createdAt: at(1),
			},
			reply("t1", 2, "Stopped."),
		]);

		expect(screen.getByTestId("agent-message")).toHaveTextContent(/^Grok Bot.*Stop that\.$/);
	});

	it("keeps the image on a steer it sent", () => {
		renderOrchestrator([
			{ ...automation("t1", 0, "List the open PRs."), origin: "human" },
			{
				kind: "activity", id: "t1-steer", turnId: "t1", sequence: 12, revision: 0, activityKind: "system", status: "completed", summary: "Look at this.", createdAt: at(1),
				detail: { event: "steer", text: "Look at this.", origin: "human", senderDisplayName: "Grok Bot", content: [{ type: "image", mimeType: "image/png", data: "eA==" }] },
			},
			reply("t1", 2, "Looked."),
		]);

		expect(screen.getByTestId("agent-message")).toHaveTextContent(/^Grok Bot.*Look at this\.$/);
		expect(screen.getByAltText("Steered attachment 1")).toBeInTheDocument();
	});

	it("names the sender of a steered command that has no text prefix", () => {
		renderOrchestrator([
			{ ...automation("t1", 0, "List the open PRs."), origin: "human" },
			{
				kind: "activity", id: "t1-steer", turnId: "t1", sequence: 12, revision: 0, activityKind: "system", status: "completed", summary: "/compact", createdAt: at(1),
				detail: { event: "steer", text: "/compact", origin: "automation", senderDisplayName: "Grok Bot" },
			},
			reply("t1", 2, "Compacted."),
		]);

		expect(screen.getByTestId("agent-message")).toHaveTextContent(/^Grok Bot.*\/compact$/);
	});

	it("names an agent ao send noted by its harness id, with that agent's logo", () => {
		renderOrchestrator([automation("t1", 1, "[via codex on Air] Ship it."), reply("t1", 2, "Shipped.")]);

		const message = screen.getByTestId("agent-message");
		expect(message).toHaveTextContent(/^Codex on Air.*Ship it\.$/);
		expect(message.querySelector("img")).not.toBeNull();
	});

	it("reads the sender name AO stored, with or without the prefix", () => {
		renderOrchestrator([
			{ ...automation("t1", 1, "[via ao send on mac-pro] Ship it."), senderDisplayName: "claude-code on mac-pro" },
			reply("t1", 2, "Shipped."),
			{ ...automation("t2", 3, "/compact"), origin: "human", senderDisplayName: "ao send on mac-pro" },
			reply("t2", 4, "Compacted."),
		]);

		const [named, slash] = screen.getAllByTestId("agent-message");
		expect(named).toHaveTextContent(/^Claude Code on mac-pro.*Ship it\.$/);
		expect(slash).toHaveTextContent(/^Terminal on mac-pro.*\/compact$/);
		expect(slash!.querySelector("img")).toBeNull();
	});

	it("names the automation behind a run's prompt, whether it opened the session or resumed it", () => {
		renderOrchestrator([
			{ ...automation("t1", 1, ask), origin: "human", senderDisplayName: "Nightly triage", clientMessageId: "automation-run-1" },
			reply("t1", 2, "Done."),
			{ ...automation("t2", 3, ask), clientMessageId: "automation-run-2" },
			reply("t2", 4, "Done again."),
		], vi.fn(), [], "worker");

		const [named, older] = screen.getAllByTestId("agent-message");
		expect(within(named!).getByRole("link", { name: "Nightly triage" })).toHaveAttribute("href", "ao://automations");
		expect(named).toHaveTextContent(ask);
		expect(within(older!).getByRole("link", { name: "Automation" })).toBeInTheDocument();
		expect(named!.closest("[data-find-message-id]")?.querySelector("[data-chat-message-body]")).toHaveTextContent(ask);
		expect(older!.closest("[data-find-message-id]")).toBeNull();
	});

	it("leaves a named AO Cloud automation to its own row", () => {
		renderOrchestrator([{ ...automation("t1", 1, ask), senderLabel: "Orchestrator", senderDisplayName: "Orchestrator" }, reply("t1", 2, "Ok.")], vi.fn(), [], "worker");

		expect(screen.queryByTestId("agent-message")).not.toBeInTheDocument();
	});

	it("keeps a message an AO session sent as that session's, whatever its text says", () => {
		renderOrchestrator([{ ...automation("t1", 1, `[via Grok Bot] ${ask}`), senderSessionId: "proj-404" }, reply("t1", 2, "Ok.")], vi.fn(), [], "worker");

		expect(screen.queryByTestId("agent-message")).not.toBeInTheDocument();
	});
});

describe("the V1 → V2 marker", () => {
	const marker: ConversationActivity = {
		kind: "activity", id: "ao-orchestrator-v2", sequence: 10, revision: 0, activityKind: "system",
		status: "completed", summary: "V1 → V2", createdAt: at(5), detail: { event: "orchestrator.v2" },
	};
	const items = (): ConversationItem[] => [
		{ ...automation("t1", 1, "Check usage."), sequence: 1 }, { ...reply("t1", 1, "Usage is fine."), sequence: 3 },
		marker,
		{ ...automation("t2", 6, "What next?"), sequence: 11 }, { ...reply("t2", 6, "Shipping the fix."), sequence: 12 },
	];
	const renderBotChat = (chat: ConversationItem[]) => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		return render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatBotIdentity.Provider value={{ name: "Juno", face: <span data-testid="bot-face" /> }}>
						<BubbleReplies.Provider value>
							<ChatWorkspace snapshot={snapshot(chat, "completed")} sessionRole="orchestrator" />
						</BubbleReplies.Provider>
					</ChatBotIdentity.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
	};

	it("draws the move to Orchestrator V2 as one switch line between the V1 history and what follows", () => {
		renderOrchestrator(items());
		const line = screen.getByRole("separator", { name: "Switched to bot" });
		expect(screen.getAllByRole("separator", { name: /^Switched to/ })).toHaveLength(1);
		expect(screen.queryByText("V1 → V2")).not.toBeInTheDocument();
		expect(screen.getByText("Usage is fine.").compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(line.compareDocumentPosition(screen.getByText("Shipping the fix.")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	});

	it("drops repeated empty round trips without changing the replies on either side", () => {
		const back: ConversationActivity = { ...marker, id: "back", sequence: 13, detail: { event: "orchestrator.v1" } };
		renderBotChat([
			...items(), back, { ...marker, id: "again", sequence: 14 },
			{ ...back, id: "back-again", sequence: 15 }, { ...marker, id: "again-2", sequence: 16 },
			{ ...reply("t3", 9, "Shipped."), sequence: 17 },
		]);
		expect(screen.queryByRole("separator", { name: "Switched back to PullCrew" })).toBeNull();
		expect(screen.getAllByRole("separator", { name: "Switched to Juno" })).toHaveLength(1);
		expect(screen.getByText("Usage is fine.").closest(".chat-bubble")).toBeNull();
		expect(screen.getByText("Shipped.").closest(".chat-bubble")).not.toBeNull();
	});

	it("keeps the original reply style when the only switches cancel each other", () => {
		const back: ConversationActivity = { ...marker, id: "back", sequence: 11, detail: { event: "orchestrator.v1" } };
		renderBotChat([...items().slice(0, 3), back]);
		expect(screen.queryByRole("separator", { name: /^Switched/ })).toBeNull();
		expect(screen.getByText("Usage is fine.").closest(".chat-bubble")).toBeNull();
	});

	it("names the bot, and keeps the bubbles of a bot's chat below the line", () => {
		renderBotChat(items());
		const line = screen.getByRole("separator", { name: "Switched to Juno" });
		expect(within(line).getByTestId("bot-face")).toBeInTheDocument();
		// The words on the line are the bot's name alone: no "bot", no dot.
		expect(line).toHaveTextContent(/^Switched to Juno$/);
		// Above the line the V1 reply keeps its look; below it the reply is a bubble.
		expect(screen.getByText("Usage is fine.").closest(".chat-bubble")).toBeNull();
		expect(screen.getByText("Shipping the fix.").closest(".chat-bubble")).not.toBeNull();
	});

	it("puts a time over the person's messages below the line only, not over the orchestrator's history above it", () => {
		const said = (turnId: string, minute: number, text: string): ConversationMessage => ({ ...automation(turnId, minute, text), id: `${turnId}-ask`, origin: "human" });
		renderBotChat([
			{ ...said("t1", 1, "resolve conflicts here"), sequence: 1 }, { ...reply("t1", 1, "On it."), sequence: 3 },
			marker,
			{ ...said("t2", 30, "run this locally"), sequence: 11 }, { ...reply("t2", 30, "Running it."), sequence: 12 },
		]);
		const stamps = [...document.querySelectorAll("[data-message-time-stamp]")];
		expect(stamps).toHaveLength(1);
		const line = screen.getByRole("separator", { name: "Switched to Juno" });
		expect(line.compareDocumentPosition(stamps[0]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	});

	it("keeps the bot's chat as it was once Orchestrator V2 is off, with a line where it switched back", () => {
		const back: ConversationActivity = { ...marker, id: "ao-orchestrator-v1", sequence: 20, summary: "V2 → V1", createdAt: at(8), detail: { event: "orchestrator.v1" } };
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatBotIdentity.Provider value={{ name: "Juno", face: <span data-testid="bot-face" /> }}>
						<BotEraLook.Provider value={{ face: <span data-testid="era-face" />, bubbles: true }}>
							<ChatWorkspace
								snapshot={snapshot([...items(), back, { ...automation("t3", 9, "And now?"), sequence: 21 }, { ...reply("t3", 9, "Back to normal."), sequence: 22 }], "completed")}
								sessionRole="orchestrator"
							/>
						</BotEraLook.Provider>
					</ChatBotIdentity.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		const toBot = screen.getByRole("separator", { name: "Switched to Juno" });
		const toOrchestrator = screen.getByRole("separator", { name: "Switched back to PullCrew" });
		// Only the stretch between the two lines is the bot's: bubbles there, the orchestrator's look around it.
		expect(screen.getByText("Usage is fine.").closest(".chat-bubble")).toBeNull();
		expect(screen.getByText("Shipping the fix.").closest(".chat-bubble")).not.toBeNull();
		expect(screen.getByText("Back to normal.").closest(".chat-bubble")).toBeNull();
		expect(toBot.compareDocumentPosition(screen.getByText("Shipping the fix.")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(screen.getByText("Shipping the fix.").compareDocumentPosition(toOrchestrator) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(toOrchestrator.compareDocumentPosition(screen.getByText("Back to normal.")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	});

	it("keeps the V1 look on a turn drawn above the line whose reply came after it", () => {
		renderBotChat([
			{ ...automation("t1", 1, "Check usage."), sequence: 1 },
			marker,
			{ ...reply("t1", 1, "Usage is fine."), sequence: 11 },
			{ ...automation("t2", 6, "What next?"), sequence: 12 }, { ...reply("t2", 6, "Shipping the fix."), sequence: 13 },
		]);
		const line = screen.getByRole("separator", { name: "Switched to Juno" });
		expect(screen.getByText("Usage is fine.").compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(screen.getByText("Usage is fine.").closest(".chat-bubble")).toBeNull();
		expect(screen.getByText("Shipping the fix.").closest(".chat-bubble")).not.toBeNull();
	});

	it("opens the bot's name on a line only seconds old, once, and not on one stamped ahead of this clock", async () => {
		const withLine = (line: ConversationActivity) => items().map((item) => (item === marker ? line : item));
		const reveal = () => screen.getByText("Switched to Juno").closest(".grid");
		const fresh = { ...marker, id: "v2-fresh", createdAt: new Date(Date.now() - 1000).toISOString() };
		const first = renderBotChat(withLine(fresh));
		expect(reveal()).toHaveClass("grid-cols-[0fr]");
		await waitFor(() => expect(reveal()).toHaveClass("grid-cols-[1fr]"));
		first.unmount();
		// Mounted again, as a windowed chat does on scrolling back, it stays open.
		const again = renderBotChat(withLine(fresh));
		expect(reveal()).toHaveClass("grid-cols-[1fr]");
		again.unmount();
		renderBotChat(withLine({ ...marker, id: "v2-ahead", createdAt: new Date(Date.now() + 60_000).toISOString() }));
		expect(reveal()).toHaveClass("grid-cols-[1fr]");
	});
});

describe("Orchestrator V2 chat", () => {
	const human = (turnId: string, minute: number, text: string): ConversationMessage => ({ ...automation(turnId, minute, text), id: `${turnId}-ask`, origin: "human" });
	const items: ConversationItem[] = [
		human("t1", 1, "What is happening?"), reply("t1", 1, "All quiet so far."),
		report("t2", 2, "[done] [Audit usage](ao://sessions/proj/proj-288)\nusage audit merged"), reply("t2", 2, "Noted the merge."),
		automation("t3", 3, "Your follow-up fu_1 is due: check CI"), reply("t3", 3, "CI is green."),
	];
	function renderInMode(orchestratorMode: "v1" | "v2", list: ConversationItem[] = items, bubbles = false) {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<BubbleReplies.Provider value={bubbles}>
						<ChatWorkspace snapshot={snapshot(list)} sessionRole="orchestrator" orchestratorV2={orchestratorMode === "v2"} />
					</BubbleReplies.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
	}

	it("shows worker messages and the answers to them, and no other wakes", () => {
		renderInMode("v2");
		for (const shown of ["All quiet so far.", "usage audit merged", "Noted the merge."]) expect(screen.getByText(shown)).toBeInTheDocument();
		for (const hidden of ["Your follow-up fu_1 is due: check CI", "CI is green."]) expect(screen.queryByText(hidden)).not.toBeInTheDocument();
	});

	const wake = (turnId: string, minute: number, news: string) => automation(turnId, minute, `Why you woke: Reports came in.\nWake key: wk_${turnId}\n\nWhat's new:\n\n${news}\n\nStatus:\n- [Menus](ao://sessions/proj/proj-285): working; last report done 1m ago\nRepos: web\n\nWhat you write after your last command reaches the user in your chat.`);

	it("reads the reports of a wake on the orchestrator's own page, and says its answer once", async () => {
		const answer = "Menus are ready in #12. Which color for the charts?";
		const all: ConversationItem[] = [
			human("t1", 1, "What is happening?"), reply("t1", 1, "All quiet so far."),
			wake("t2", 2, "[Menus](ao://sessions/proj/proj-285):\n- [done] Menus render.\n  \n  - [x] tested\n  Your follow-up for this: merge it\n\n[Charts](ao://sessions/proj/proj-286):\n- [blocked] Which color?"),
			reply("t2", 2, answer),
			{ kind: "activity", id: "t2-told", turnId: "t2", sequence: 23, revision: 0, activityKind: "system", status: "completed", summary: answer, detail: { event: "orchestrator_message", orchestratorMessage: { kind: "tell", text: answer } }, createdAt: at(2) },
			wake("t3", 3, "[Docs](ao://sessions/proj/proj-287):\n- [done] Docs build."),
			reply("t3", 3, "[digest] Docs are done."),
			wake("t4", 4, "[Docs](ao://sessions/proj/proj-287):\n- [done] Docs shipped."),
			reply("t4", 4, "[digest]"),
			{ kind: "activity", id: "t5-digest", turnId: "t5", sequence: 50, revision: 0, activityKind: "system", status: "completed", summary: "While you were away", detail: { event: "orchestrator_message", orchestratorMessage: { kind: "digest", text: "While you were away", items: ["Docs are done.", "Nightly check passed."] } }, createdAt: at(5) },
		];
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<BubbleReplies.Provider value>
						<ChatWorkspace snapshot={snapshot(botChatItems(all))} wakeTurnIds={daemonTurnIds(all)} sessionRole="orchestrator" orchestratorV2 />
					</BubbleReplies.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		const messages = screen.getAllByTestId("worker-message");
		expect(messages).toHaveLength(4);
		expect(messages[1]).toHaveTextContent(/Chartsblocked/);
		expect(screen.getAllByText(/Menus are ready in/)).toHaveLength(1);
		expect(screen.getAllByText("Docs are done.")).toHaveLength(1);
		expect(screen.getByText("Nightly check passed.")).toBeInTheDocument();
		expect(screen.queryByText(/\[digest\]|Why you woke/)).not.toBeInTheDocument();
		await userEvent.click(within(messages[0]!).getByRole("button"));
		expect(within(messages[0]!).getByText("tested")).toBeInTheDocument();
		expect(within(messages[0]!).queryByText(/Your follow-up/)).not.toBeInTheDocument();
	});


	it("hides the reply of a wake no worker sent, except in a turn that failed on the user's account", () => {
		const needing: ConversationItem[] = [
			automation("t6", 6, "Your follow-up fu_2 is due: check the deploy"), reply("t6", 6, "Looked at the deploy."),
			automation("t7", 7, "Your follow-up fu_3 is due: nothing to say"), reply("t7", 7, "Nothing new."),
		];
		const value = snapshot(needing);
		value.turns = value.turns.map((turn) => turn.id === "t6" ? { ...turn, state: "failed", failureCode: "auth_required", error: "Sign in again" } : turn);
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatWorkspace snapshot={value} sessionRole="orchestrator" orchestratorV2 />
				</TooltipProvider>
			</QueryClientProvider>,
		);
		expect(screen.getByText("Looked at the deploy.")).toBeInTheDocument();
		expect(screen.queryByText("Nothing new.")).not.toBeInTheDocument();
	});

	it("shows a wake turn that told the user, as the message alone, and keeps silent wakes hidden", () => {
		const told = (turnId: string, minute: number, message: OrchestratorMessageDetail): ConversationActivity => ({
			kind: "activity", id: `${turnId}-told`, turnId, sequence: minute * 10 + 3, revision: 0, activityKind: "system",
			status: "completed", summary: message.text, detail: { event: "orchestrator_message", orchestratorMessage: message }, createdAt: at(minute),
		});
		renderInMode("v2", [
			...items,
			automation("t4", 4, "Why you woke: B needs input.\nWake key: wk_1"), reply("t4", 4, "Telling the user."),
			told("t4", 4, { kind: "tell", text: "B needs a database choice. I recommend Postgres.", detail: "The schema needs JSON columns.", wakeKey: "wk_1" }),
			automation("t5", 5, "Why you woke: Timer 'check CI' fired.\nWake key: wk_2"), reply("t5", 5, "CI is still green."),
			automation("t6", 6, "Why you woke: Routine 'brief' is due.\nWake key: wk_3"),
			told("t6", 6, { kind: "digest", text: "While you were away", items: ["A merged the schema", "C started on the API"] }),
		]);
		expect(screen.getByText("B needs a database choice. I recommend Postgres.")).toBeInTheDocument();
		expect(screen.getByText(/The schema needs JSON columns/)).toBeInTheDocument();
		for (const told of ["B needs a database choice. I recommend Postgres.", "A merged the schema"]) {
			expect(screen.getByText(told).closest("[data-chat-message-role='assistant']")).not.toBeNull();
		}
		expect(screen.getByText("C started on the API")).toBeInTheDocument();
		expect(screen.queryByText("While you were away")).not.toBeInTheDocument();
		for (const hidden of ["Telling the user.", "CI is still green.", "Why you woke: B needs input.", "Why you woke: Timer 'check CI' fired."]) {
			expect(screen.queryByText(hidden, { exact: false })).not.toBeInTheDocument();
		}
	});

	it.each([
		["an approval", { kind: "activity", id: "t4-approval", turnId: "t4", sequence: 41, revision: 0, activityKind: "approval", status: "completed", summary: "Run ao spawn", createdAt: at(4) }],
		["the user's steer", { kind: "activity", id: "t4-steer", turnId: "t4", sequence: 41, revision: 0, activityKind: "system", status: "completed", summary: "Also check the docs.", createdAt: at(4), detail: { event: "steer", text: "Also check the docs." } }],
	] satisfies [string, ConversationActivity][])("shows the reply of a wake turn once when %s keeps the turn whole, and still shows a digest there", (_, yours) => {
		const told = (id: string, sequence: number, message: OrchestratorMessageDetail): ConversationActivity => ({
			kind: "activity", id, turnId: "t4", sequence, revision: 0, activityKind: "system", status: "completed", summary: message.text,
			detail: { event: "orchestrator_message", orchestratorMessage: message }, createdAt: at(4),
		});
		renderInMode("v2", [
			...items,
			automation("t4", 4, "Why you woke: Audit usage finished.\nWake key: wk_1"), yours,
			reply("t4", 4, "The audit is merged. Nothing else needs you."),
			told("t4-told", 43, { kind: "tell", text: "The audit is merged. Nothing else needs you.", wakeKey: "wk_1" }),
			told("t4-digest", 44, { kind: "digest", text: "While you were away", items: ["C started on the API"] }),
		]);
		expect(screen.getAllByText("The audit is merged. Nothing else needs you.")).toHaveLength(1);
		expect(screen.getByText("C started on the API")).toBeInTheDocument();
	});

	it("keeps a tell that says more than the reply of a whole wake turn, and one no reply matches", () => {
		const approval = (turnId: string, minute: number): ConversationActivity => ({
			kind: "activity", id: `${turnId}-approval`, turnId, sequence: minute * 10 + 1, revision: 0, activityKind: "approval", status: "completed", summary: "Run ao spawn", createdAt: at(minute),
		});
		const told = (turnId: string, minute: number, message: OrchestratorMessageDetail): ConversationActivity => ({
			kind: "activity", id: `${turnId}-told`, turnId, sequence: minute * 10 + 3, revision: 0, activityKind: "system", status: "completed", summary: message.text,
			detail: { event: "orchestrator_message", orchestratorMessage: message }, createdAt: at(minute),
		});
		renderInMode("v2", [
			...items,
			automation("t4", 4, "Why you woke: Routine 'brief' is due.\nWake key: wk_1"), approval("t4", 4), reply("t4", 4, "The brief is ready."),
			told("t4", 4, { kind: "tell", text: "The brief is ready.", detail: "Three pull requests merged overnight.", wakeKey: "wk_1" }),
			automation("t5", 5, "Why you woke: Deploy finished.\nWake key: wk_2"), approval("t5", 5), reply("t5", 5, "Checking the deploy."),
			told("t5", 5, { kind: "tell", text: "The audit from the earlier chat is merged.", wakeKey: "wk_0" }),
		]);
		expect(screen.getAllByText("The brief is ready.")).toHaveLength(1);
		expect(screen.getByText("Three pull requests merged overnight.")).toBeInTheDocument();
		expect(screen.getByText("Checking the deploy.")).toBeInTheDocument();
		expect(screen.getByText("The audit from the earlier chat is merged.")).toBeInTheDocument();
	});

	it.each([false, true])("shows the reply of a worker wake that started a worker and ended in a digest (bubbles %s)", (bubbles) => {
		const turn = "t9";
		renderInMode("v2", [
			...items,
			automation(turn, 9, "Why you woke: Allow seconds finished. Your watch on Allow seconds was waiting for this.\nWake key: wk_9\n\nWhat's new:\n\n[Allow seconds](ao://sessions/proj/proj-8):\n- [done] Fixed run duration seconds bug.\n  pr_created: https://github.com/o/r/pull/28\n\nStatus:\n- [Allow seconds](ao://sessions/proj/proj-8): working; last report done 1m ago\nRepos: web\n\nWhat you write after your last command reaches the user as a notification. Start it with [digest] to put it in their digest instead, or end with no text if nothing here needs them."),
			{ kind: "activity", id: "t9-spawn-cmd", turnId: turn, sequence: 91, revision: 0, activityKind: "command", status: "completed", summary: "ao spawn --orchestrator proj --name 'Green preview'", detail: { command: "ao spawn --orchestrator proj --name 'Green preview'", output: "spawned session proj-9" }, createdAt: at(9) },
			{ kind: "activity", id: "ao-action:session.spawned:proj-9", turnId: turn, sequence: 92, revision: 0, activityKind: "ao_action", status: "completed", summary: "Spawned an agent", detail: { action: "session.spawned", operationId: "proj-9", targetSessionId: "proj-9" }, createdAt: at(9) },
			{ ...reply(turn, 9, "The seconds fix is ready for review in PR #28. Phone keypads have no colon key."), sequence: 93 },
			{ kind: "activity", id: "t9-told", turnId: turn, sequence: 94, revision: 0, activityKind: "system", status: "completed", summary: "While you were away", detail: { event: "orchestrator_message", orchestratorMessage: { kind: "digest", text: "While you were away", items: ["Seconds fix is up for review."] } }, createdAt: at(10) },
		], bubbles);
		expect(screen.getByText("Seconds fix is up for review.")).toBeInTheDocument();
		expect(screen.getByText(/The seconds fix is ready for review/)).toBeInTheDocument();
	});

	it("draws the link of a tell that an older daemon cut inside it", () => {
		const turn = "t8";
		const orchestratorMessage = { kind: "tell" as const, text: "Nothing merged: [before and…", detail: "after](ao://sessions/demo/demo-13/artifacts/pr-12322-before-after.png).\n\nThe V2 pickers changed." };
		const all: ConversationItem[] = [
			...items,
			automation(turn, 8, "Why you woke: Green preview finished. Your watch was waiting for this.\nWake key: wk_8"),
			{ kind: "activity", id: "t8-told", turnId: turn, sequence: 82, revision: 0, activityKind: "system", status: "completed", summary: orchestratorMessage.text, detail: { event: "orchestrator_message", orchestratorMessage }, createdAt: at(8) },
		];
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		const { container } = render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<ChatWorkspace snapshot={snapshot(botChatItems(all))} wakeTurnIds={daemonTurnIds(all)} sessionRole="orchestrator" orchestratorV2 />
				</TooltipProvider>
			</QueryClientProvider>,
		);
		const told = container.querySelector("[data-orchestrator-message]")!;
		expect(told.textContent).toContain("before and after");
		expect(told.textContent).not.toMatch(/\]\(|ao:\/\/|…/);
		expect(screen.getByText("The V2 pickers changed.")).toBeInTheDocument();
	});

	it("hides a wake's reply in the orchestrator page's chat, which drops AO's prompts before grouping", () => {
		const turn = "t8";
		const all: ConversationItem[] = [
			...items,
			automation(turn, 8, "Why you woke: Green preview finished. Your watch was waiting for this.\nWake key: wk_8"),
			{ kind: "activity", id: "t8-told", turnId: turn, sequence: 82, revision: 0, activityKind: "system", status: "completed", summary: "Green preview is ready.", detail: { event: "orchestrator_message", orchestratorMessage: { kind: "tell", text: "Green preview is ready. Add more colors?" } }, createdAt: at(8) },
			{ ...reply(turn, 8, "The green preview is ready to compare with the current blue."), sequence: 83 },
		];
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(workspaceQueryKey, []);
		render(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<BubbleReplies.Provider value>
						<ChatWorkspace snapshot={snapshot(botChatItems(all))} wakeTurnIds={daemonTurnIds(all)} sessionRole="orchestrator" orchestratorV2 />
					</BubbleReplies.Provider>
				</TooltipProvider>
			</QueryClientProvider>,
		);
		expect(screen.getByText("Green preview is ready. Add more colors?")).toBeInTheDocument();
		expect(screen.queryByText(/ready to compare with the current blue/)).not.toBeInTheDocument();
	});

	it("keeps today's view in V1", async () => {
		const user = userEvent.setup();
		renderInMode("v1");
		expect(screen.getByText("All quiet so far.")).toBeInTheDocument();
		const disclosure = document.querySelector<HTMLButtonElement>(".cursor-chat-origin-message button");
		expect(disclosure).not.toBeNull();
		await user.click(disclosure!);
		expect(screen.getByText("Your follow-up fu_1 is due: check CI")).toBeInTheDocument();
	});
});
