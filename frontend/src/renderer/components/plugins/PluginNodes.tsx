import { createContext, type ReactNode, useContext, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { actOnPlugin, type PluginContext } from "../../lib/plugin-ui";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import type { PluginButtonKind, PluginCall, PluginChild, PluginField, PluginFieldValue, PluginListItem, PluginNode, PluginTone } from "../../types/plugin-ui";
import { AppLink } from "../AppLink";
import { SettingsOptionMenu } from "../settings/SettingsOptionMenu";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
	Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle, settingsDialogBodyClass, settingsDialogContentClass, settingsDialogFooterClass, settingsDialogHeaderClass,
} from "../ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "../ui/dropdown-menu";
import { Input } from "../ui/input";
import { Pressable } from "../ui/pressable";
import { Switch } from "../ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "../ui/tabs";
import { Textarea } from "../ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip";
import { pluginIcon } from "./plugin-icons";
import { PluginWebFrame } from "./PluginWebFrame";

/** `row` is one line of the sidebar, `inline` a spot inside the app's own UI, `page` the plugin's own space. */
export type PluginDensity = "row" | "inline" | "page";

type PartValue = { plugin: string; part: string; context: PluginContext; density: PluginDensity };

export const PluginPartContext = createContext<PartValue | null>(null);
const CloseDialogContext = createContext<(() => void) | null>(null);

function usePart(): PartValue {
	const value = useContext(PluginPartContext);
	if (!value) throw new Error("a plugin node outside a plugin part");
	return value;
}

/** Runs one of the plugin's functions, and shows what it throws. */
function useCall() {
	const { plugin, part, context } = usePart();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const [busy, setBusy] = useState(false);
	const run = async (call: PluginCall, value?: unknown): Promise<boolean> => {
		setBusy(true);
		try {
			await actOnPlugin(plugin, part, context, call.call, value);
			return true;
		} catch (error) {
			showToast(error instanceof Error ? error.message : String(error), undefined, "error");
			return false;
		} finally {
			setBusy(false);
		}
	};
	return { busy, run };
}

const tones: Record<PluginTone, string> = {
	default: "",
	muted: "text-muted-foreground",
	success: "text-success",
	warning: "text-warning",
	danger: "text-error",
};
const badgeVariants = { default: "neutral", muted: "outline", success: "success", warning: "warning", danger: "error" } as const;
const buttonVariants = { primary: "primary", secondary: "secondary", quiet: "quiet", danger: "destructive" } as const;
const gaps = { small: "gap-1", normal: "gap-2", large: "gap-4" };
const alignments = { start: "justify-start", center: "justify-center", end: "justify-end", between: "justify-between" };

const wideNodes = new Set<PluginNode["type"]>(["card", "list", "table", "form", "tabs", "progress", "web"]);

export function fillsWidth(node: PluginChild | undefined): boolean {
	if (!node || typeof node !== "object") return false;
	if (node.type === "row") return node.align === "between" || node.children.some(fillsWidth);
	return node.type === "column" ? node.children.some(fillsWidth) : wideNodes.has(node.type);
}

export function PluginChildren({ nodes }: { nodes: PluginChild[] }) {
	return nodes.map((node, index) => <PluginNodeView key={`${index}:${node && typeof node === "object" ? node.type : "text"}`} node={node} />);
}

