import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { aoBridge } from "../../lib/bridge";
import { isClosedToPlugins } from "../../lib/plugin-anchors";
import { PLUGIN_PICK_PLACE, pluginElementCode, setPluginPicking, usePluginPicking } from "../../lib/plugin-picking";
import { useUiStore } from "../../stores/ui-store";
import { Button } from "../ui/button";

type Picked = { element: Element; code: string | null };

const BAR = "[data-plugin-pick-bar]";
const POINTER_EVENTS = ["pointerdown", "pointerup", "mousedown", "mouseup", "click", "dblclick", "contextmenu"] as const;

export function PluginPlacePicker() {
	const picking = usePluginPicking();
	return picking === "off" ? null : <Picker picks={picking === "pick"} />;
}

function pickedFor(from: Element): Picked {
	const place = from.closest(`[${PLUGIN_PICK_PLACE}]`);
	if (place) return { element: place, code: place.getAttribute(PLUGIN_PICK_PLACE) };
	const element = from.closest("button, a, [role='button'], [role='menuitem'], [role='tab']") ?? from.closest("svg")?.parentElement ?? from;
	return pickedAt(element);
}

const pickedAt = (element: Element): Picked => ({ element, code: isClosedToPlugins(element) || element === document.body || element === document.documentElement ? null : pluginElementCode(element) });

function Picker({ picks }: { picks: boolean }) {
	const { t } = useTranslation();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const [picked, setPicked] = useState<Picked | null>(null);
	const latest = useRef<Picked | null>(null);
	const frame = useRef<HTMLDivElement>(null);
	useEffect(() => {
		const show = (next: Picked | null) => {
			latest.current = next;
			setPicked(next);
			const box = next?.element.getBoundingClientRect();
			const outline = frame.current;
			if (!outline) return;
			outline.hidden = !box;
			if (box) Object.assign(outline.style, { left: `${box.left}px`, top: `${box.top}px`, width: `${box.width}px`, height: `${box.height}px` });
		};
		show(null);
		if (!picks) return;
		let hovered: Element | null = null;
		const stop = (event: Event) => {
			event.preventDefault();
			event.stopImmediatePropagation();
		};
		const inBar = (event: Event) => event.target instanceof Element && event.target.closest(BAR) !== null;
		const onMove = (event: PointerEvent) => {
			const target = event.target instanceof Element && !inBar(event) ? event.target : null;
			if (target === hovered) return;
			hovered = target;
			show(target && pickedFor(target));
		};
		const onPointer = (event: Event) => {
			if (inBar(event)) return;
			stop(event);
			const code = latest.current?.code;
			if (event.type !== "click" || !code) return;
			aoBridge.clipboard.writeText(code).then(
				() => showToast(t("plugins.pick.copied"), code, "top-center"),
				(error: unknown) => showToast(error instanceof Error ? error.message : String(error), undefined, "error"),
			);
		};
		const onKeyDown = (event: KeyboardEvent) => {
			if (event.key === "Escape") {
				stop(event);
				setPluginPicking("off");
			} else if (event.key === "ArrowUp") {
				stop(event);
				const around = latest.current?.element.parentElement;
				if (around && around !== document.body) show(pickedAt(around));
			}
		};
		const onScroll = () => {
			hovered = null;
			show(null);
		};
		window.addEventListener("pointermove", onMove, true);
		window.addEventListener("keydown", onKeyDown, true);
		window.addEventListener("scroll", onScroll, true);
		for (const type of POINTER_EVENTS) window.addEventListener(type, onPointer, true);
		return () => {
			window.removeEventListener("pointermove", onMove, true);
			window.removeEventListener("keydown", onKeyDown, true);
			window.removeEventListener("scroll", onScroll, true);
			for (const type of POINTER_EVENTS) window.removeEventListener(type, onPointer, true);
		};
	}, [picks, showToast, t]);
	const hint = !picks ? t("plugins.pick.paused") : picked && picked.code === null ? t("plugins.pick.closed") : t("plugins.pick.hint");
	return (
		<>
			<div aria-hidden="true" className="pointer-events-none fixed z-overlay rounded-sm bg-accent/20 ring-2 ring-ring" data-plugin-closed="" hidden ref={frame} />
			<div className="dialog-overlay-no-drag pointer-events-none fixed inset-x-0 bottom-6 z-overlay flex justify-center px-4" data-plugin-closed="">
				<div aria-label={t("settings.plugins.pick")} className="pointer-events-auto flex w-full max-w-2xl items-center gap-3 rounded-lg border border-border bg-popover py-2 pr-2 pl-4 text-control text-foreground shadow-lg" data-plugin-pick-bar="" role="toolbar">
					<div className="min-w-0 flex-1">
						<div className="truncate font-mono text-xs leading-5">{picked?.code ?? "\u00a0"}</div>
						<div className="truncate text-xs text-muted-foreground">{hint}</div>
					</div>
					<Button onClick={() => setPluginPicking(picks ? "pause" : "pick")} size="sm" type="button" variant="ghost">{picks ? t("plugins.pick.pause") : t("plugins.pick.start")}</Button>
					<Button onClick={() => setPluginPicking("off")} size="sm" type="button" variant="secondary">{t("plugins.pick.done")}</Button>
				</div>
			</div>
		</>
	);
}
