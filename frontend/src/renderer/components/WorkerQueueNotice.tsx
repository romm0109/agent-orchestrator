import { useTranslation } from "react-i18next";
import { Clock } from "@/components/app-icons";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSession } from "../types/workspace";
import { Button } from "./ui/button";

export function WorkerQueueNotice({ session }: { session?: WorkspaceSession }) {
	const { t } = useTranslation();
	const openProjectSettings = useUiStore((state) => state.openProjectSettings);
	const queue = session?.workerQueue;
	if (!session || !queue || session.docker) return null;
	return (
		<div role="status" className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-2 text-xs text-muted-foreground" data-worker-queue={queue.kind}>
			<Clock aria-hidden="true" className="size-icon-sm shrink-0" />
			<span className="min-w-0 flex-1">
				<span className="font-medium text-foreground">{t("workerQueue.position", { position: queue.position })}</span>{" "}
				{t(queue.kind === "start" ? "workerQueue.start" : "workerQueue.message")}
			</span>
			{session.hostId ? null : (
				<Button type="button" variant="ghost" size="sm" onClick={() => openProjectSettings(session.workspaceId, { section: "reviewers" })}>{t("workerQueue.change")}</Button>
			)}
		</div>
	);
}