export function PluginNodeView({ node }: { node: PluginChild | undefined }): ReactNode {
	const { density } = usePart();
	if (node === null || node === undefined || typeof node === "boolean") return null;
	if (typeof node !== "object") return <span className="min-w-0 break-words">{node}</span>;
	switch (node.type) {
		case "text":
			return (
				<span
					className={cn(
						"min-w-0 break-words",
						node.size === "small" && "text-xs",
						node.size === "title" && "text-body font-semibold",
						node.bold && "font-medium",
						node.code && "font-mono text-xs",
						tones[node.tone ?? "default"],
					)}
				>
					{node.text}
				</span>
			);
		case "link":
			return /^https?:\/\//i.test(node.url)
				? <AppLink className="min-w-0 break-words underline decoration-border underline-offset-2 hover:decoration-current" href={node.url} noHoverPreview rel="noopener noreferrer" systemBrowser target="_blank">{node.label}</AppLink>
				: <span>{node.label}</span>;
		case "icon": {
			const Icon = pluginIcon(node.name);
			return <Icon aria-hidden={node.label ? undefined : true} aria-label={node.label} role={node.label ? "img" : undefined} className={cn("size-icon-sm shrink-0", tones[node.tone ?? "default"])} />;
		}
		case "badge": {
			const Icon = node.icon ? pluginIcon(node.icon) : null;
			return <Badge variant={badgeVariants[node.tone ?? "default"]}>{Icon ? <Icon aria-hidden="true" /> : null}{node.label}</Badge>;
		}
		case "button":
			return <NodeButton node={node} />;
		case "row":
			return (
				<div className={cn("flex min-w-0 max-w-full items-center", gaps[node.gap ?? "normal"], alignments[node.align ?? "start"], node.align === "between" && "w-full", node.wrap !== false && "flex-wrap")}>
					<PluginChildren nodes={node.children} />
				</div>
			);
		case "column":
			return <div className={cn("flex w-full min-w-0 flex-col items-start", gaps[node.gap ?? "normal"])}><PluginChildren nodes={node.children} /></div>;
		case "card":
			return (
				<section className="flex w-full min-w-0 flex-col gap-3 rounded-lg border border-border bg-card p-4 text-card-foreground">
					{node.title || node.actions.length > 0 ? (
						<div className="flex min-w-0 items-center justify-between gap-3">
							<h3 className="min-w-0 truncate text-sm font-medium text-foreground">{node.title}</h3>
							{node.actions.length > 0 ? <div className="flex shrink-0 items-center gap-1"><PluginChildren nodes={node.actions} /></div> : null}
						</div>
					) : null}
					<div className="flex min-w-0 flex-col items-start gap-2"><PluginChildren nodes={node.children} /></div>
				</section>
			);
		case "list":
			return <ul className="flex w-full min-w-0 flex-col divide-y divide-border">{node.items.map((item, index) => <ListRow item={item} key={index} />)}</ul>;
		case "table":
			return (
				<Table>
					<TableHeader><TableRow>{node.columns.map((column, index) => <TableHead key={index}>{column}</TableHead>)}</TableRow></TableHeader>
					<TableBody>
						{node.rows.map((row, index) => (
							<TableRow key={index}>{row.map((cell, at) => <TableCell key={at}><PluginNodeView node={cell} /></TableCell>)}</TableRow>
						))}
					</TableBody>
				</Table>
			);
		case "form":
			return <NodeForm node={node} />;
		case "menu":
			return <NodeMenu node={node} />;
		case "tabs":
			return (
				<Tabs className="flex w-full min-w-0 flex-col gap-3" defaultValue="0">
					<TabsList variant="segmented">{node.tabs.map((tab, index) => <TabsTrigger key={index} value={String(index)}>{tab.label}</TabsTrigger>)}</TabsList>
					{node.tabs.map((tab, index) => (
						<TabsContent className="flex min-w-0 flex-col items-start gap-2" key={index} value={String(index)}><PluginChildren nodes={tab.children} /></TabsContent>
					))}
				</Tabs>
			);
		case "progress":
			return <NodeProgress label={node.label} value={node.value} />;
		case "dialog":
			return <NodeDialog node={node} />;
		case "web":
			return <NodeWeb node={node} inline={density !== "page"} />;
		default:
			throw new Error(`unknown part "${String((node as { type: unknown }).type)}"`);
	}
}

type NodeOf<Type extends PluginNode["type"]> = Extract<PluginNode, { type: Type }>;

function useButtonLook(kind: PluginButtonKind | undefined, iconOnly: boolean | undefined) {
	const { density } = usePart();
	const small = density !== "page";
	return {
		variant: kind ? buttonVariants[kind] : small ? ("quiet" as const) : ("secondary" as const),
		size: iconOnly ? (small ? ("icon-xs" as const) : ("icon-sm" as const)) : small ? ("xs" as const) : ("sm" as const),
		className: density === "row" && !iconOnly ? "max-w-full min-w-0 [&_span]:truncate" : "max-w-full min-w-0",
	};
}

function WithHelp({ help, children }: { help?: string; children: ReactNode }) {
	return help ? <Tooltip><TooltipTrigger asChild>{children}</TooltipTrigger><TooltipContent>{help}</TooltipContent></Tooltip> : children;
}

function NodeButton({ node }: { node: NodeOf<"button"> }) {
	const { busy, run } = useCall();
	const Icon = node.icon || node.iconOnly ? pluginIcon(node.icon) : null;
	return (
		<WithHelp help={node.help ?? (node.iconOnly ? node.label : undefined)}>
			<Button {...useButtonLook(node.kind, node.iconOnly)} aria-label={node.iconOnly ? node.label : undefined} disabled={node.disabled} loading={busy} onClick={() => void run(node.onClick)} type="button">
				{Icon ? <Icon aria-hidden="true" /> : null}
				{node.iconOnly ? null : node.label}
			</Button>
		</WithHelp>
	);
}

