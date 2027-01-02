import { useMutation, useQueryClient } from "@tanstack/react-query";
import { InspectorSection } from "@aoagents/product-ui";
import { useTranslation } from "react-i18next";
import { Box, ExternalLink, Loader2, Play, Square } from "@/components/app-icons";
import { type DockerApps, dockerApi, openAppInBrowser, useDockerApps, useRefreshDocker } from "../hooks/useDocker";
import { workspaceQueryKeyForHost } from "../hooks/useWorkspaceQuery";
import { cn } from "../lib/utils";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSession } from "../types/workspace";
import { Button } from "./ui/button";

export function DockerLabel({ session }: { session: Pick<WorkspaceSession, "runsInDocker" | "docker"> }) {
	const { t } = useTranslation();
	if (!session.runsInDocker) return null;
	const state = session.docker ? t(`docker.wait.${session.docker.reason}`) : t("docker.worker.running");
	return (
		<span
			className="inline-flex shrink-0 items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-caption font-medium text-muted-foreground"
			data-docker-label={session.docker?.state ?? "running"}
			title={state}
		>
			<Box aria-hidden="true" className="size-icon-xs shrink-0" />
			{t("settings.docker")}
		</span>
	);
}

export function DockerNotice({ session }: { session?: WorkspaceSession }) {
	const { t } = useTranslation();
	const openProjectSettings = useUiStore((state) => state.openProjectSettings);
	const openGlobalSettings = useUiStore((state) => state.openGlobalSettings);
	const showToast = useUiStore((state) => state.showGlobalToast);
	const queryClient = useQueryClient();
	const toWorktree = useMutation({
		mutationFn: (id: string) => dockerApi(session?.hostId).useWorktree(id),
		onSettled: () => queryClient.invalidateQueries({ queryKey: workspaceQueryKeyForHost(session?.hostId) }),
		onError: (error) => showToast(error.message, undefined, "error"),
	});
	const docker = session?.docker;
	if (!session || !docker) return null;
	const { reason } = docker;
	const onHost = session.hostId ? { hostId: session.hostId } : {};
	return (
		<div role="status" className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-2 text-xs text-muted-foreground" data-docker-wait={reason}>
			<Box aria-hidden="true" className="size-icon-sm shrink-0" />
			<span className="min-w-0">
				<span className="font-medium text-foreground">{t(`docker.wait.${reason}`)}</span>{" "}
				{t(`docker.wait.${reason}Hint`)}
			</span>
			{docker.state === "waiting" && session.workspacePublished === false ? (
				<Button loading={toWorktree.isPending} onClick={() => toWorktree.mutate(session.id)} size="sm" type="button" variant="ghost">{t("docker.useWorktree")}</Button>
			) : null}
			{reason === "setup" || reason === "memory" ? <Button onClick={() => openProjectSettings(session.workspaceId, { section: "docker", ...onHost })} size="sm" type="button" variant="secondary">{t(reason === "setup" ? "docker.wait.openSetup" : "docker.wait.openLimits")}</Button> : null}
			{reason === "disk" || reason === "docker" ? <Button onClick={() => openGlobalSettings("docker", onHost)} size="sm" type="button" variant="secondary">{t(reason === "disk" ? "docker.wait.cleanUp" : "docker.openSettings")}</Button> : null}
		</div>
	);
}

const appTones: Record<NonNullable<DockerApps["apps"]>[number]["state"], string> = {
	ready: "text-success", starting: "text-muted-foreground", stopped: "text-muted-foreground", failed: "text-error",
};

export function DockerAppsPanel({ session, className }: { session: WorkspaceSession; className?: string }) {
	const { t } = useTranslation();
	const refresh = useRefreshDocker();
	const query = useDockerApps(session.id, !session.isTerminated && !session.docker, session.hostId);
	const change = useMutation({ mutationFn: (start: boolean) => (start ? dockerApi(session.hostId).startApps(session.id) : dockerApi(session.hostId).stopApps(session.id)), onSettled: refresh });
	const status = query.data;
	const apps = status?.apps ?? [];
	const starting = change.isPending && change.variables || status?.state === "starting";
	const on = status?.state === "ready" || apps.some((app) => app.state === "ready");
	const problem = change.error?.message ?? status?.error;
	return (
		<div className={cn("flex min-w-0 flex-col gap-1 text-sm", className)} data-docker-apps={status?.state ?? "unknown"}>
			<div className="flex min-h-7 min-w-0 items-center justify-between gap-2">
				<span className="min-w-0 truncate text-muted-foreground">
					{session.docker ? t(`docker.wait.${session.docker.reason}`) : t("docker.worker.running")}
				</span>
				{session.docker || session.isTerminated ? null : starting ? (
					<Loader2 aria-label={t("docker.app.starting")} className="size-icon-sm shrink-0 animate-spin text-muted-foreground" />
				) : (
					<Button loading={change.isPending} onClick={() => change.mutate(!on)} size="xs" type="button" variant="secondary">
						{on ? <Square aria-hidden="true" /> : <Play aria-hidden="true" />}{t(on ? "docker.app.stop" : "docker.app.start")}
					</Button>
				)}
			</div>
			{starting && status?.step ? <p className="truncate text-xs text-muted-foreground" role="status">{status.step}</p> : null}
			{session.docker ? null : apps.map((app) => (
				<div className="flex min-w-0 items-center justify-between gap-2 text-xs" key={app.name}>
					<span className="min-w-0 truncate text-foreground">{app.name}</span>
					{app.url && app.state === "ready" ? (
						<Button className="min-w-0" onClick={() => void openAppInBrowser(app.url!, apps.flatMap((other) => (other.url ? [Number(new URL(other.url).port)] : [])), session.hostId).catch(() => undefined)} size="xs" title={app.url} type="button" variant="link">
							<span className="truncate">{app.url.replace(/^https?:\/\/|\/$/g, "")}</span><ExternalLink aria-hidden="true" />
						</Button>
					) : <span className={appTones[app.state]}>{t(`docker.app.${app.state}`)}</span>}
				</div>
			))}
			{problem ? <p className="text-xs text-error break-words" role="alert">{problem}</p> : null}
		</div>
	);
}

export function DockerInspectorSection({ session }: { session: WorkspaceSession }) {
	const { t } = useTranslation();
	return <InspectorSection surface={false} title={t("settings.docker")}><DockerAppsPanel session={session} /></InspectorSection>;
}
