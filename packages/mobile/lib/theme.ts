// Mission Control palette. Color = meaning; most states get none.
//
//   coral (accent)  = interactive emphasis: primary actions, selected controls
//   peach (orange)  = a working agent (alive, running)
//   amber           = needs your input / attention
//   red             = failing / stuck / crashed
//   green           = mergeable / passed / approved
//   lilac (purple)  = merged
//   muted           = terminal states: done, killed
//   blue            = a stopped or exited worker, matching the desktop board
//
// The terminal's ANSI ramp further down is the one exception: a terminal's 16
// colors are a compatibility surface owned by the agent TUIs, not part of this
// palette, and agents print in them by name.
//
// Two palettes of one shape: deep teal surfaces with cream text, or pale
// teal ones with dark teal text, and one coral accent. The accent is text as
// well as fill, so it is lightened on dark and darkened on light until it
// clears 4.5:1; the semantic colours are darkened for light the same way.
//
// There is deliberately no exported `theme` const. A default would let a screen
// keep rendering dark while compiling cleanly; without one, `tsc` names every
// call site that still needs the hook.

import { DEFAULT_THEME_STYLE, getThemeDefinition, type ThemeStyle } from "../../shared/theme/palettes";
import { deriveMobileTheme, deriveTerminalTheme } from "./themeDerive";

export type Theme = {
	bgBase: string;
	bgColumn: string;
	bgSurface: string;
	bgElevated: string;
	bgElevatedHover: string;
	bgSubtle: string;

	textPrimary: string;
	textSecondary: string;
	textTertiary: string;
	textFaint: string;

	borderSubtle: string;
	borderDefault: string;
	borderStrong: string;

	/** Interactive emphasis, as a fill and as text. */
	accent: string;
	accentTint: string;
	accentBorder: string;
	accentPressed: string;
	/**
	 * The theme's own accent, for links, text selection and the cursor.
	 */
	highlight: string;
	/**
	 * Android's text-selection fill: the highlight, translucent so the selected
	 * text stays legible (iOS draws its own tint from `highlight`). The default
	 * palette keeps it equal to `accentBorder`.
	 */
	selection: string;

	orange: string;
	blue: string;
	amber: string;
	red: string;
	green: string;
	purple: string;

	tintOrange: string;
	tintBlue: string;
	tintAmber: string;
	tintRed: string;
	tintGreen: string;
	tintPurple: string;

	/** Ink on a filled accent surface (primary button, send, mic). */
	onAccent: string;
	/** Ink on a filled `red` surface (the recording mic): white, as the system draws it. */
	onDestructive: string;
	/**
	 * Ink, text included, on a filled `green` or `purple` surface (the success
	 * button, the merge track): white where it reads, dark on a dark theme's pale
	 * fills.
	 */
	onStatus: string;
	/** Scrim behind modals. */
	scrim: string;

	fontMono: string;
};

/** The renderer's mono: `--font-family-mono` starts at Geist Mono. */
const FONT_MONO = "GeistMono_400Regular";

export const darkTheme: Theme = {
	bgBase: "#05282c",
	bgColumn: "#05282c",
	bgSurface: "#083a3f",
	bgElevated: "#0f474c",
	bgElevatedHover: "#155560",
	bgSubtle: "rgba(255,246,234,0.05)",

	textPrimary: "#fff6ea",
	textSecondary: "#a5cdc8",
	textTertiary: "#93bab5",
	textFaint: "#6f9a96",

	borderSubtle: "rgba(255,246,234,0.08)",
	borderDefault: "rgba(255,246,234,0.12)",
	borderStrong: "rgba(255,246,234,0.18)",

	accent: "#ff8d72",
	accentTint: "rgba(255,118,87,0.16)",
	accentBorder: "rgba(255,118,87,0.38)",
	accentPressed: "rgba(255,118,87,0.26)",
	highlight: "#ffa892",
	selection: "rgba(255,118,87,0.32)",

	orange: "#ffb199",
	blue: "#6fd8ff",
	amber: "#ffc65c",
	red: "#ff8078",
	green: "#5fe0a8",
	purple: "#c9b8ff",

	tintOrange: "rgba(255,177,153,0.14)",
	tintBlue: "rgba(111,216,255,0.14)",
	tintAmber: "rgba(255,198,92,0.14)",
	tintRed: "rgba(255,128,120,0.14)",
	tintGreen: "rgba(95,224,168,0.14)",
	tintPurple: "rgba(201,184,255,0.14)",

	onAccent: "#2a0b03",
	onDestructive: "#2a0b03",
	// The page colour: white is under 2.4:1 on these pale fills.
	onStatus: "#05282c",
	scrim: "rgba(0,0,0,0.56)",

	fontMono: FONT_MONO,
};

