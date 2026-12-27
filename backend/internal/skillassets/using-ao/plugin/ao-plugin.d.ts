/**
 * Everything a plugin can do in this version of Orchestrator (plugin API 1).
 * Import it with: import type { Ao } from "./ao-plugin.d.ts"
 */

/** A value that can be saved as JSON. */
export type Json = string | number | boolean | null | Json[] | { [key: string]: Json };

export interface WorkerEvent {
	workerId: string;
	workerName: string;
	projectId: string;
}

/** Each event and what your function receives. List the ones you use in uses.events. */
export interface Events {
	/** A worker was created. */
	"worker.started": WorkerEvent;
}

export interface Ao {
	/** This plugin, from its plugin.json. */
	readonly plugin: { readonly id: string; readonly version: string };

	/** Runs your function each time the event happens in a project the plugin is on for. */
	on<Name extends keyof Events>(event: Name, handler: (event: Events[Name]) => unknown): void;

	/** Shows the user a notification that opens the worker. Needs "notify" in uses.actions. */
	notify(input: { workerId: string; title: string; body?: string }): Promise<void>;

	/** Adds to the desktop app. Needs each place in uses.ui. */
	readonly ui: Ui;

	/** Writes a line to the plugin's log (`ao plugin logs`). console.log does the same. */
	log(...values: unknown[]): void;

	/** Saved data that belongs to this plugin, up to 5 MB. It outlives restarts and updates. */
	readonly storage: {
		get<T extends Json = Json>(key: string): Promise<T | undefined>;
		set(key: string, value: Json): Promise<void>;
		delete(key: string): Promise<void>;
		keys(): Promise<string[]>;
	};
}

/** Where one copy of a part is. A field is set only where it makes sense. */
export interface UiContext {
	readonly projectId?: string;
	readonly workerId?: string;
	readonly workerName?: string;
	readonly prUrl?: string;
	readonly prNumber?: number;
	readonly messageId?: string;
	readonly messageRole?: "user" | "agent";
	/** A board column, such as "building" or "ready". */
	readonly column?: string;
	/** The page, such as "board" or "usage", or the settings page, such as "general". */
	readonly page?: string;
}

/** Each named place, the positions it takes (the first is the default), and what its context always has. */
export interface Places {
	"sidebar.nav": { position: "inside-end"; context: UiContext };
	"sidebar.footer": { position: "inside-start"; context: UiContext };
	"sidebar.project": { position: "inside-end"; context: ProjectContext };
	"sidebar.worker": { position: "inside-end"; context: WorkerContext };
	"page.header": { position: "inside-end" | "inside-start"; context: UiContext & { page: string } };
	"board.column": { position: "inside-start" | "inside-end"; context: UiContext & { column: string } };
	"board.card": { position: "inside-end"; context: WorkerContext };
	"worker.header": { position: "inside-end" | "inside-start"; context: WorkerContext };
	"worker.panel": { position: "inside-end" | "inside-start"; context: WorkerContext };
	"worker.pr": { position: "inside-end" | "inside-start"; context: WorkerContext & { prUrl: string; prNumber: number } };
	"chat.message": { position: "after" | "before"; context: WorkerContext & { messageId: string; messageRole: "user" | "agent" } };
	"chat.composer": { position: "before" | "inside-end"; context: WorkerContext };
	"settings.page": { position: "inside-end" | "inside-start"; context: UiContext & { page: string } };
}
export type ProjectContext = UiContext & { projectId: string };
export type WorkerContext = UiContext & { projectId: string; workerId: string; workerName: string };

/** Something ao.ui made. Text and numbers work too, and null draws nothing. */
export interface UiNode {
	readonly type: string;
}
export type UiChild = UiNode | string | number | null | undefined | false;
export type UiContent = UiChild | UiChild[];
export type Render<Context = UiContext> = (context: Context) => UiContent | Promise<UiContent>;

export type Tone = "default" | "muted" | "success" | "warning" | "danger";
export type IconName =
	| "activity" | "alert" | "archive" | "bell" | "book" | "bot" | "branch" | "bug" | "camera" | "chart" | "chat" | "check" | "clock"
	| "cloud" | "code" | "copy" | "database" | "download" | "edit" | "eye" | "file" | "filter" | "flag" | "folder" | "globe" | "home"
	| "info" | "key" | "link" | "list" | "lock" | "mail" | "merge" | "minus" | "more" | "pause" | "pin" | "play" | "plugin" | "plus"
	| "pull-request" | "question" | "refresh" | "search" | "send" | "settings" | "share" | "sparkles" | "star" | "stop" | "table"
	| "tag" | "target" | "terminal" | "trash" | "undo" | "upload" | "user" | "wrench" | "x" | "zap";