function NodeMenu({ node }: { node: NodeOf<"menu"> }) {
	const { busy, run } = useCall();
	const Icon = node.icon || node.iconOnly ? pluginIcon(node.icon ?? "more") : null;
	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button {...useButtonLook(undefined, node.iconOnly)} aria-label={node.iconOnly ? node.label : undefined} loading={busy} type="button">
					{Icon ? <Icon aria-hidden="true" /> : null}
					{node.iconOnly ? null : node.label}
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="start">
				{node.items.map((item, index) => {
					if (item.separator) return <DropdownMenuSeparator key={index} />;
					const ItemIcon = item.icon ? pluginIcon(item.icon) : null;
					return (
						<DropdownMenuItem disabled={item.disabled} key={index} onSelect={() => void run(item.onClick)} variant={item.danger ? "destructive" : "default"}>
							{ItemIcon ? <ItemIcon aria-hidden="true" /> : null}
							{item.label}
						</DropdownMenuItem>
					);
				})}
			</DropdownMenuContent>
		</DropdownMenu>
	);
}

function ListRow({ item }: { item: PluginListItem }) {
	const { busy, run } = useCall();
	const Icon = item.icon ? pluginIcon(item.icon) : null;
	const onClick = item.onClick;
	const body = (
		<>
			{Icon ? <Icon aria-hidden="true" className="size-icon-md shrink-0 text-muted-foreground group-hover:text-foreground" /> : null}
			<span className="flex min-w-0 flex-1 flex-col">
				<span className="truncate text-sm text-foreground">{item.title}</span>
				{item.detail ? <span className="truncate text-xs text-muted-foreground">{item.detail}</span> : null}
			</span>
			{item.badge !== undefined ? <PluginNodeView node={item.badge} /> : null}
		</>
	);
	return (
		<li className="flex min-w-0 items-center gap-2 py-2">
			{onClick
				? <Pressable aria-busy={busy || undefined} className="group flex min-w-0 flex-1 items-center gap-2" disabled={busy} onClick={() => void run(onClick)}>{body}</Pressable>
				: <div className="flex min-w-0 flex-1 items-center gap-2">{body}</div>}
			{item.actions.length > 0 ? <div className="flex shrink-0 items-center gap-1"><PluginChildren nodes={item.actions} /></div> : null}
		</li>
	);
}

function NodeProgress({ value, label }: { value: number | null; label?: string }) {
	const percent = value === null ? undefined : Math.round(Math.min(1, Math.max(0, value)) * 100);
	return (
		<div className="flex w-full min-w-24 flex-col gap-1">
			{label ? <div className="flex justify-between gap-2 text-xs text-muted-foreground"><span>{label}</span>{percent === undefined ? null : <span>{percent}%</span>}</div> : null}
			<div aria-label={label} aria-valuemax={100} aria-valuemin={0} aria-valuenow={percent} className="h-1 w-full overflow-hidden rounded-full bg-muted" role="progressbar">
				{percent === undefined
					? <div className="h-full w-1/3 animate-pulse rounded-full bg-primary motion-reduce:animate-none" />
					: <svg aria-hidden="true" className="block h-full w-full text-primary" preserveAspectRatio="none" viewBox="0 0 100 1"><rect fill="currentColor" height="1" width={percent} /></svg>}
			</div>
		</div>
	);
}

function startValue(field: PluginField): PluginFieldValue {
	if (field.value !== undefined) return field.value;
	return field.kind === "switch" ? false : field.kind === "number" ? null : "";
}