export const lightTheme: Theme = {
	bgBase: "#eef5f3",
	bgColumn: "#eef5f3",
	bgSurface: "#ffffff",
	bgElevated: "#dcebe8",
	bgElevatedHover: "#cfe2de",
	bgSubtle: "rgba(5,40,44,0.04)",

	textPrimary: "#05282c",
	textSecondary: "#41605f",
	textTertiary: "#4d6b69",
	textFaint: "#7a9492",

	// Alpha rather than solid hex, mirroring the dark ramp's structure so a
	// hairline behaves the same over a card and over the canvas.
	borderSubtle: "rgba(5,40,44,0.08)",
	borderDefault: "rgba(5,40,44,0.12)",
	borderStrong: "rgba(5,40,44,0.2)",

	accent: "#b83f1e",
	accentTint: "rgba(255,118,87,0.16)",
	accentBorder: "rgba(168,60,31,0.36)",
	accentPressed: "rgba(255,118,87,0.28)",
	highlight: "#a83c1f",
	selection: "rgba(255,118,87,0.28)",

	// Hue kept, darkened for contrast on white — each clears 4.5:1 both on the
	// canvas and on its own tint, which is where these actually render.
	orange: "#a83c1f",
	blue: "#0b679c",
	amber: "#7d4e00",
	red: "#b3261e",
	green: "#0f6643",
	purple: "#6b3fb5",

	tintOrange: "rgba(168,60,31,0.1)",
	tintBlue: "rgba(11,103,156,0.1)",
	tintAmber: "rgba(125,78,0,0.1)",
	tintRed: "rgba(179,38,30,0.08)",
	tintGreen: "rgba(15,102,67,0.1)",
	tintPurple: "rgba(107,63,181,0.1)",

	onAccent: "#ffffff",
	onDestructive: "#ffffff",
	onStatus: "#ffffff",
	scrim: "rgba(0,0,0,0.32)",

	fontMono: FONT_MONO,
};

export type ColorScheme = "light" | "dark";

// Derived palettes are cached so each (style, scheme) pair keeps one identity:
// useThemedStyles memoises on the theme object, and a fresh object per render
// would rebuild every stylesheet.
const derivedThemes = new Map<string, Theme>();

/**
 * The palette to render. `style` is a named theme from the shared catalog
 * (packages/shared/theme/palettes.ts); the default, PullCrew, is the
 * hand-tuned palette above rather than a derivation.
 */
export function themeFor(scheme: ColorScheme, style: ThemeStyle = DEFAULT_THEME_STYLE): Theme {
	if (style === DEFAULT_THEME_STYLE) return scheme === "light" ? lightTheme : darkTheme;
	const key = `${style}:${scheme}`;
	let theme = derivedThemes.get(key);
	if (!theme) {
		theme = deriveMobileTheme(getThemeDefinition(style)[scheme], scheme, FONT_MONO);
		derivedThemes.set(key, theme);
	}
	return theme;
}

// ---- Terminal --------------------------------------------------------------

// The terminal's own ramp, kept apart from the product palette: agent TUIs own
// the semantic meaning of the ANSI slots, so a red from a test runner must not
// be redefined by our "failing" red. Values ported from the desktop's
// frontend/src/renderer/lib/terminal-themes.ts + tokens.css.
export type TerminalTheme = {
	background: string;
	foreground: string;
	cursor: string;
	black: string;
	red: string;
	green: string;
	yellow: string;
	blue: string;
	magenta: string;
	cyan: string;
	white: string;
	brightBlack: string;
	brightRed: string;
	brightGreen: string;
	brightYellow: string;
	brightBlue: string;
	brightMagenta: string;
	brightCyan: string;
	brightWhite: string;
};

const darkTerminal: TerminalTheme = {
	background: "#05282c",
	foreground: "#e6e4d8",
	cursor: "#ff7657",
	// Collapsed into the background on purpose, so a TUI that fills a row with
	// "black" draws an invisible band instead of a bar. Agent TUIs use this slot
	// only as a fill — as a foreground it would be unreadable on their own dark
	// canvas — so nothing legitimate is lost, and the user's submitted prompt sits
	// on the terminal background in both themes rather than in a black stripe.
	black: "#05282c",
	red: "#ff8a83",
	green: "#66dba4",
	yellow: "#ffc65c",
	blue: "#6fb8ff",
	magenta: "#d9a5e8",
	cyan: "#6fd8e0",
	white: "#d9e4db",
	brightBlack: "#7fa9a5",
	brightRed: "#ffa59f",
	brightGreen: "#8aebc1",
	brightYellow: "#ffd88c",
	brightBlue: "#9ccfff",
	brightMagenta: "#e8c4f2",
	brightCyan: "#9ce6ec",
	brightWhite: "#fff6ea",
};

