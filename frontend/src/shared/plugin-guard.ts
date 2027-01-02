/** Why plugins' screen code is held back, and whose code ran last. */
export type PluginHold = { reason: "froze" | "crashed" | "shortcut"; plugin?: { id: string; name: string } };

export const PLUGIN_GUARD = {
	hold: "pluginGuard:hold",
	release: "pluginGuard:release",
	enter: "pluginGuard:enter",
	ping: "pluginGuard:ping",
	pong: "pluginGuard:pong",
} as const;

/** Where the app's own origin serves plugins' approved screen code from: {path}{pluginId}/screen/{hash}/{file}. */
export const PLUGIN_SCREEN_PATH = "/plugin-screens/";
