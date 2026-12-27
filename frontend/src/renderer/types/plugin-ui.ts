export type PluginCall = { call: number };
export type PluginTone = "default" | "muted" | "success" | "warning" | "danger";
export type PluginButtonKind = "primary" | "secondary" | "quiet" | "danger";
export type PluginFieldValue = string | number | boolean | null;

export type PluginField = {
	name: string;
	label: string;
	kind?: "text" | "textarea" | "number" | "select" | "switch";
	value?: PluginFieldValue;
	placeholder?: string;
	help?: string;
	required?: boolean;
	options?: { value: string; label: string }[];
};

export type PluginMenuItem = { separator: true } | { separator?: undefined; label: string; icon?: string; danger?: boolean; disabled?: boolean; onClick: PluginCall };

export type PluginListItem = { title: string; detail?: string; icon?: string; badge?: PluginChild; onClick?: PluginCall; drag?: string; actions: PluginChild[] };

export type PluginNode =
	| { type: "text"; text: string; tone?: PluginTone; size?: "small" | "normal" | "title"; bold?: boolean; code?: boolean }
	| { type: "link"; label: string; url: string }
	| { type: "icon"; name: string; tone?: PluginTone; label?: string }
	| { type: "badge"; label: string; tone?: PluginTone; icon?: string }
	| { type: "button"; label: string; onClick: PluginCall; icon?: string; kind?: PluginButtonKind; iconOnly?: boolean; disabled?: boolean; help?: string }
	| { type: "row"; children: PluginChild[]; gap?: "small" | "normal" | "large"; align?: "start" | "center" | "end" | "between"; wrap?: boolean }
	| { type: "column"; children: PluginChild[]; gap?: "small" | "normal" | "large" }
	| { type: "card"; title?: string; children: PluginChild[]; actions: PluginChild[] }
	| { type: "list"; items: PluginListItem[] }
	| { type: "table"; columns: string[]; rows: PluginChild[][] }
	| { type: "form"; fields: PluginField[]; submit?: string; onSubmit: PluginCall }
	| { type: "menu"; label: string; items: PluginMenuItem[]; icon?: string; iconOnly?: boolean }
	| { type: "tabs"; tabs: { label: string; children: PluginChild[] }[] }
	| { type: "progress"; value: number | null; label?: string }
	| { type: "dialog"; label: string; title: string; description?: string; icon?: string; kind?: PluginButtonKind; children: PluginChild[] }
	| { type: "web"; page: string; title: string; height?: number; data?: unknown; onMessage?: PluginCall };

export type PluginChild = PluginNode | string | number | null | boolean;
