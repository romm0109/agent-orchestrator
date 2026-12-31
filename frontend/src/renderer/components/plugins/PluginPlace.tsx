import { Component, type MouseEvent, type ReactNode, type SyntheticEvent, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Plug, Settings2 } from "@/components/app-icons";
import { type PlacedPart, type PluginContext, type PluginPlaceName, type PluginPlacePosition, pluginAt, turnPluginOff, usePlacedParts, usePluginDrawing, useStableContext } from "../../lib/plugin-ui";
import { PLUGIN_PICK_PLACE, pluginPlaceCode, usePluginPicking } from "../../lib/plugin-picking";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuLabel, ContextMenuTrigger } from "../ui/context-menu";
import { fillsWidth, type PluginDensity, PluginNodeView, PluginPartContext } from "./PluginNodes";

/**
 * A named place plugins add to. It draws nothing until a plugin uses it.
 * `context` is what the place is about; null (a worker on Cloud, say) keeps plugins out.
 */
export function PluginPlace({ name, position, context, density = "inline", className }: {
	name: PluginPlaceName;
	position: PluginPlacePosition;
	context: PluginContext | null;
	density?: PluginDensity;
	className?: string;
}) {
	const placed = usePlacedParts(name, position, context ?? undefined);
	const picking = usePluginPicking() === "pick";
	if (!context || (placed.length === 0 && !picking)) return null;
	return (
		<>
			{picking ? <span className="inline-flex max-w-full shrink-0 rounded-sm bg-primary px-1 text-xs text-primary-foreground" data-plugin-added="" {...{ [PLUGIN_PICK_PLACE]: pluginPlaceCode(name, position) }}><span className="truncate">{name}</span></span> : null}
			{placed.length > 0 ? <PlacedParts className={className} context={context} density={density} name={name} placed={placed} /> : null}
		</>
	);
}

function PlacedParts({ name, placed, context, density, className }: { name: PluginPlaceName; placed: PlacedPart[]; context: PluginContext; density: PluginDensity; className?: string }) {
	const stable = useStableContext(context);
	return (
		<div className={cn("flex min-w-0 max-w-full gap-1.5 empty:hidden", density === "row" ? "flex-col" : "flex-wrap items-center", className)} data-plugin-added="" data-plugin-place={name}>
			{placed.map(({ plugin, part }) => (
				<PluginPartView context={stable} density={density} key={`${plugin.id}/${part.id}`} name={plugin.name} part={part.id} plugin={plugin.id} />
			))}
		</div>
	);
}

const stop = (event: SyntheticEvent) => event.stopPropagation();

/** One part of one plugin. A click in it never reaches what it sits in. */
export function PluginPartView({ plugin, name, part, context, density, className }: {
	plugin: string;
	name: string;
	part: string;
	context: PluginContext;
	density: PluginDensity;
	className?: string;
}) {
	const { t } = useTranslation();
	const drawing = usePluginDrawing(plugin, part, context);
	const value = useMemo(() => ({ plugin, part, context, density }), [plugin, part, context, density]);
	if (!drawing.node && !drawing.error) return null;
	const problem = (message: string) => <PartProblem message={message} name={name} />;
	return (
		<PluginPartMenu name={name} plugin={plugin}>
			<div
				aria-label={t("plugins.from", { name })}
				className={cn("min-w-0 max-w-full text-control text-foreground", (density === "page" || fillsWidth(drawing.node)) && "w-full", className)}
				data-plugin={plugin}
				data-plugin-part={part}
				onClick={stop}
				onDoubleClick={stop}
				onKeyDown={stop}
				onPointerDown={stop}
				role="group"
			>
				{drawing.error
					? problem(drawing.error)
					: <PartBoundary drawing={drawing.node} fallback={problem}><PluginPartContext.Provider value={value}><PluginNodeView node={drawing.node} /></PluginPartContext.Provider></PartBoundary>}
			</div>
		</PluginPartMenu>
	);
}

function PartProblem({ name, message }: { name: string; message: string }) {
	const { t } = useTranslation();
	return (
		<span className="inline-flex max-w-full min-w-0 items-center gap-1 text-xs text-muted-foreground" title={message}>
			<AlertTriangle aria-hidden="true" className="size-icon-sm shrink-0 text-warning" />
			<span className="truncate">{t("plugins.partFailed", { name })}</span>
		</span>
	);
}

/** Right-click on anything a plugin added: whose it is, and the way to turn it off. */
export function PluginPartMenu({ plugin, name, children }: { plugin: string; name: string; children: ReactNode }) {
	const { t } = useTranslation();
	const openGlobalSettings = useUiStore((state) => state.openGlobalSettings);
	const showToast = useUiStore((state) => state.showGlobalToast);
	const turnOff = () => {
		turnPluginOff(plugin).then(
			() => showToast(t("plugins.turnedOff", { name })),
			(error: unknown) => showToast(error instanceof Error ? error.message : String(error), undefined, "error"),
		);
	};
	return (
		<ContextMenu>
			<ContextMenuTrigger asChild onContextMenu={(event: MouseEvent) => event.stopPropagation()}>{children}</ContextMenuTrigger>
			<ContextMenuContent>
				<ContextMenuLabel>{t("plugins.from", { name })}</ContextMenuLabel>
				<ContextMenuItem onSelect={() => openGlobalSettings("plugins", { hostId: pluginAt(plugin).hostId })}><Settings2 aria-hidden="true" />{t("plugins.openSettings")}</ContextMenuItem>
				<ContextMenuItem onSelect={turnOff}><Plug aria-hidden="true" />{t("plugins.turnOff")}</ContextMenuItem>
			</ContextMenuContent>
		</ContextMenu>
	);
}

class PartBoundary extends Component<{ drawing: unknown; fallback: (message: string) => ReactNode; children: ReactNode }, { failed?: string; drawing?: unknown }> {
	override state: { failed?: string; drawing?: unknown } = {};
	static getDerivedStateFromError(error: unknown) {
		return { failed: error instanceof Error ? error.message : String(error) };
	}
	static getDerivedStateFromProps(props: { drawing: unknown }, state: { drawing?: unknown }) {
		return props.drawing === state.drawing ? null : { drawing: props.drawing, failed: undefined };
	}
	override render() {
		return this.state.failed === undefined ? this.props.children : this.props.fallback(this.state.failed);
	}
}
