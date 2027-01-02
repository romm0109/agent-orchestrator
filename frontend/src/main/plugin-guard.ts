import { readFileSync, rmSync, writeFileSync } from "node:fs";
import type { IpcMain, IpcMainEvent, WebContents } from "electron";
import { PLUGIN_GUARD, type PluginHold } from "../shared/plugin-guard";

type Chord = { type: string; key: string; code?: string; control: boolean; meta: boolean; shift: boolean; alt: boolean; isAutoRepeat?: boolean };

const PING_MS = 2_000;
const MISSED_PINGS = 4;
const RELOAD_GRACE_MS = 1_500;

/** Ctrl+Alt+Shift+P, with Cmd for Ctrl on macOS. It is fixed: no setting, page or plugin can take it. */
export function isPluginsOffChord(input: Chord, isMac: boolean): boolean {
	return input.type === "keyDown" && !input.isAutoRepeat && input.alt && input.shift
		&& (isMac ? input.meta && !input.control : input.control && !input.meta)
		&& (input.code === "KeyP" || (!input.code && input.key.toLowerCase() === "p"));
}

/**
 * Keeps a plugin's screen code from locking the user out. That code runs in the
 * app's window, so this watches from the main process, which it can't reach: a
 * window that froze or crashed, or the chord, reloads it with plugins held back.
 */
export function createPluginGuard({ file, ipcMain, shell, isMac, log }: {
	file: string;
	ipcMain: Pick<IpcMain, "on" | "handle">;
	shell: () => WebContents | null;
	isMac: boolean;
	log: (event: string, details: Record<string, string | null>) => void;
}) {
	let hold = readHold(file);
	let current: PluginHold["plugin"];
	let missed = 0;
	let timer: ReturnType<typeof setInterval> | undefined;

	const fromShell = (event: { sender: WebContents }) => event.sender === shell();

	const stopWatching = () => {
		clearInterval(timer);
		timer = undefined;
		current = undefined;
		missed = 0;
	};

	const holdBack = (next: PluginHold) => {
		log("plugins_held", { reason: next.reason, plugin: next.plugin?.id ?? null });
		hold = next;
		stopWatching();
		try {
			writeFileSync(file, JSON.stringify(next));
		} catch (error) {
			log("plugins_hold_not_saved", { message: String(error) });
		}
	};

	const crashAndReload = (contents: WebContents) => {
		contents.once("render-process-gone", () => setImmediate(() => !contents.isDestroyed() && contents.reload()));
		contents.forcefullyCrashRenderer();
	};

	const watch = () => {
		timer ??= setInterval(() => {
			const contents = shell();
			if (!contents || contents.isDestroyed()) return stopWatching();
			if (contents.isDevToolsOpened()) {
				missed = 0;
				return;
			}
			if (missed >= MISSED_PINGS) {
				holdBack({ reason: "froze", plugin: current });
				crashAndReload(contents);
				return;
			}
			missed += 1;
			contents.send(PLUGIN_GUARD.ping);
		}, PING_MS);
	};

	ipcMain.handle(PLUGIN_GUARD.hold, () => hold);
	ipcMain.handle(PLUGIN_GUARD.release, (event) => {
		if (!fromShell(event)) return;
		hold = null;
		rmSync(file, { force: true });
	});
	ipcMain.on(PLUGIN_GUARD.enter, (event: IpcMainEvent, id: unknown, name: unknown) => {
		if (!fromShell(event) || hold || typeof id !== "string" || typeof name !== "string") return;
		current = { id, name };
		watch();
	});
	ipcMain.on(PLUGIN_GUARD.pong, (event: IpcMainEvent) => {
		if (fromShell(event)) missed = 0;
	});

	return {
		attachShell(contents: WebContents) {
			contents.on("render-process-gone", (_event, details) => {
				if (!current || details.reason === "clean-exit") return;
				holdBack({ reason: "crashed", plugin: current });
				setImmediate(() => !contents.isDestroyed() && contents.reload());
			});
			contents.on("destroyed", stopWatching);
		},
		attachKeys(contents: WebContents) {
			contents.on("before-input-event", (event, input) => {
				if (!isPluginsOffChord(input, isMac)) return;
				event.preventDefault();
				const target = shell();
				if (!target || target.isDestroyed()) return;
				holdBack({ reason: "shortcut" });
				const fallback = setTimeout(() => !target.isDestroyed() && crashAndReload(target), RELOAD_GRACE_MS);
				target.once("did-navigate", () => clearTimeout(fallback));
				target.reload();
			});
		},
	};
}

function readHold(file: string): PluginHold | null {
	try {
		const saved = JSON.parse(readFileSync(file, "utf8")) as PluginHold;
		return saved.reason === "froze" || saved.reason === "crashed" || saved.reason === "shortcut" ? saved : null;
	} catch {
		return null;
	}
}