const lightTerminal: TerminalTheme = {
	background: "#eef5f3",
	foreground: "#17393c",
	cursor: "#c2431f",
	// See the dark palette: same reasoning, and the reason the prompt band was a
	// stark black bar on a light canvas.
	black: "#eef5f3",
	red: "#a13c37",
	green: "#2e6b3e",
	yellow: "#87660f",
	blue: "#3b5aa6",
	magenta: "#7b5799",
	cyan: "#3d7a7a",
	white: "#666d75",
	brightBlack: "#4c535b",
	brightRed: "#7e3330",
	brightGreen: "#265231",
	brightYellow: "#6b5108",
	brightBlue: "#31487f",
	brightMagenta: "#5f4476",
	brightCyan: "#316061",
	brightWhite: "#24292f",
};

export function terminalTheme(scheme: ColorScheme, style: ThemeStyle = DEFAULT_THEME_STYLE): TerminalTheme {
	if (style === DEFAULT_THEME_STYLE) return scheme === "light" ? lightTerminal : darkTerminal;
	return deriveTerminalTheme(getThemeDefinition(style)[scheme], scheme);
}

// ---- Status vocabulary -----------------------------------------------------

// AO's attention levels, in urgency order. Drives the board sections.
export type AttentionLevel = "merge" | "action" | "respond" | "review" | "pending" | "working" | "done";

export type AttentionMeta = { label: string; color: string; tint: string; order: number };

export function attentionMetaFor(t: Theme): Record<string, AttentionMeta> {
	return {
		merge: { label: "Ready to merge", color: t.green, tint: t.tintGreen, order: 0 },
		action: { label: "Needs you", color: t.amber, tint: t.tintAmber, order: 1 },
		respond: { label: "Needs you", color: t.amber, tint: t.tintAmber, order: 1 },
		review: { label: "Review", color: t.red, tint: t.tintRed, order: 2 },
		pending: { label: "In review", color: t.textTertiary, tint: t.bgSubtle, order: 3 },
		working: { label: "Working", color: t.orange, tint: t.tintOrange, order: 4 },
		done: { label: "Done", color: t.textTertiary, tint: t.bgSubtle, order: 5 },
	};
}

export type StatusVisual = { color: string; label: string; breathing?: boolean };

// One status maps to one dot color and short label. Mirrors AO's getStatusSpec so
// the phone speaks the same visual language as the dashboard.
export function statusVisual(t: Theme, status?: string | null): StatusVisual {
	switch (status) {
		case "spawning":
			return { color: t.textSecondary, label: "Starting" };
		case "working":
			return { color: t.orange, label: "Working", breathing: true };
		case "detecting":
			return { color: t.orange, label: "Detecting", breathing: true };
		case "needs_input":
			return { color: t.amber, label: "Needs input" };
		case "changes_requested":
			return { color: t.amber, label: "Changes req." };
		// Unresolved comments from a non-blocking review (not a formal
		// changes-requested decision) -- see agent-orchestrator#5765.
		case "commented":
			return { color: t.amber, label: "Commented" };
		case "stuck":
			return { color: t.red, label: "Stuck" };
		case "errored":
			return { color: t.red, label: "Crashed" };
		case "ci_failed":
			return { color: t.red, label: "CI failed" };
		case "pr_open":
			return { color: t.textSecondary, label: "PR open" };
		case "review_pending":
			return { color: t.textSecondary, label: "In review" };
		case "approved":
			return { color: t.green, label: "Approved" };
		case "mergeable":
			return { color: t.green, label: "Mergeable" };
		// Merged used to drop out of the success hue into the same muted grey as
		// "done" and "killed", which made a landed pull request look like a session
		// that had merely switched off. It has its own hue now: one state, one colour.
		case "merged":
			return { color: t.purple, label: "Merged" };
		case "done":
			return { color: t.green, label: "Done" };
		case "idle":
			return { color: t.textTertiary, label: "Idle" };
		// Without these four the wire value leaks into the UI verbatim — the board
		// was rendering a literal "no_signal". Labels from desktop's
		// sessionStatusViews so the two apps say the same words.
		case "no_signal":
			return { color: t.textTertiary, label: "No signal" };
		case "exited":
			return { color: t.blue, label: "Exited" };
		case "draft":
			return { color: t.textSecondary, label: "Draft PR" };
		case "unknown":
			return { color: t.textTertiary, label: "Unknown" };
		case "cleanup":
			return { color: t.textTertiary, label: "Cleanup" };
		case "killed":
		case "terminated":
			return { color: t.textFaint, label: "Terminated" };
		default:
			return { color: t.textTertiary, label: status ?? "unknown" };
	}
}
