import { useTranslation } from "react-i18next";
import { Check, MousePointer2 } from "@/components/app-icons";
import type { PageRequestDetail } from "../../types/conversation";
import { PAGE_CHIP, YourAction } from "./AutomationMessage";
import { useChatSessionId } from "./chat-image-source";
import { SessionLabelLink, useChatLinkWorkspaces } from "./ChatMarkdown";

/** What the user marked on workers' pages. A check means that the worker has received the note. */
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
								{workspace ? (
									<SessionLabelLink className="truncate hover:underline" href={`ao://sessions/${encodeURIComponent(workspace.id)}/${encodeURIComponent(worker.sessionId)}`}>{worker.name}</SessionLabelLink>
								) : <span className="truncate">{worker.name}</span>}
							</span>
							<ol className="mt-1.5 flex flex-col gap-1">
								{worker.changes.map((change) => (
									<li className="flex min-w-0 items-baseline gap-2" key={change.number}>
										<span className="shrink-0 text-xs text-muted-foreground tabular-nums">{change.number}</span>
										<span className="min-w-0 flex-1">
											<span className="block whitespace-pre-wrap">{change.comment}</span>
											<span className="line-clamp-1 text-xs text-muted-foreground">{change.text ? `${change.kind} · ${change.text}` : change.kind}</span>
										</span>
										<Check aria-label={t("shown.sentTo", { name: worker.name })} className="size-icon-sm shrink-0 self-center text-success" role="img" />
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
		</div>
	);
}
