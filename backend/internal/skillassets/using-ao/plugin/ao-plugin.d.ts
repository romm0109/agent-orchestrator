/**
 * Everything a plugin can do in this version of PullCrew (plugin API 1).
 * Import it with: import type { Ao } from "./ao-plugin.d.ts"
 */

/** A value that can be saved as JSON. */
export type Json = string | number | boolean | null | Json[] | { [key: string]: Json };

/** Every event is about one worker. */
export interface WorkerEvent {
	workerId: string;
	workerName: string;
	projectId: string;
}

export interface PullRequest {
	url: string;
	number: number;
	title: string;
	branch: string;
	/** The newest commit. */
	headSha: string;
}

export interface Review {
	/** "failed" means the reviewer could not finish. */
	verdict: "approved" | "changes_requested" | "failed";
	/** What the reviewer wrote. */
	body: string;
	/** The custom reviewer's name. Left out for the built-in one. */
	reviewer?: string;
}

export interface PullRequestEvent extends WorkerEvent {
	pr: PullRequest;
}

export interface ReviewEvent extends PullRequestEvent {
	/** The outcome of all reviewers: "changes_requested" when one asks for changes, "failed" when a review is missing. */
	review: Review & { reviews: Review[] };
}

/** Each event and what your function receives. List the ones you use in uses.events. */
export interface Events {
	/** A new worker's folder is ready. */
	"worker.started": WorkerEvent;
	/** A worker did some work and was then idle for 1 minute. Once each time it stops. */
	"worker.finished": WorkerEvent;
	/** A worker waits for the user, for example for a permission. It doesn't say what it asks. */
	"worker.needsInput": WorkerEvent;
	/** A worker's pull request was opened, also as a draft. Not sent for one that was open before the plugin was turned on. */
	"pr.opened": PullRequestEvent;
	/** A worker's pull request got new commits. */
	"pr.updated": PullRequestEvent;
	"pr.merged": PullRequestEvent;
	/** The CI checks of the newest commit failed. */
	"ci.failed": PullRequestEvent;
	/** The CI checks of the newest commit passed. */
	"ci.passed": PullRequestEvent;
	/** A review round ended: every reviewer of the pull request is done. */
	"review.finished": ReviewEvent;
}

export interface RunResult {
	/** True when the command exited with 0. */
	ok: boolean;
	exitCode: number;
	/** The end of what it printed, up to 30,000 bytes. */
	output: string;
}

export interface NewWorker {
	/** Up to 100,000 characters. */
	prompt: string;
	/** Up to 80 characters. */
	name?: string;
	/** The coding agent, such as "claude-code". Left out, the project's own choice. */
	agent?: string;
	/** A model of that agent, and its effort. Left out, the project's own choice. */
	model?: string;
	effort?: string;
	/** The name of its new branch. */
	branch?: string;
	/** The branch it starts from. Left out, the project's default. */
	baseBranch?: string;
}

/**
 * The steps of a workflow. Each call of your event function is one workflow.
 * The first argument is always the step's name: the user reads it, and it must
 * be different for each step of the workflow. It can have up to 100 characters. A step that finished is not done
 * again after a restart; it returns its saved result.
 */
export interface Steps {
	/** Runs your own code and saves what it returns. Up to 1 MB. May run again if PullCrew closes during it. Limit: 30 minutes. */
	step<T extends Json | void>(name: string, work: () => T | Promise<T>, options?: { timeoutMinutes?: number }): Promise<T>;

	/**
	 * Runs a shell command of up to 20,000 characters in the worker's folder, or in its container if it has one.
	 * It uses /bin/sh (cmd.exe on Windows) and gets the project's environment variables, but none named AO_* or NODE_*.
	 * A command that fails is a normal result. Limit: 30 minutes, or timeoutMinutes up to 1440. Needs "run".
	 */
	run(name: string, command: string, options?: { timeoutMinutes?: number }): Promise<RunResult>;

	/**
	 * Has one of the project's custom reviewers look at the worker's open pull request, and waits for it.
	 * Throws when there is no open pull request, no reviewer with that name, or no review came. Needs "review".
	 */
	review(name: string, reviewer: string): Promise<{ verdict: "approved" | "changes_requested"; body: string }>;

