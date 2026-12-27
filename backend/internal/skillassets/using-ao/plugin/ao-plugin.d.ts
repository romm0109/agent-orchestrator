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
