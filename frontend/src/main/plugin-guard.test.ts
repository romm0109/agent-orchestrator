// @vitest-environment node
import { EventEmitter } from "node:events";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { PLUGIN_GUARD } from "../shared/plugin-guard";
import { createPluginGuard } from "./plugin-guard";

class Contents extends EventEmitter {
	answers = true;
	reload = vi.fn();
	forcefullyCrashRenderer = vi.fn(() => void this.emit("render-process-gone", {}, { reason: "killed" }));
	isDestroyed = () => false;
	isDevToolsOpened = () => false;
	send = () => void (this.answers && ipc.emit(PLUGIN_GUARD.pong, { sender: this }));
}

let dir: string;
let ipc: EventEmitter & { handle: (name: string, handler: (event: unknown) => unknown) => void };
let asked: Map<string, (event: unknown) => unknown>;
let shell: Contents;

function start() {
	asked = new Map();
	ipc = Object.assign(new EventEmitter(), { handle: (name: string, handler: (event: unknown) => unknown) => void asked.set(name, handler) });
	shell = new Contents();
	const guard = createPluginGuard({ file: path.join(dir, "hold.json"), ipcMain: ipc as never, shell: () => shell as never, isMac: false, log: () => {} });
	guard.attachShell(shell as never);
	guard.attachKeys(shell as never);
}
const ask = (name: string) => asked.get(name)?.({ sender: shell });

beforeEach(() => {
	vi.useFakeTimers();
	dir = mkdtempSync(path.join(tmpdir(), "plugin-guard-"));
	start();
});
afterEach(() => {
	vi.useRealTimers();
	rmSync(dir, { recursive: true, force: true });
});

test("a frozen window starts again without plugins, and so does the next launch, until the user shows them", () => {
	ipc.emit(PLUGIN_GUARD.enter, { sender: shell }, "rom.bad", "Bad");
	vi.advanceTimersByTime(60_000);
	expect(ask(PLUGIN_GUARD.hold)).toBeNull();
	shell.answers = false;
	vi.advanceTimersByTime(12_000);
	expect(shell.reload).toHaveBeenCalledTimes(1);
	start();
	expect(ask(PLUGIN_GUARD.hold)).toEqual({ reason: "froze", plugin: { id: "rom.bad", name: "Bad" } });
	ask(PLUGIN_GUARD.release);
	expect(existsSync(path.join(dir, "hold.json"))).toBe(false);
});

test("the fixed shortcut hides plugins even when the page refuses to reload", () => {
	const preventDefault = vi.fn();
	shell.emit("before-input-event", { preventDefault }, { type: "keyDown", key: "P", code: "KeyP", control: true, alt: true, shift: true, meta: false });
	expect(preventDefault).toHaveBeenCalled();
	expect(ask(PLUGIN_GUARD.hold)).toEqual({ reason: "shortcut" });
	vi.advanceTimersByTime(2_000);
	expect(shell.forcefullyCrashRenderer).toHaveBeenCalledTimes(1);
	expect(shell.reload).toHaveBeenCalledTimes(2);
});