	/**
	 * Asks the user and waits, for days if needed. Returns the answer they picked; they can't type one.
	 * 1 to 6 different answers of up to 60 characters, and a question of up to 2,000. Needs "ask".
	 */
	ask<const Option extends string>(name: string, question: string, options: readonly Option[]): Promise<Option>;

	/** Sends this event's worker back to work with a message, and ends the workflow. Up to 100,000 characters. Needs "sendBack". */
	sendBack(name: string, message: string): Promise<void>;

	/** Sends a message of up to 100,000 characters to this event's worker, or to another worker or orchestrator. Throws when it is closed. Needs "message". */
	message(name: string, message: string, options?: { workerId?: string }): Promise<void>;

	/**
	 * Starts a worker, in this event's project unless you name another. Returns before it is ready. Needs "startWorker".
	 * Throws while 3 workers this plugin started are still working. A click in one of its parts can always start one.
	 */
	startWorker(name: string, worker: NewWorker & { projectId?: string }): Promise<{ workerId: string }>;

	/** Shows the user a notification that opens this event's worker, or another one. The title can have up to 200 characters, the body 2,000. Needs "notify". */
	notify(name: string, input: { title: string; body?: string; workerId?: string }): Promise<void>;
}

export interface Project {
	projectId: string;
	name: string;
	path: string;
}

export interface Worker {
	workerId: string;
	workerName: string;
	projectId: string;
	/** The status the app shows, such as "working", "idle", "needs_input", "pr_open" or "terminated". */
	status: string;
	agent: string;
	branch: string;
	folder: string;
	prs: (PullRequest & {
		state: "draft" | "open" | "merged" | "closed";
		ci: "unknown" | "pending" | "passing" | "failing";
		reviews: Review[];
	})[];
}

export interface Ao {
	/** This plugin, from its plugin.json. */
	readonly plugin: { readonly id: string; readonly version: string };

	/** Runs your function each time the event happens in a project the plugin is on for. */
	on<Name extends keyof Events>(event: Name, handler: (event: Readonly<Events[Name]> & Steps) => unknown): void;

	/** The projects the plugin is on for. */
	projects(): Promise<Project[]>;

	/** The open workers in those projects, with their pull requests and reviews. Leaves out orchestrators and routine runs. */
	workers(filter?: { projectId?: string }): Promise<Worker[]>;
	/** Also takes an orchestrator's id. Its answer doesn't say that it is one: ao.workers() doesn't have it. */
	worker(workerId: string): Promise<Worker>;

	/**
	 * These three are for code outside an event function. They are not saved, so
	 * inside one use the event's own message, startWorker and notify. message sends at once; nothing can leave a draft.
	 */
	message(workerId: string, message: string): Promise<void>;
	startWorker(input: NewWorker & { projectId: string }): Promise<{ workerId: string }>;
	notify(input: { workerId: string; title: string; body?: string }): Promise<void>;

	/** Adds to the desktop app. Needs each place in uses.ui. */
	readonly ui: Ui;

	/** Writes a line to the plugin's log (`ao plugin logs`). console.log does the same. */
	log(...values: unknown[]): void;

	/**
	 * Saved data that belongs to this plugin, up to 5 MB; set throws when it is full.
	 * A key can have up to 200 bytes. It outlives restarts and updates. It is not encrypted.
	 */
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

/**
 * Each named place, the positions it takes (the first is the default), and what its context always has.
 * worker.header, worker.panel, board.card and sidebar.worker are for workers only. worker.pr, chat.message and
 * chat.composer are on orchestrators too: workerId is then the orchestrator's. The chat places need the chat view.
 */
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
	/** You get the message's id, not its text. */
	"chat.message": { position: "after" | "before"; context: WorkerContext & { messageId: string; messageRole: "user" | "agent" } };
	"chat.composer": { position: "before" | "inside-end"; context: WorkerContext };
	"settings.page": { position: "inside-end" | "inside-start"; context: UiContext & { page: string } };
}
export type ProjectContext = UiContext & { projectId: string };
export type WorkerContext = UiContext & { projectId: string; workerId: string; workerName: string };

