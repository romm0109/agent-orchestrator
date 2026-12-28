import { useLayoutEffect, useRef, type RefObject } from "react";

type CardPlace = { column: string; height: number; left: number; top: number; width: number };
type BoardSnapshot = { cards: Map<string, CardPlace>; counts: Map<string, number>; width: number };

const DEAL_STEP_MS = 35;
const DEAL_MAX_STEPS = 9;
const CONFETTI_COLORS = [
	"var(--primary)",
	"var(--color-status-working)",
	"var(--color-status-in-review)",
	"var(--color-status-ready)",
	"var(--color-status-needs-you)",
];
const CONFETTI_PIECES = 22;

/**
 * Moves board cards to where the daemon now says they belong: a card that
 * changes lane flies there, its neighbours slide to make room, and one that
 * reaches Ready gets a burst of confetti. It only draws a change that already
 * happened; nothing waits for it.
 */
export function useBoardMotion(gridRef: RefObject<HTMLElement | null>): void {
	const previousRef = useRef<BoardSnapshot | null>(null);
	useLayoutEffect(() => {
		const grid = gridRef.current;
		if (!grid || typeof grid.animate !== "function") return;
		const previous = previousRef.current;
		const elements = new Map<string, HTMLElement>();
		const next = readBoard(grid, elements);
		previousRef.current = next;
		if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
		if (previous && previous.width !== next.width) return;

		const timing = readTiming(grid);
		let dealt = 0;
		for (const [id, place] of next.cards) {
			const card = elements.get(id)!;
			const before = previous?.cards.get(id);
			if (!before) {
				dealCard(card, Math.min(dealt++, DEAL_MAX_STEPS) * DEAL_STEP_MS, timing);
			} else if (before.column !== place.column) {
				flyCard(grid, card, before, place, timing);
			} else if (before.top !== place.top) {
				card.animate([{ translate: `0 ${before.top - place.top}px` }, { translate: "0 0" }], timing);
			}
		}
		if (!previous) return;
		for (const [column, count] of next.counts) {
			if (previous.counts.get(column) === count) continue;
			laneOf(grid, column)
				?.querySelector("[data-board-count]")
				?.animate([{ scale: count > (previous.counts.get(column) ?? 0) ? 1.6 : 0.7 }, { scale: 1 }], timing);
		}
	});
}

function readTiming(grid: HTMLElement): { duration: number; easing: string } {
	const styles = getComputedStyle(grid);
	return {
		duration: Number.parseFloat(styles.getPropertyValue("--duration-spring")) || 420,
		easing: styles.getPropertyValue("--ease-spring").trim() || "ease-out",
	};
}

function laneOf(grid: HTMLElement, column: string): HTMLElement | null {
	return grid.querySelector<HTMLElement>(`[data-testid="board-column"][data-column="${column}"]`);
}

function readBoard(grid: HTMLElement, elements: Map<string, HTMLElement>): BoardSnapshot {
	const cards = new Map<string, CardPlace>();
	const counts = new Map<string, number>();
	for (const lane of grid.querySelectorAll<HTMLElement>("[data-testid=\"board-column\"]")) {
		const column = lane.dataset.column ?? "";
		const laneCards = lane.querySelectorAll<HTMLElement>("[data-board-card-id]");
		counts.set(column, laneCards.length);
		for (const card of laneCards) {
			const id = card.dataset.boardCardId!;
			elements.set(id, card);
			cards.set(id, { column, height: card.offsetHeight, width: card.offsetWidth, ...offsetWithin(card, grid) });
		}
	}
	return { cards, counts, width: grid.clientWidth };
}

/** Layout position, which a running animation does not change (getBoundingClientRect would include it). */
function offsetWithin(element: HTMLElement, root: HTMLElement): { left: number; top: number } {
	let left = 0;
	let top = 0;
	for (let node: HTMLElement | null = element; node && node !== root; node = node.offsetParent as HTMLElement | null) {
		left += node.offsetLeft;
		top += node.offsetTop;
	}
	return { left, top };
}

