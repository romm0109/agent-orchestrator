import { cn } from "../../lib/utils";

const WIDTH = { page: 120, panel: 88, startup: 132 } as const;

export function EmptyDrawing({ size = "page", live = false, className }: { size?: keyof typeof WIDTH; /** Keeps the crew bobbing while something loads. */ live?: boolean; className?: string }) {
	return (
		<svg
			aria-hidden="true"
			className={cn("empty-drawing", live && "empty-drawing-live", className)}
			data-empty-drawing=""
			focusable="false"
			height={Math.round(WIDTH[size] * 0.7)}
			viewBox="0 0 120 84"
			width={WIDTH[size]}
			xmlns="http://www.w3.org/2000/svg"
		>
			<path className="empty-drawing-a" pathLength={1} d="M22 16C22 48 60 38 60 64" />
			<path className="empty-drawing-c" pathLength={1} d="M98 16C98 48 60 38 60 64" />
			<path className="empty-drawing-b" pathLength={1} d="M60 16V64" />
			<circle className="empty-drawing-a" cx="22" cy="14" r="9" />
			<circle className="empty-drawing-b" cx="60" cy="14" r="9" />
			<circle className="empty-drawing-c" cx="98" cy="14" r="9" />
			<circle className="empty-drawing-end" cx="60" cy="68" r="11" />
		</svg>
	);
}