/** Something ao.ui made. Text and numbers work too, and null draws nothing. A list becomes a row. */
export interface UiNode {
	readonly type: string;
}
export type UiChild = UiNode | string | number | null | undefined | false;
export type UiContent = UiChild | UiChild[];
/** Must finish in 10 seconds and give at most 1 MB. */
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
	/** Adds a box the user can drag, over every page. It doesn't know which worker is on the screen. Needs "floating" in uses.ui. */
	floating(part: { id: string; title: string; icon?: IconName; render: Render }): Part;
	/** Adds a page with its own entry in the sidebar. Needs "page" in uses.ui. */
	page(part: { id: string; title: string; icon?: IconName; render: Render }): Part;
	/** Adds a tab to the panel beside each worker, not beside an orchestrator. Needs "panel" in uses.ui. */
	panel(part: { id: string; title: string; icon?: IconName; render: Render<WorkerContext> }): Part;
	/** Adds a section to this plugin in Settings > Plugins. The user sees it after a click on the arrow beside the plugin's name, while it is on. Needs "settings" in uses.ui. */
	settings(part: { render: Render }): Part;
	/** Draws one part again, or all of them. All are drawn again by themselves after a control in one of them is used. */
	refresh(id?: string): void;
	remove(id: string): void;

	/** Shows no Markdown, and line breaks become spaces. */
	text(text: string | number, options?: { tone?: Tone; size?: "small" | "normal" | "title"; bold?: boolean; code?: boolean }): UiNode;
	/** Opens in the user's browser. An address that doesn't start with https:// or http:// is shown as plain text. */
	link(label: string, url: string): UiNode;
	icon(name: IconName, options?: { tone?: Tone; label?: string }): UiNode;
	badge(label: string | number, options?: { tone?: Tone; icon?: IconName }): UiNode;
	/**
	 * The button is busy until onClick is done, for at most 10 seconds. An error it throws in that time is shown to the
	 * user, a later one only goes to the log. The same limit holds for every function of a list, form, menu or web.
	 */
	button(label: string, onClick: () => unknown, options?: { icon?: IconName; kind?: "primary" | "secondary" | "quiet" | "danger"; iconOnly?: boolean; disabled?: boolean; help?: string }): UiNode;
	row(children: UiContent, options?: { gap?: "small" | "normal" | "large"; align?: "start" | "center" | "end" | "between"; wrap?: boolean }): UiNode;
	column(children: UiContent, options?: { gap?: "small" | "normal" | "large" }): UiNode;
	card(options: { title?: string; children: UiContent; actions?: UiContent }): UiNode;
	/** Title and detail are cut to one line each. */
	list(items: (Listed | false | null | undefined)[]): UiNode;
	/** A row can't be clicked; put a button in a cell. */
	table(options: { columns: string[]; rows: UiChild[][] }): UiNode;
	/**
	 * Values come only with onSubmit, and there is no password field. An error onSubmit throws is shown and the input stays.
	 * After success, or after 10 seconds, the fields go back to their value.
	 */
	form(options: { fields: (Field | false | null | undefined)[]; submit?: string; onSubmit: (values: Record<string, FieldValue>) => unknown }): UiNode;
	menu(label: string, items: (MenuItem | "separator" | false | null | undefined)[], options?: { icon?: IconName; iconOnly?: boolean }): UiNode;
	/** Starts on the first tab. Code can't choose or read the open one. */
	tabs(tabs: { label: string; children: UiContent }[]): UiNode;
	/** From 0 to 1. Leave the value out while it is unknown. */
	progress(value?: number | null, options?: { label?: string }): UiNode;
	/** A button that opens a dialog. Code can't open it. A form in it closes it once onSubmit is done. The children are drawn before it opens. */
	dialog(label: string, options: { title: string; description?: string; icon?: IconName; kind?: "primary" | "secondary" | "quiet" | "danger"; children: UiContent }): UiNode;
	/**
	 * A web page of your own in a locked frame, for charts and anything else.
	 * In the page, ao.send(value) calls onMessage and ao.onData(listener) gets data.
	 * It has the theme as CSS variables such as --foreground, --muted-foreground, --border, --card and --chart-1; the guide lists all.
	 * Keep html the same and pass changes in data: new html reloads the page.
	 * Links, navigator.clipboard, dragging out, localStorage, downloads and confirm() don't work in it.
	 * height is only the start (120, or 320 on a page, panel or dialog); then it follows the content, from 80 to 2000.
	 */
	web(options: { html: string; title: string; height?: number; data?: Json; onMessage?: (value: Json) => unknown }): UiNode;
}

