import { useTranslation } from "react-i18next";
import { Check, CircleAlert, Loader2, MousePointer2 } from "@/components/app-icons";
import { useWorkspaceSession } from "../../hooks/useWorkspaceQuery";
import { sessionUiKey } from "../../lib/hosts";
import { useWorkerPageRequests } from "../../stores/page-request-store";
import type { PageRequestDetail } from "../../types/conversation";
import { PAGE_CHIP, YourAction } from "./AutomationMessage";
import { useChatRemoteSession, useChatSessionId } from "./chat-image-source";
import { SessionLabelLink, useChatLinkWorkspaces } from "./ChatMarkdown";

/** What the user marked on workers' pages and sent them, and how far each worker is. */
export function PageRequestRow({ request, createdAt }: { request: PageRequestDetail; createdAt: string }) {
	const { t } = useTranslation();
	const chat = useChatSessionId();
	const workspace = useChatLinkWorkspaces().find((each) => each.sessions.some((session) => session.id === chat));
	const count = request.workers.length;
	return (
		<div className="flex min-w-0 flex-col gap-2" data-testid="page-request">
			<YourAction createdAt={createdAt}>
				<div className="flex min-w-0 flex-col gap-3">
					{request.workers.map((worker) => (
						<div className="min-w-0" key={worker.sessionId}>
							<span className={PAGE_CHIP}>
								<MousePointer2 aria-hidden="true" className="size-icon-xs shrink-0" />
								<span className="truncate">{worker.name}</span>
							</span>
							<ol className="mt-1.5 flex flex-col gap-1">
								{worker.changes.map((change) => (
									<li className="flex min-w-0 items-baseline gap-2" key={change.number}>
										<span className="shrink-0 text-xs text-muted-foreground tabular-nums">{change.number}</span>
										<span className="min-w-0">
											<span className="block whitespace-pre-wrap">{change.comment}</span>
											<span className="line-clamp-1 text-xs text-muted-foreground">{change.text ? `${change.kind} · ${change.text}` : change.kind}</span>
										</span>
									</li>
								))}
							</ol>
						</div>
					))}
				</div>
			</YourAction>
			<p className="self-end text-xs text-muted-foreground">
				{workspace?.identity ? t("shown.sentStraight", { count, name: workspace.identity.name }) : t("shown.sent", { count })}
			</p>
			{request.workers.map((worker) => (
				<WorkerProgress key={worker.sessionId} name={worker.name} projectId={workspace?.id} requestId={request.id} sessionId={worker.sessionId} things={worker.changes.length} />
			))}
		</div>
	);
}

function WorkerProgress({ name, projectId, requestId, sessionId, things }: { name: string; projectId?: string; requestId: string; sessionId: string; things: number }) {
	const { t } = useTranslation();
	const hostId = useChatRemoteSession()?.hostId;
	const { data: worker } = useWorkspaceSession(sessionId, hostId);
	const phase = useWorkerPageRequests(sessionUiKey(sessionId, hostId), worker).find((request) => request.requestId === requestId)?.phase;
	if (!phase) return null;
	return (
		<div className="flex max-w-full items-center gap-2 self-start rounded-lg bg-muted px-3 py-1.5 text-sm" role="status">
			{projectId ? (
				<SessionLabelLink className="min-w-0 truncate text-foreground hover:underline" href={`ao://sessions/${encodeURIComponent(projectId)}/${encodeURIComponent(sessionId)}`}>{name}</SessionLabelLink>
			) : <span className="min-w-0 truncate">{name}</span>}
			<span className="shrink-0 text-xs text-muted-foreground">{phase === "working" ? t("shown.changing", { count: things }) : t(phase === "done" ? "shown.changed" : "shown.phase.attention")}</span>
			{phase === "working" ? <Loader2 aria-hidden="true" className="size-icon-sm shrink-0 animate-spin text-working" />
				: phase === "done" ? <Check aria-hidden="true" className="size-icon-sm shrink-0 text-success" />
				: <CircleAlert aria-hidden="true" className="size-icon-sm shrink-0 text-warning" />}
		</div>
	);
}