function NodeForm({ node }: { node: NodeOf<"form"> }) {
	const { t } = useTranslation();
	const { density } = usePart();
	const { busy, run } = useCall();
	const closeDialog = useContext(CloseDialogContext);
	const [edits, setEdits] = useState<Record<string, PluginFieldValue>>({});
	const id = useId();
	const values = Object.fromEntries(node.fields.map((field) => [field.name, edits[field.name] ?? startValue(field)]));
	const change = (name: string, value: PluginFieldValue) => setEdits((current) => ({ ...current, [name]: value }));
	const missing = node.fields.some((field) => field.required && (values[field.name] === "" || values[field.name] === null));
	return (
		<form
			className={cn("flex w-full min-w-0 flex-col items-start gap-3", !closeDialog && "max-w-content-max")}
			onSubmit={(event) => {
				event.preventDefault();
				event.stopPropagation();
				if (missing || busy) return;
				void run(node.onSubmit, values).then((done) => {
					if (!done) return;
					setEdits({});
					closeDialog?.();
				});
			}}
		>
			{node.fields.map((field) => {
				const fieldId = `${id}-${field.name}`;
				const value = values[field.name];
				const helpId = field.help ? `${fieldId}-help` : undefined;
				const help = field.help ? <p className="text-xs text-muted-foreground" id={helpId}>{field.help}</p> : null;
				if (field.kind === "switch") {
					return (
						<div className="flex w-full items-center justify-between gap-4" key={field.name}>
							<div className="min-w-0"><label className="text-control text-foreground" htmlFor={fieldId}>{field.label}</label>{help}</div>
							<Switch aria-describedby={helpId} checked={value === true} id={fieldId} onCheckedChange={(checked) => change(field.name, checked)} />
						</div>
					);
				}
				const text = value === null || value === undefined ? "" : String(value);
				const shared = { "aria-describedby": helpId, id: fieldId, placeholder: field.placeholder, required: field.required };
				return (
					<div className="flex w-full min-w-0 flex-col gap-1.5" key={field.name}>
						<label className="text-control text-foreground" htmlFor={fieldId}>{field.label}</label>
						{field.kind === "textarea" ? <Textarea {...shared} onChange={(event) => change(field.name, event.target.value)} value={text} />
							: field.kind === "select" ? (
								<div className="flex">
									<SettingsOptionMenu aria-label={field.label} menuAlign="start" onChange={(next) => change(field.name, next)} options={field.options ?? []} placeholder={field.placeholder ?? t("plugins.choose")} value={text} />
								</div>
							) : (
								<Input {...shared} onChange={(event) => change(field.name, field.kind === "number" ? (event.target.value === "" ? null : event.target.valueAsNumber) : event.target.value)} type={field.kind === "number" ? "number" : "text"} step="any" value={text} />
							)}
						{help}
					</div>
				);
			})}
			<Button className={cn(closeDialog && "self-end")} disabled={missing} loading={busy} size={density === "page" ? "sm" : "xs"} type="submit" variant="primary">{node.submit ?? t("plugins.save")}</Button>
		</form>
	);
}

function NodeDialog({ node }: { node: NodeOf<"dialog"> }) {
	const { t } = useTranslation();
	const part = usePart();
	const [open, setOpen] = useState(false);
	const Icon = node.icon ? pluginIcon(node.icon) : null;
	return (
		<>
			<Button {...useButtonLook(node.kind, false)} onClick={() => setOpen(true)} type="button">
				{Icon ? <Icon aria-hidden="true" /> : null}
				{node.label}
			</Button>
			<Dialog onOpenChange={setOpen} open={open}>
				<DialogContent {...(node.description ? {} : { "aria-describedby": undefined })} className={cn(settingsDialogContentClass, "w-[min(520px,calc(100vw-24px))]")} showCloseButton={false}>
					<div className={cn(settingsDialogHeaderClass, "border-b-0 p-5")} data-dialog-header="" data-slot="dialog-header">
						<DialogTitle className="settings-dialog-title text-base">{node.title}</DialogTitle>
						{node.description ? <DialogDescription>{node.description}</DialogDescription> : null}
					</div>
					<div className={cn(settingsDialogBodyClass, "flex flex-col items-start gap-3 overflow-y-auto px-5 pt-0 pb-3 text-sm")} data-slot="dialog-body">
						<PluginPartContext.Provider value={{ ...part, density: "page" }}>
							<CloseDialogContext.Provider value={() => setOpen(false)}><PluginChildren nodes={node.children} /></CloseDialogContext.Provider>
						</PluginPartContext.Provider>
					</div>
					<div className={cn(settingsDialogFooterClass, "border-t-0 p-4 pt-1")} data-slot="dialog-footer">
						<DialogClose asChild><Button type="button" variant="secondary">{t("common.close")}</Button></DialogClose>
					</div>
				</DialogContent>
			</Dialog>
		</>
	);
}

function NodeWeb({ node, inline }: { node: NodeOf<"web">; inline: boolean }) {
	const { plugin } = usePart();
	const { run } = useCall();
	const onMessage = node.onMessage;
	return <PluginWebFrame data={node.data} height={node.height ?? (inline ? 120 : 320)} onMessage={onMessage ? (value) => void run(onMessage, value) : undefined} page={node.page} plugin={plugin} title={node.title} />;
}
