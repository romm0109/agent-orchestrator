import { useTranslation } from "react-i18next";
import { Folder } from "@/components/app-icons";
import { useCachedWorkspaces } from "../hooks/useWorkspaceQuery";
import { cn } from "../lib/utils";
import type { WorkspaceSession, WorkspaceSummary } from "../types/workspace";

type ClonePlace = { path: string; branch?: string; others: string[] };
type ClonePlaces = ReadonlyMap<string, ClonePlace[]>;

const placesByList = new WeakMap<WorkspaceSummary[], ClonePlaces>();

/** Each live worker that left its own copy, with the other live workers in the same folder. */
function clonePlaces(workspaces: WorkspaceSummary[]): ClonePlaces {
	const cached = placesByList.get(workspaces);
	if (cached) return cached;
	const live = workspaces.flatMap((workspace) => workspace.sessions).filter((session) => session.localClones?.length && !session.isTerminated);
	const places = new Map(live.map((session) => [
		session.id,
		session.localClones!.map(({ path, branch }) => ({
			path,
			branch,
			others: live.filter((other) => other.id !== session.id && other.localClones!.some((clone) => clone.path === path)).map((other) => other.title),
		})),
	]));
	placesByList.set(workspaces, places);
	return places;
}

type CloneSession = Pick<WorkspaceSession, "id" | "hostId" | "localClones">;

function useClonePlaces(session: CloneSession): ClonePlace[] | undefined {
	return useCachedWorkspaces(session.hostId, (workspaces) => clonePlaces(workspaces).get(session.id) ?? null) ?? undefined;
}

function CloneIcon({ shared, className }: { shared: boolean; className?: string }) {
	return <Folder aria-hidden="true" className={cn("size-icon-sm shrink-0", shared ? "fill-current text-status-in-review" : "text-foreground", className)} />;
}

/** A folder for a worker in the user's own clone: filled when another worker is there too. Workers in their own copy get none. */
export function LocalCloneMark({ session, className }: { session: CloneSession; className?: string }) {
	return session.localClones?.length ? <CloneMark className={className} session={session} /> : null;
}

function CloneMark({ session, className }: { session: CloneSession; className?: string }) {
	const { t } = useTranslation();
	const places = useClonePlaces(session);
	if (!places) return null;
	const shared = places.some((place) => place.others.length > 0);
	return (
		<span className={cn("inline-flex shrink-0", className)} data-local-clone={shared ? "shared" : "alone"}>
			<CloneIcon shared={shared} />
			<span className="sr-only">{t("localClone.title")}</span>
		</span>
	);
}

export function LocalCloneDetails({ session, className }: { session: CloneSession; className?: string }) {
	return session.localClones?.length ? <CloneDetails className={className} session={session} /> : null;
}

function CloneDetails({ session, className }: { session: CloneSession; className?: string }) {
	const { t } = useTranslation();
	const places = useClonePlaces(session);
	if (!places) return null;
	return (
		<div className={cn("flex min-w-0 flex-col gap-2 pt-1.5 text-xs", className)} data-testid="local-clone-details">
			{places.map((place) => (
				<div className="flex min-w-0 gap-2" key={place.path}>
					<CloneIcon className="mt-px" shared={place.others.length > 0} />
					<div className="min-w-0 text-muted-foreground">
						<div className="text-foreground">{t("localClone.title")}</div>
						<div className="break-words">{place.path}</div>
						{place.branch ? <div className="break-words">{t("localClone.branch", { branch: place.branch })}</div> : null}
						{place.others.length > 0 ? <div className="mt-0.5 text-status-in-review">{t("localClone.others", { names: place.others.join(", ") })}</div> : null}
					</div>
				</div>
			))}
		</div>
	);
}
