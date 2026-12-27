import { type KeyboardEvent, type PointerEvent, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronUp } from "@/components/app-icons";
import { type PlacedPart, usePluginParts } from "../../lib/plugin-ui";
import { Button } from "../ui/button";
import { pluginIcon } from "./plugin-icons";
import { PluginPartMenu, PluginPartView } from "./PluginPlace";

type Spot = { right: number; bottom: number; collapsed?: boolean };

const EDGE = 16;
const STEP = 16;
const EVERYWHERE = {};

export function PluginFloating() {
	return usePluginParts("floating").map((placed, index) => <FloatingBox index={index} key={`${placed.plugin.id}/${placed.part.id}`} placed={placed} />);
}

function readSpot(key: string, index: number): Spot {
	try {
		const saved = JSON.parse(localStorage.getItem(key) ?? "null") as Spot | null;
		if (saved && Number.isFinite(saved.right) && Number.isFinite(saved.bottom)) return saved;
	} catch {
		localStorage.removeItem(key);
	}
	return { right: EDGE + index * STEP * 2, bottom: EDGE + index * STEP * 2 };
}

function FloatingBox({ placed: { plugin, part }, index }: { placed: PlacedPart; index: number }) {
	const { t } = useTranslation();
	const key = `ao.plugin-box.${plugin.id}/${part.id}`;
	const box = useRef<HTMLDivElement>(null);
	const [spot, setSpot] = useState(() => readSpot(key, index));
	const drag = useRef<{ x: number; y: number; from: Spot } | null>(null);
	const place = useCallback(() => {
		const element = box.current;
		if (!element) return;
		element.style.right = `${Math.max(0, Math.min(spot.right, window.innerWidth - element.offsetWidth))}px`;
		element.style.bottom = `${Math.max(0, Math.min(spot.bottom, window.innerHeight - element.offsetHeight))}px`;
	}, [spot]);
	useLayoutEffect(place, [place]);
	useEffect(() => {
		const sizes = new ResizeObserver(place);
		if (box.current) sizes.observe(box.current);
		window.addEventListener("resize", place);
		return () => {
			sizes.disconnect();
			window.removeEventListener("resize", place);
		};
	}, [place]);
	const save = (next: Spot) => {
		setSpot(next);
		localStorage.setItem(key, JSON.stringify(next));
	};
	const now = (): Spot => ({ ...spot, right: parseFloat(box.current?.style.right ?? "") || 0, bottom: parseFloat(box.current?.style.bottom ?? "") || 0 });
	const onPointerDown = (event: PointerEvent<HTMLDivElement>) => {
		if (event.button !== 0) return;
		event.currentTarget.setPointerCapture(event.pointerId);
		drag.current = { x: event.clientX, y: event.clientY, from: now() };
	};
	const onPointerMove = (event: PointerEvent<HTMLDivElement>) => {
		if (!drag.current) return;
		const { x, y, from } = drag.current;
		setSpot({ ...from, right: from.right + x - event.clientX, bottom: from.bottom + y - event.clientY });
	};
	const onPointerEnd = () => {
		if (!drag.current) return;
		drag.current = null;
		save(now());
	};
	const onKeyDown = (event: KeyboardEvent) => {
		const move = { ArrowLeft: [STEP, 0], ArrowRight: [-STEP, 0], ArrowUp: [0, STEP], ArrowDown: [0, -STEP] }[event.key];
		if (!move) return;
		event.preventDefault();
		const from = now();
		save({ ...from, right: Math.max(0, from.right + move[0]!), bottom: Math.max(0, from.bottom + move[1]!) });
	};
	const Icon = pluginIcon(part.icon);
	const title = part.title ?? plugin.name;
	return (
		<PluginPartMenu name={plugin.name} plugin={plugin.id}>
			<section aria-label={title} className="dialog-overlay-no-drag fixed z-chrome flex max-h-96 w-72 max-w-full flex-col rounded-lg border border-border bg-popover text-foreground shadow-lg" data-plugin={plugin.id} data-plugin-box="" ref={box}>
				<div className="flex h-8 shrink-0 items-center gap-1 pr-1">
					<div
						aria-label={t("plugins.floating.move", { name: title })}
						className="flex h-full min-w-0 flex-1 touch-none items-center gap-2 rounded-lg pl-3 text-control font-medium outline-none select-none focus-visible:ring-2 focus-visible:ring-ring"
						onKeyDown={onKeyDown}
						onLostPointerCapture={onPointerEnd}
						onPointerDown={onPointerDown}
						onPointerMove={onPointerMove}
						onPointerUp={onPointerEnd}
						role="group"
						tabIndex={0}
					>
						<Icon aria-hidden="true" className="size-icon-sm shrink-0 text-muted-foreground" />
						<span className="truncate">{title}</span>
					</div>
					<Button aria-expanded={!spot.collapsed} aria-label={spot.collapsed ? t("plugins.floating.expand", { name: title }) : t("plugins.floating.collapse", { name: title })} onClick={() => save({ ...now(), collapsed: !spot.collapsed })} size="icon-xs" type="button" variant="quiet">
						{spot.collapsed ? <ChevronUp aria-hidden="true" /> : <ChevronDown aria-hidden="true" />}
					</Button>
				</div>
				{spot.collapsed ? null : <div className="min-h-0 overflow-y-auto px-3 pb-3"><PluginPartView context={EVERYWHERE} density="inline" name={plugin.name} part={part.id} plugin={plugin.id} /></div>}
			</section>
		</PluginPartMenu>
	);
}
