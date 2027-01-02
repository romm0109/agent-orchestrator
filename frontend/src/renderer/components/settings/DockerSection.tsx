import { useMutation } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Box, ExternalLink, Loader2, RefreshCw, X } from "@/components/app-icons";
import { AoError } from "../../../../../packages/shared/telemetry/ao-error";
import type { components } from "../../../api/schema";
import { type DockerAgent, type DockerRemovable, dockerApi, dockerSize, useDockerAgents, useDockerStatus, useRefreshDocker } from "../../hooks/useDocker";
import type { TerminalSessionState } from "../../hooks/useTerminalSession";
import { agentLabel } from "../../lib/agent-options";
import { aoBridge } from "../../lib/bridge";
import { baseUrlForHost } from "../../lib/host-clients";
import { createTerminalMux, muxUrlFromApiBase } from "../../lib/terminal-mux";
import { useShellMaybe } from "../../lib/shell-context";
import { useResolvedTheme, useUiStore } from "../../stores/ui-store";
import { AgentAvatar } from "../AgentAvatar";
import { ConfirmDialog } from "../ConfirmDialog";
import { TerminalPane } from "../TerminalPane";
import { Button } from "../ui/button";
import { closeAuthTerminal } from "./harness/HarnessAuthTerminalPanel";
import { SettingsRow } from "./SettingsRow";
import { SettingsSection } from "./SettingsSection";

type SignIn = { agent: DockerAgent["agent"]; terminal: components["schemas"]["ShellTerminalResponse"] };

export function DockerSection({ titleHidden, hostId }: { titleHidden?: boolean; hostId?: string }) {
	const { t } = useTranslation();
	const status = useDockerStatus(hostId);
	const running = status.data?.running === true;
	return (
		<>
			<SettingsSection title={t("settings.docker")} titleHidden={titleHidden} sectionId="docker" description={t("docker.description")} grouped>
				<DockerState query={status} />
			</SettingsSection>
			{running ? <DockerAgents hostId={hostId} /> : null}
			{running ? <DockerCleanUp hostId={hostId} removable={status.data?.removable ?? []} /> : null}
		</>
	);
}

function DockerState({ query }: { query: ReturnType<typeof useDockerStatus> }) {
	const { t } = useTranslation();
	const status = query.data;
	if (!status) {
		return query.error
			? <div className="settings-row-bar text-caption text-error" role="alert">{query.error.message}</div>
			: <div className="settings-row-bar text-caption text-settings-muted"><span className="flex items-center gap-2"><Loader2 aria-hidden="true" className="size-icon-xs animate-spin" />{t("common.loading")}</span></div>;
	}
	const checkAgain = <Button loading={query.isFetching} onClick={() => void query.refetch()} size="sm" type="button" variant="secondary">{t("docker.checkAgain")}</Button>;
	if (!status.installed) {
		return (
			<SettingsRow icon={Box} label={t("docker.notInstalled")} description={t("docker.notInstalledHint")}>
				<div className="flex items-center gap-2">
					{checkAgain}
					{status.installUrl ? <Button onClick={() => void aoBridge.app.openExternal(status.installUrl!)} size="sm" type="button" variant="primary"><ExternalLink aria-hidden="true" />{t("docker.install")}</Button> : null}
				</div>
			</SettingsRow>
		);
	}
	if (!status.running) return <SettingsRow icon={Box} label={t("docker.notRunning")} description={t("docker.notRunningHint")}>{checkAgain}</SettingsRow>;
	const active = status.containers.filter((container) => container.state === "running").length;
	return (
		<>
			<SettingsRow icon={Box} label={t("docker.running")} description={status.containers.length === 0 ? undefined : t("docker.containers", { total: status.containers.length, running: active })} />
			{status.memoryBytes ? (
				<SettingsRow label={t("docker.memory")} description={t("docker.memoryHint")}>
					<span className="text-sm text-settings-muted">{t("docker.memoryUse", { used: dockerSize(status.usedMemoryBytes ?? 0), total: dockerSize(status.memoryBytes) })}</span>
				</SettingsRow>
			) : null}
			{status.freeBytes ? (
				<SettingsRow label={t("docker.disk")} description={status.diskLow ? <span className="text-warning">{t("docker.diskLow")}</span> : undefined}>
					<span className="text-sm text-settings-muted">{dockerSize(status.freeBytes)}</span>
				</SettingsRow>
			) : null}
		</>
	);
}