export type FieldValue = string | number | boolean | null;
export interface Field {
	/** The key of this field's value in onSubmit. */
	name: string;
	label: string;
	/** "text" by default. */
	kind?: "text" | "textarea" | "number" | "select" | "switch";
	value?: FieldValue;
	placeholder?: string;
	help?: string;
	required?: boolean;
	/** For "select". */
	options?: { value: string; label: string }[];
}

/** A part that is on the screen. */
export interface Part {
	/** Draws this part again everywhere it is shown. */
	refresh(): void;
	remove(): void;
}

export interface Ui {
	/** Adds to a named place. It is drawn once for each worker, card, message and so on. Adding the same id again replaces it. */
	add<Name extends keyof Places>(part: { id: string; near: Name; position?: Places[Name]["position"]; render: Render<Places[Name]["context"]> }): Part;
	/**
	 * Adds next to anything a CSS selector finds, once for each. Needs "anywhere" in uses.ui.
	 * Use a named place when there is one: this part disappears when the app's own layout changes.
	 */
	add(part: { id: string; nearElement: string; position?: "after" | "before" | "inside-start" | "inside-end"; render: Render }): Part;
	/** Adds a box the user can drag, over every page. Needs "floating" in uses.ui. */
	floating(part: { id: string; title: string; icon?: IconName; render: Render }): Part;
	/** Adds a page with its own entry in the sidebar. Needs "page" in uses.ui. */
	page(part: { id: string; title: string; icon?: IconName; render: Render }): Part;
	/** Adds a tab to the panel beside each worker. Needs "panel" in uses.ui. */
	panel(part: { id: string; title: string; icon?: IconName; render: Render<WorkerContext> }): Part;
	/** Adds a section to this plugin in Settings, Plugins. Needs "settings" in uses.ui. */
	settings(part: { render: Render }): Part;
	/** Draws one part again, or all of them. A part is drawn again by itself after one of its controls is used. */
	refresh(id?: string): void;
	remove(id: string): void;

	text(text: string | number, options?: { tone?: Tone; size?: "small" | "normal" | "title"; bold?: boolean; code?: boolean }): UiNode;
	/** Opens in the user's browser. The address must start with https:// or http://. */
	link(label: string, url: string): UiNode;
	icon(name: IconName, options?: { tone?: Tone; label?: string }): UiNode;
	badge(label: string | number, options?: { tone?: Tone; icon?: IconName }): UiNode;
	/** The button is busy until onClick is done. An error it throws is shown to the user. */
	button(label: string, onClick: () => unknown, options?: { icon?: IconName; kind?: "primary" | "secondary" | "quiet" | "danger"; iconOnly?: boolean; disabled?: boolean; help?: string }): UiNode;
	row(children: UiContent, options?: { gap?: "small" | "normal" | "large"; align?: "start" | "center" | "end" | "between"; wrap?: boolean }): UiNode;
	column(children: UiContent, options?: { gap?: "small" | "normal" | "large" }): UiNode;
	card(options: { title?: string; children: UiContent; actions?: UiContent }): UiNode;
	list(items: (Listed | false | null | undefined)[]): UiNode;
	table(options: { columns: string[]; rows: UiChild[][] }): UiNode;
	form(options: { fields: (Field | false | null | undefined)[]; submit?: string; onSubmit: (values: Record<string, FieldValue>) => unknown }): UiNode;
	menu(label: string, items: (MenuItem | "separator" | false | null | undefined)[], options?: { icon?: IconName; iconOnly?: boolean }): UiNode;
	tabs(tabs: { label: string; children: UiContent }[]): UiNode;
	/** From 0 to 1. Leave the value out while it is unknown. */
	progress(value?: number | null, options?: { label?: string }): UiNode;
	/** A button that opens a dialog. A form in it closes it once onSubmit is done. */
	dialog(label: string, options: { title: string; description?: string; icon?: IconName; kind?: "primary" | "secondary" | "quiet" | "danger"; children: UiContent }): UiNode;
	/**
	 * A web page of your own in a locked frame, for charts and anything else.
	 * In the page, ao.send(value) calls onMessage and ao.onData(listener) gets data.
	 * It has the theme as CSS variables such as --foreground, --muted-foreground, --border, --card and --chart-1.
	 */
	web(options: { html: string; title: string; height?: number; data?: Json; onMessage?: (value: Json) => unknown }): UiNode;
}

export interface Listed {
	title: string;
	detail?: string;
	icon?: IconName;
	badge?: UiChild;
	onClick?: () => unknown;
	actions?: UiContent;
}
export interface MenuItem {
	label: string;
	icon?: IconName;
	danger?: boolean;
	disabled?: boolean;
	onClick: () => unknown;
}