function dealCard(card: HTMLElement, delay: number, timing: { duration: number; easing: string }) {
	card.animate([{ opacity: 0 }, { opacity: 1 }], { delay, duration: timing.duration / 2, fill: "backwards" });
	card.animate([{ scale: 0.92, translate: "0 18px" }, { scale: 1, translate: "0 0" }], { ...timing, delay, fill: "backwards" });
}

/** Lanes clip their cards, so a copy crosses the board above them while the real card waits unseen. */
function flyCard(grid: HTMLElement, card: HTMLElement, from: CardPlace, to: CardPlace, timing: { duration: number; easing: string }) {
	const duration = timing.duration * 1.3;
	const top = to.top - (card.closest<HTMLElement>("[data-board-lane-body]")?.scrollTop ?? 0);
	const copy = card.cloneNode(true) as HTMLElement;
	for (const node of [copy, ...copy.querySelectorAll<HTMLElement>("*")]) {
		for (const name of ["id", "data-testid", "data-session-id", "data-board-card-id", "data-telemetry-id"]) node.removeAttribute(name);
	}
	copy.setAttribute("aria-hidden", "true");
	copy.inert = true;
	Object.assign(copy.style, {
		height: `${to.height}px`,
		left: `${to.left}px`,
		pointerEvents: "none",
		position: "absolute",
		top: `${top}px`,
		width: `${to.width}px`,
		zIndex: "10",
	});
	grid.append(copy);
	card.animate([{ opacity: 0 }, { opacity: 0 }], { duration });
	copy.animate([{ translate: `${from.left - to.left}px ${from.top - top}px` }, { translate: "0 0" }], { duration, easing: timing.easing });
	const lean = Math.sign(to.left - from.left) * 3;
	const flight = copy.animate(
		[{ rotate: "0deg", scale: 1 }, { offset: 0.35, rotate: `${lean}deg`, scale: 1.05 }, { rotate: "0deg", scale: 1 }],
		{ duration, easing: "ease-in-out" },
	);
	const land = () => {
		copy.remove();
		if (!card.isConnected) return;
		const lane = laneOf(grid, to.column);
		lane?.querySelector("[data-testid=\"board-column-swatch\"]")?.animate([{ scale: 2.4 }, { scale: 1 }], timing);
		if (to.column === "ready") throwConfetti(grid, to.left + to.width / 2, top + to.height / 2);
	};
	flight.onfinish = land;
	flight.oncancel = () => copy.remove();
}

function throwConfetti(grid: HTMLElement, x: number, y: number) {
	for (let index = 0; index < CONFETTI_PIECES; index += 1) {
		const piece = document.createElement("span");
		const size = 5 + (index % 3) * 2;
		piece.setAttribute("aria-hidden", "true");
		Object.assign(piece.style, {
			backgroundColor: CONFETTI_COLORS[index % CONFETTI_COLORS.length],
			borderRadius: index % 2 ? "50%" : "1px",
			height: `${size}px`,
			left: `${x}px`,
			pointerEvents: "none",
			position: "absolute",
			top: `${y}px`,
			width: `${size}px`,
			zIndex: "11",
		});
		grid.append(piece);
		const angle = (index / CONFETTI_PIECES) * Math.PI * 2;
		const reach = 70 + Math.random() * 70;
		const dx = Math.cos(angle) * reach * 1.2;
		const dy = Math.sin(angle) * reach - 30;
		const turn = (Math.random() - 0.5) * 720;
		const burst = piece.animate(
			[
				{ opacity: 1, transform: "translate(-50%, -50%) scale(0.4)" },
				{ offset: 0.4, opacity: 1, transform: `translate(${dx * 0.85}px, ${dy}px) rotate(${turn * 0.5}deg) scale(1)` },
				{ opacity: 0, transform: `translate(${dx}px, ${dy + 70}px) rotate(${turn}deg) scale(0.8)` },
			],
			{ duration: 900, easing: "cubic-bezier(0.23, 1, 0.32, 1)" },
		);
		burst.onfinish = () => piece.remove();
		burst.oncancel = () => piece.remove();
	}
}