const stateTones: Record<DockerAgent["state"], string> = {
	ready: "text-success", unconfirmed: "text-settings-muted", needs_sign_in: "text-warning", failed: "text-error", not_possible: "text-settings-muted",
};

function DockerAgents({ hostId }: { hostId?: string }) {
	const { t } = useTranslation();
	const refresh = useRefreshDocker();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const [signIn, setSignIn] = useState<SignIn | null>(null);
	const query = useDockerAgents({ hostId, watch: true });
	const report = query.data;
	const agents = report?.agents ?? [];
	const pending = new Set(report?.pending ?? []);
	const starting = [...pending].filter((agent) => !agents.some((known) => known.agent === agent));
	const onError = (error: Error) => showToast(error.message, undefined, "error");
	const sync = useMutation({ mutationFn: (agents?: DockerAgent["agent"][]) => dockerApi(hostId).sync(agents), onSettled: refresh, onError });
	const openSignIn = useMutation({
		mutationFn: async (agent: DockerAgent["agent"]) => ({ agent, terminal: await dockerApi(hostId).signIn(agent) }),
		onSuccess: setSignIn,
		onError,
	});
	const openTerminal = useRef<string | undefined>(undefined);
	openTerminal.current = signIn?.terminal.handleId;
	useEffect(() => () => {
		if (openTerminal.current) void closeAuthTerminal(openTerminal.current, hostId).catch(() => undefined);
	}, [hostId]);
	const closeSignIn = useCallback((open: SignIn) => {
		setSignIn((current) => (current === open ? null : current));
		void closeAuthTerminal(open.terminal.handleId, hostId).catch(() => undefined);
		void refresh();
	}, [hostId, refresh]);
	return (
		<SettingsSection
			title={t("docker.agents")}
			description={t("docker.agentsHint")}
			grouped
			action={(
				<Button loading={sync.isPending || report?.running === true} loadingLabel={t("docker.syncing")} onClick={() => sync.mutate(undefined)} size="sm" type="button" variant="ghost">
					<RefreshCw aria-hidden="true" />{t("docker.sync")}
				</Button>
			)}
		>
			{query.error && !report ? <div className="settings-row-bar text-caption text-error" role="alert">{query.error.message}</div> : null}
			{report?.error ? <div className="settings-row-bar text-caption text-error" role="alert">{report.error}</div> : null}
			{report && agents.length === 0 && starting.length === 0 ? <SettingsRow label={t("docker.noAgents")} description={t("docker.noAgentsHint")} /> : null}
			<div className="divide-y divide-border empty:hidden" role="list">
				{starting.map((agent) => (
					<SettingsRow key={agent} role="listitem" leading={<AgentAvatar provider={agent} className="size-7" decorative />} label={agentLabel(agent)} description={t("docker.preparing")}>
						<Loader2 aria-hidden="true" className="size-icon-sm animate-spin text-settings-muted" />
					</SettingsRow>
				))}
				{agents.map((agent) => (
					<div key={agent.agent} role="listitem">
						<SettingsRow
							leading={<AgentAvatar provider={agent.agent} className="size-7" decorative />}
							label={agentLabel(agent.agent)}
							description={(
								<>
									<span className={stateTones[agent.state]}>{t(`docker.agentState.${agent.state}`)}</span>
									{agent.version ? ` · ${agent.version}` : null}
									{agent.reason ? <span className="block">{agent.reason}</span> : null}
									{agent.hostPrograms?.length ? <span className="block">{t("docker.hostPrograms", { programs: agent.hostPrograms.join(", ") })}</span> : null}
								</>
							)}
						>
							{pending.has(agent.agent) ? (
								<Loader2 aria-label={t("docker.preparing")} className="size-icon-sm animate-spin text-settings-muted" />
							) : agent.canSignIn && (agent.state === "needs_sign_in" || agent.state === "unconfirmed") ? (
								<Button
									disabled={signIn !== null}
									loading={openSignIn.isPending && openSignIn.variables === agent.agent}
									onClick={() => openSignIn.mutate(agent.agent)}
									size="sm"
									type="button"
									variant="secondary"
								>
									{t("docker.signIn")}
								</Button>
							) : agent.state === "failed" ? (
								<Button onClick={() => sync.mutate([agent.agent])} size="sm" type="button" variant="secondary">{t("docker.tryAgain")}</Button>
							) : null}
						</SettingsRow>
						{signIn?.agent === agent.agent ? <SignInTerminal hostId={hostId} key={signIn.terminal.handleId} onClose={() => closeSignIn(signIn)} signIn={signIn} /> : null}
					</div>
				))}
			</div>
		</SettingsSection>
	);
}

