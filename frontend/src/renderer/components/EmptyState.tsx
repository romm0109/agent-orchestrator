import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "../lib/utils";
import { EmptyDrawing } from "./illustrations/EmptyDrawing";

export function EmptyState({
	drawing,
	size = "page",
	title,
	description,
	actions,
	children,
	className,
	...props
}: {
	/** Leave out in a filtered, failed or no-agent state: those show no drawing. */
	drawing?: boolean;
	size?: "page" | "panel";
	title: ReactNode;
	description?: ReactNode;
	actions?: ReactNode;
	children?: ReactNode;
} & Omit<HTMLAttributes<HTMLDivElement>, "title">) {
	return (
		<div className={cn("flex flex-col items-center text-center", className)} {...props}>
			{drawing ? <EmptyDrawing className="mb-3" size={size} /> : null}
			<h2 className="text-heading-sm font-semibold text-foreground">{title}</h2>
			{description ? <p className="mt-1 max-w-md text-balance text-control text-muted-foreground">{description}</p> : null}
			{actions ? <div className="mt-4 flex flex-wrap items-center justify-center gap-2">{actions}</div> : null}
			{children}
		</div>
	);
}