export interface Listed {
	title: string;
	detail?: string;
	icon?: IconName;
	badge?: UiChild;
	onClick?: () => unknown;
	/**
	 * Lets the user drag this item onto a chat. This text then goes in its message box, line breaks
	 * included, and the user decides whether to send it. A drag can't start inside a dialog or `web`.
	 */
	drag?: string;
	actions?: UiContent;
}
export interface MenuItem {
	label: string;
	icon?: IconName;
	danger?: boolean;
	disabled?: boolean;
	onClick: () => unknown;
}

/**
 * What the file named in "screen" gets. It is plain JavaScript that runs in the app's own window, not in the
 * plugin's process: export default (ao) => { … }. It may return a function that runs when the plugin stops.
 * Names that start with use are React hooks: call them only inside a component.
 */
export interface ScreenAo {
	readonly plugin: { readonly id: string; readonly name: string };
	/** The app's own React. Don't bring another. */
	readonly React: any;
	/** React.createElement: h("div", { className: "box" }, "Hello"). */
	readonly h: (type: any, props?: object | null, ...children: any[]) => any;
	/** The app's own controls. Button, Input and Textarea take what the HTML elements take; Button also variant: "primary" | "secondary" | "outline" | "ghost" | "quiet" | "destructive" and size: "sm", Badge variant: "neutral" | "error". Select takes { label, value, options: { value, label }[], onChange, placeholder }, Dialog { open, onClose, title }, Icon { name }, Markdown { text }. */
	readonly ui: Record<"Button" | "Badge" | "Input" | "Textarea" | "Select" | "Dialog" | "Icon" | "Markdown", any>;

	/** Draws your component instead of the app's own part. Needs "replace.board" or "replace.chat.message" in uses.ui. */
	replace(name: "board", component: (props: { projectId?: string; hostId?: string }) => any): void;
	/** original is the app's own message, ready to put inside yours. */
	replace(name: "chat.message", component: (props: { message: ScreenMessage; workerId: string; projectId: string; hostId?: string; original: any }) => any): void;
	/** CSS for the whole app. Calling it again replaces it. Needs "look" in uses.ui. */
	style(css: string): void;

	/** The other computers the user is connected to. */
	useComputers(): { hostId: string; name: string }[];
	useProjects(hostId?: string): { projectId: string; name: string; hostId?: string }[];
	/** Changes by itself as the workers do. Leaves out orchestrators and archived workers. */
	useWorkers(filter?: { projectId?: string; hostId?: string }): ScreenWorker[];
	/** The installed agents. */
	useAgents(hostId?: string): { agent: string; name: string }[];
	useModels(agent: string, hostId?: string): { model: string; name: string; efforts: string[] }[];

	/** Only after a click or key press in your part, one worker for each. Resolves before the worker is ready. Needs "startWorker" in uses.actions. */
	startWorker(input: {
		projectId: string;
		hostId?: string;
		prompt: string;
		agent?: string;
		model?: string;
		effort?: string;
		branch?: string;
		baseBranch?: string;
		place?: "worktree" | "docker";
	}): Promise<{ workerId: string }>;
	openWorker(worker: { workerId: string; projectId: string; hostId?: string }): void;
}

export interface ScreenMessage {
	id: string;
	role: "user" | "agent";
	text: string;
	createdAt: string;
	/** True while the agent is still writing it. */
	streaming: boolean;
}

export interface ScreenWorker {
	workerId: string;
	workerName: string;
	projectId: string;
	hostId?: string;
	agent: string;
	agentName: string;
	status: string;
	/** What it is doing now, in the words the app shows. Look at failed, queuePosition and starting first. */
	step: string;
	column: "building" | "validating" | "needs_review" | "ready";
	starting: boolean;
	/** Why it couldn't start. Set only then. */
	failed?: string;
	/** Its place in the line while the project's worker limit holds it back. */
	queuePosition?: number;
	/** One plain line of the newest text in its chat: its answer, or the message it is working on. */
	lastText?: string;
	branch?: string;
	commits?: number;
	prs: { url: string; number: number; state: string; ci: string }[];
	createdAt?: string;
	/** ISO time of its last change of any kind. */
	updatedAt: string;
}