function SignInTerminal({ signIn, hostId, onClose }: { signIn: SignIn; hostId?: string; onClose: () => void }) {
	const { t } = useTranslation();
	const theme = useResolvedTheme();
	const shell = useShellMaybe();
	const [state, setState] = useState<TerminalSessionState>("connecting");
	const { terminal } = signIn;
	const createMux = useCallback(() => {
		const base = hostId ? baseUrlForHost(hostId) : undefined;
		if (!base) throw new AoError("REMOTE_HOST_DISCONNECTED", "Remote host disconnected");
		return createTerminalMux(muxUrlFromApiBase(base));
	}, [hostId]);
	return (
		<div className="mx-(--settings-row-inset) mb-4 overflow-hidden rounded-md border border-border bg-terminal" data-settings-inline-edit="">
			<div className="flex min-h-10 items-center justify-between gap-3 border-b border-border px-3 py-2">
				<div className="min-w-0">
					<p className="truncate text-xs font-medium text-foreground">{t("docker.signInTitle", { agent: agentLabel(signIn.agent) })}</p>
					<p className="truncate text-caption text-settings-muted" role="status">{t(state === "exited" ? "docker.signInEnded" : "docker.signInHint")}</p>
				</div>
				<Button aria-label={t("common.close")} className="shrink-0" onClick={onClose} size="icon-sm" type="button" variant="quiet"><X aria-hidden="true" /></Button>
			</div>
			<div className="h-75 min-h-0">
				<TerminalPane
					createMux={hostId ? createMux : undefined}
					daemonReady={hostId ? true : shell ? shell.daemonStatus.state === "ready" : true}
					focusRequested={state === "attached"}
					fontSize={12}
					onTerminalStateChange={setState}
					terminalTarget={{ kind: "shell", handleId: terminal.handleId, generation: terminal.createdAt, title: terminal.title }}
					theme={theme}
				/>
			</div>
		</div>
	);
}

type CleanUp = "leftovers" | "images" | "logins";

function DockerCleanUp({ removable, hostId }: { removable: DockerRemovable[]; hostId?: string }) {
	const { t } = useTranslation();
	const refresh = useRefreshDocker();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const [confirming, setConfirming] = useState<CleanUp | null>(null);
	const clean = useMutation({
		mutationFn: (what: CleanUp) => dockerApi(hostId).clean({ images: what === "images", logins: what === "logins" }),
		onSettled: refresh,
		onSuccess: () => setConfirming(null),
		onError: (error) => showToast(error.message, undefined, "error"),
	});
	const of = (...kinds: DockerRemovable["kind"][]) => removable.filter((item) => kinds.includes(item.kind));
	const row = (what: CleanUp, items: DockerRemovable[], onClick: () => void) => {
		const count = items.reduce((total, item) => total + item.count, 0);
		const bytes = items.reduce((total, item) => total + (item.bytes ?? 0), 0);
		return (
			<SettingsRow label={t(`docker.clean.${what}`)} description={t(`docker.clean.${what}Hint`)}>
				<div className="flex items-center gap-3">
					<span className="text-sm text-settings-muted">{count === 0 ? t("docker.clean.none") : bytes > 0 ? `${count} · ${dockerSize(bytes)}` : count}</span>
					<Button disabled={count === 0 || clean.isPending} loading={clean.isPending && clean.variables === what} onClick={onClick} size="sm" type="button" variant="secondary">
						{t(`docker.clean.${what}Action`)}
					</Button>
				</div>
			</SettingsRow>
		);
	};
	return (
		<>
			<SettingsSection title={t("docker.clean.title")} description={t("docker.clean.description")} grouped>
				{row("leftovers", of("leftovers", "runtimes"), () => clean.mutate("leftovers"))}
				{row("images", of("images"), () => setConfirming("images"))}
				{row("logins", of("logins"), () => setConfirming("logins"))}
			</SettingsSection>
			<ConfirmDialog
				busy={clean.isPending}
				confirmLabel={t(confirming === "logins" ? "docker.clean.loginsAction" : "docker.clean.imagesAction")}
				description={t(confirming === "logins" ? "docker.clean.loginsConfirm" : "docker.clean.imagesConfirm")}
				destructive
				onConfirm={() => confirming && clean.mutate(confirming)}
				onOpenChange={(open) => !open && setConfirming(null)}
				open={confirming !== null}
				title={t(confirming === "logins" ? "docker.clean.loginsTitle" : "docker.clean.imagesTitle")}
			/>
		</>
	);
}
