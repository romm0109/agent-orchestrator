import { useTranslation } from "react-i18next";
import { useRetryPluginWorkflow } from "../../hooks/usePluginWorkflows";
import type { NotificationDTO } from "../../lib/notifications";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";

/** Retries the plugin workflow a failure notification is about. */
export function PluginNotificationRetry({ className, notification }: { className?: string; notification: NotificationDTO }) {
	const { t } = useTranslation();
	const retry = useRetryPluginWorkflow(notification.target.sessionId || notification.sessionId);
	const workflowId = notification.target.pluginWorkflowId;
	if (notification.type !== "plugin_failed" || !workflowId || retry.isSuccess) return null;
	return (
		<div className={cn("flex flex-col items-start gap-1", className)}>
			<Button
				loading={retry.isPending}
				onClick={(event) => {
					event.stopPropagation();
					retry.mutate(workflowId);
				}}
				onKeyDown={(event) => event.stopPropagation()}
				size="sm"
				title=""
				type="button"
				variant="secondary"
			>
				{t("notify.retry")}
			</Button>
			{retry.error ? <p className="m-0 text-xs text-error" role="alert">{retry.error.message}</p> : null}
		</div>
	);
}
