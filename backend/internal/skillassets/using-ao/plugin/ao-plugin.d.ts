/**
 * Everything a plugin can do in this version of Orchestrator (plugin API 1).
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
}

export interface PullRequestEvent extends WorkerEvent {
	pr: PullRequest;
}

export interface ReviewEvent extends PullRequestEvent {
	review: Review;
}

/** Each event and what your function receives. List the ones you use in uses.events. */
export interface Events {
	/** A worker was created. */
	"worker.started": WorkerEvent;
	/** A worker did some work and was then idle for 1 minute. Once each time it stops. */
	"worker.finished": WorkerEvent;
	/** A worker waits for the user, for example for a permission. */
	"worker.needsInput": WorkerEvent;
	/** A worker's pull request was opened. */
	"pr.opened": PullRequestEvent;
	/** A worker's pull request got new commits. */
	"pr.updated": PullRequestEvent;
	"pr.merged": PullRequestEvent;
	/** The CI checks of the newest commit failed. */
	"ci.failed": PullRequestEvent;
	/** The CI checks of the newest commit passed. */
	"ci.passed": PullRequestEvent;
	/** One of Orchestrator's reviewers finished. */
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
	prompt: string;
	name?: string;
	/** The coding agent, such as "claude-code". Left out, the project's own choice. */
	agent?: string;
}

/**
 * The steps of a workflow. Each call of your event function is one workflow.
 * The first argument is always the step's name: the user reads it, and it must
 * be different for each step of the workflow. A step that finished is not done
 * again after a restart; it returns its saved result.
 */
export interface Steps {
	/** Runs your own code and saves what it returns. May run again if Orchestrator closes during it. Limit: 30 minutes. */
	step<T extends Json | void>(name: string, work: () => T | Promise<T>, options?: { timeoutMinutes?: number }): Promise<T>;

	/** Runs a shell command in the worker's folder. A command that fails is a normal result. Limit: 30 minutes. Needs "run". */
	run(name: string, command: string, options?: { timeoutMinutes?: number }): Promise<RunResult>;

	/** Asks the user and waits, for days if needed. Returns the answer they picked. Up to 6 answers. Needs "ask". */
	ask<const Option extends string>(name: string, question: string, options: readonly Option[]): Promise<Option>;

	/** Sends this event's worker back to work with a message, and ends the workflow. Needs "sendBack". */
	sendBack(name: string, message: string): Promise<void>;

	/** Sends a message to this event's worker, or to another one. Needs "message". */
	message(name: string, message: string, options?: { workerId?: string }): Promise<void>;

	/** Starts a worker, in this event's project unless you name another. Needs "startWorker". */
	startWorker(name: string, worker: NewWorker & { projectId?: string }): Promise<{ workerId: string }>;

	/** Shows the user a notification that opens this event's worker, or another one. Needs "notify". */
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

	/** The workers in those projects, with their pull requests and reviews. */
	workers(filter?: { projectId?: string }): Promise<Worker[]>;
	worker(workerId: string): Promise<Worker>;

	/**
	 * These three are for code outside an event function. They are not saved, so
	 * inside one use the event's own message, startWorker and notify.
	 */
	message(workerId: string, message: string): Promise<void>;
	startWorker(input: NewWorker & { projectId: string }): Promise<{ workerId: string }>;
	notify(input: { workerId: string; title: string; body?: string }): Promise<void>;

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
