import { useMutation, useQuery } from "@tanstack/react-query";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { ExternalLink, Loader2, WandSparkles } from "@/components/app-icons";
import { type DockerSetup, type DockerTry, dockerApi, dockerSize, useDockerSetup, useRefreshDocker } from "../hooks/useDocker";
import { apiErrorCode, apiErrorDetails } from "../lib/api-client";
import { aoBridge } from "../lib/bridge";
import { useNavigateToSession } from "../lib/navigate-to-session";
import { cn } from "../lib/utils";
import { formatRelativeTime } from "../lib/usage-format";
import { useUiStore } from "../stores/ui-store";
import { ConfirmDialog } from "./ConfirmDialog";
import { changeConfig, readProject, useRefreshProject } from "./ProjectReviewersSettings";
import { SettingsRow } from "./settings/SettingsRow";
import { SettingsSection } from "./settings/SettingsSection";
import { Button } from "./ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "./ui/dialog";
import { Label } from "./ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./ui/select";
import { Switch } from "./ui/switch";
import { Textarea } from "./ui/textarea";

const projectQueryKey = (projectId: string, hostId?: string) => (hostId ? ["project", hostId, projectId] : ["project", projectId]);

export function ProjectDockerSettings({ projectId, hostId }: { projectId: string; hostId?: string }) {
	const { t, i18n } = useTranslation();
	const refreshDocker = useRefreshDocker();
	const setup = useDockerSetup(projectId, hostId);
	const project = useQuery({ queryKey: projectQueryKey(projectId, hostId), queryFn: () => readProject(projectId, hostId) });
	const repositories = (project.data?.workspaceRepos ?? []).map((repo) => repo.name);
	const [asking, setAsking] = useState(false);
	const [declining, setDeclining] = useState(false);
	const act = useMutation({ mutationFn: (run: () => Promise<unknown>) => run(), onSettled: refreshDocker });
	const { approved, proposed, try: tryOut } = setup.data ?? {};
	const trying = tryOut?.state === "running";
	const when = (iso: string) => formatRelativeTime(iso, new Date(), i18n.language);
	const tryRow = (digest: string, of: DockerSetup) => (
		<TryOut
			tryOut={tryOut?.digest === digest ? tryOut : undefined}
			action={<Button disabled={trying || act.isPending} onClick={() => act.mutate(() => dockerApi(hostId).tryOut(projectId, of))} size="sm" type="button" variant="secondary">{t(tryOut?.digest === digest ? "docker.tryAgain" : "docker.setup.try")}</Button>}
		/>
	);
	const ask = (
		<Button onClick={() => setAsking(true)} size="sm" type="button" variant="ghost">
			<WandSparkles aria-hidden="true" />{t(approved ? "docker.setup.askChange" : "docker.setup.askWrite")}
		</Button>
	);

	return (
		<div className="flex flex-1 flex-col gap-(--size-settings-section-gap)">
			{setup.error && !setup.data ? <p role="alert" className="px-(--settings-row-inset) text-sm text-error">{setup.error.message}</p> : null}
			{act.error ? <p role="alert" className="px-(--settings-row-inset) text-sm text-error">{act.error.message}</p> : null}
			{proposed ? (
				<SettingsSection title={t("docker.setup.proposed")} description={t("docker.setup.proposedHint", { when: when(proposed.proposedAt) })} grouped>
					<SetupFacts repositories={repositories} setup={proposed.setup} />
					{tryRow(proposed.digest, proposed.setup)}
					<div className="settings-row-bar justify-end gap-2">
						<Button disabled={act.isPending} onClick={() => setDeclining(true)} size="sm" type="button" variant="ghost">{t("docker.setup.decline")}</Button>
						<Button disabled={act.isPending} onClick={() => setAsking(true)} size="sm" type="button" variant="secondary">{t("docker.setup.askChanges")}</Button>
						<Button disabled={act.isPending || trying} onClick={() => act.mutate(() => dockerApi(hostId).approve(projectId, proposed.digest))} size="sm" type="button" variant="primary">{t("docker.setup.approve")}</Button>
					</div>
				</SettingsSection>
			) : null}
			<DockerSwitch hostId={hostId} projectId={projectId} />
			<DockerLimits hostId={hostId} projectId={projectId} suggestedWorkers={setup.data?.suggestedWorkers} />
			{setup.data ? (
				<SettingsSection
					title={t("docker.setup.approved")}
					description={approved ? t("docker.setup.approvedHint", { when: when(approved.approvedAt) }) : undefined}
					grouped
					action={proposed ? undefined : ask}
				>
					{approved ? (
						<>
							<SetupFacts repositories={repositories} setup={approved.setup} />
							{tryRow(approved.digest, approved.setup)}
						</>
					) : <SettingsRow label={t("docker.setup.none")} description={t("docker.setup.noneHint")} />}
				</SettingsSection>
			) : null}
			{asking ? <AskAgentDialog hostId={hostId} projectId={projectId} change={approved !== undefined || proposed !== undefined} onClose={() => setAsking(false)} /> : null}
			<ConfirmDialog
				busy={act.isPending}
				confirmLabel={t("docker.setup.decline")}
				description={t("docker.setup.declineConfirm")}
				destructive
				onConfirm={() => proposed && act.mutate(() => dockerApi(hostId).decline(projectId, proposed.digest), { onSettled: () => setDeclining(false) })}
				onOpenChange={setDeclining}
				open={declining && proposed !== undefined}
				title={t("docker.setup.declineTitle")}
			/>
		</div>
	);
}

type DockerChange = { dockerMode?: boolean; maxWorkers?: number; dockerMemoryGb?: number; dockerCpus?: number };

function useDockerConfig(projectId: string, hostId?: string) {
	const refreshProject = useRefreshProject(projectId, hostId);
	const refreshDocker = useRefreshDocker();
	const project = useQuery({ queryKey: projectQueryKey(projectId, hostId), queryFn: () => readProject(projectId, hostId) });
	const save = useMutation({
		mutationFn: (change: DockerChange) => changeConfig(projectId, (config) => ({ ...config, ...change }), hostId),
		onSettled: () => Promise.all([refreshProject(), refreshDocker()]),
	});
	return { project, save };
}

const memoryChoices = [2, 3, 4, 6, 8, 12, 16, 24, 32];
const cpuChoices = [1, 2, 3, 4, 6, 8, 12, 16];

function DockerLimits({ projectId, hostId, suggestedWorkers }: { projectId: string; hostId?: string; suggestedWorkers?: number }) {
	const { t } = useTranslation();
	const { project, save } = useDockerConfig(projectId, hostId);
	const limit = (field: "dockerMemoryGb" | "dockerCpus", choices: number[], name: (value: number) => string, label: string, description: string) => {
		const saved = project.data?.config?.[field] ?? 0;
		const value = save.isPending && save.variables && field in save.variables ? save.variables[field] ?? 0 : saved;
		return (
			<SettingsRow label={label} description={description}>
				<Select disabled={!project.data || save.isPending} value={String(value)} onValueChange={(next) => save.mutate({ [field]: Number(next) || undefined })}>
					<SelectTrigger size="sm" className="w-32" aria-label={label}><SelectValue /></SelectTrigger>
					<SelectContent align="end">
						<SelectItem value="0">{t("reviewers.limits.unlimited")}</SelectItem>
						{[...new Set([...choices, value])].filter((choice) => choice > 0).sort((a, b) => a - b).map((choice) => <SelectItem key={choice} value={String(choice)}>{name(choice)}</SelectItem>)}
					</SelectContent>
				</Select>
			</SettingsRow>
		);
	};
	return (
		<SettingsSection title={t("docker.limits.title")} description={t("docker.limits.description")} grouped>
			{limit("dockerMemoryGb", memoryChoices, (size) => t("docker.limits.size", { size }), t("docker.limits.memory"), t("docker.limits.memoryHint"))}
			{limit("dockerCpus", cpuChoices, String, t("docker.limits.cpu"), t("docker.limits.cpuHint"))}
			{suggestedWorkers ? (
				<SettingsRow label={t("docker.limit", { limit: suggestedWorkers })} description={t("docker.limitHint")}>
					<Button disabled={save.isPending} onClick={() => save.mutate({ maxWorkers: suggestedWorkers })} size="sm" type="button" variant="secondary">{t("docker.limitUse")}</Button>
				</SettingsRow>
			) : null}
			{save.error ? <p role="alert" className="px-(--settings-row-inset) py-3 text-control text-error">{save.error.message}</p> : null}
		</SettingsSection>
	);
}

function DockerSwitch({ projectId, hostId }: { projectId: string; hostId?: string }) {
	const { t } = useTranslation();
	const openGlobalSettings = useUiStore((state) => state.openGlobalSettings);
	const { project, save } = useDockerConfig(projectId, hostId);
	const saved = project.data?.config?.dockerMode === true;
	const checked = save.isPending && save.variables.dockerMode !== undefined ? save.variables.dockerMode : saved;
	const cause = save.error?.cause;
	const installUrl = apiErrorCode(cause) === "DOCKER_NOT_INSTALLED" ? apiErrorDetails(cause)?.installUrl : undefined;
	return (
		<SettingsSection
			title={t("docker.mode")}
			titleHidden
			grouped
		>
			<SettingsRow label={<label htmlFor="project-docker-mode">{t("docker.modeSwitch")}</label>} description={t("docker.modeSwitchHint")}>
				<Switch id="project-docker-mode" checked={checked} disabled={!project.data || save.isPending} onCheckedChange={(dockerMode) => save.mutate({ dockerMode })} />
			</SettingsRow>
			{save.error ? (
				<div className="settings-row-bar gap-3">
					<p role="alert" className="min-w-0 flex-1 text-control text-error">{installUrl ? t("docker.notInstalledHint") : save.error.message}</p>
					{typeof installUrl === "string" ? <Button onClick={() => void aoBridge.app.openExternal(installUrl)} size="sm" type="button" variant="secondary"><ExternalLink aria-hidden="true" />{t("docker.install")}</Button> : null}
				</div>
			) : null}
			<SettingsRow label={t("docker.agents")} description={t("docker.agentsHint")}>
				<Button onClick={() => openGlobalSettings("docker", { preserveProject: true, ...(hostId ? { hostId } : {}) })} size="sm" type="button" variant="secondary">{t("docker.openSettings")}</Button>
			</SettingsRow>
		</SettingsSection>
	);
}

function TryOut({ tryOut, action }: { tryOut?: DockerTry; action: ReactNode }) {
	const { t } = useTranslation();
	const text = !tryOut
		? t("docker.setup.notTried")
		: tryOut.state === "running"
			? tryOut.step ? t("docker.setup.runningStep", { step: tryOut.step }) : t("docker.setup.starting")
			: tryOut.state === "passed"
				? tryOut.memoryBytes ? t("docker.setup.passedMemory", { memory: dockerSize(tryOut.memoryBytes) }) : t("docker.setup.passed")
				: tryOut.step ? t("docker.setup.failedStep", { step: tryOut.step }) : t("docker.setup.failed");
	const tone = tryOut?.state === "passed" ? "text-success" : tryOut?.state === "failed" ? "text-error" : undefined;
	return (
		<>
			<SettingsRow
				label={t("docker.setup.tryOut")}
				description={(
					<span role="status" className="inline-flex items-center gap-1.5">
						{tryOut?.state === "running" ? <Loader2 aria-hidden="true" className="size-icon-xs shrink-0 animate-spin" /> : null}
						<span className={tone}>{text}</span>
					</span>
				)}
			>
				{action}
			</SettingsRow>
			{tryOut?.state === "failed" && (tryOut.error || tryOut.log) ? (
				<pre className="mx-(--settings-row-inset) mb-3 max-h-60 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-5 whitespace-pre-wrap text-foreground" tabIndex={0}>
					{[tryOut.error, tryOut.log].filter(Boolean).join("\n\n")}
				</pre>
			) : null}
		</>
	);
}

const envLines = (env: Record<string, string> | undefined) => Object.entries(env ?? {}).map(([name, value]) => `${name}=${value}`);

function SetupFacts({ setup, repositories }: { setup: DockerSetup; repositories: string[] }) {
	const { t } = useTranslation();
	const [exact, setExact] = useState(false);
	const { about = {} } = setup;
	const described = (key: "prepare" | "data" | "test") => (setup[key]?.length ? about[key] ? [about[key]] : setup[key] : []);
	const facts: Fact[] = [
		[t("docker.about.repositories"), repositories.length > 0 ? [repositories.join(", ")] : []],
		[t("docker.facts.services"), (setup.services ?? []).map((service) => about[service.name] ?? `${service.name} (${service.image})`)],
		[t("docker.facts.apps"), (setup.apps ?? []).map((app) => about[app.name] ?? app.name)],
		[t("docker.about.data"), described("data")],
		[t("docker.about.prepare"), described("prepare")],
		[t("docker.facts.test"), described("test")],
	];
	return (
		<>
			<FactList facts={facts} />
			{exact ? <ExactCommands setup={setup} /> : null}
			<div className="settings-row-bar">
				<Button aria-expanded={exact} onClick={() => setExact(!exact)} size="sm" type="button" variant="link">{t(exact ? "docker.about.hideCommands" : "docker.about.showCommands")}</Button>
			</div>
		</>
	);
}

type Fact = [label: string, lines: string[]];

function FactList({ facts, mono = false }: { facts: Fact[]; mono?: boolean }) {
	return (
		<dl className="flex flex-col gap-3 px-(--settings-row-inset) py-3 text-control">
			{facts.filter(([, lines]) => lines.length > 0).map(([label, lines]) => (
				<div key={label} className="flex gap-4">
					<dt className="w-40 shrink-0 text-settings-muted">{label}</dt>
					<dd className={cn("min-w-0 flex-1 break-words whitespace-pre-wrap text-foreground", mono && "font-mono text-xs leading-5")}>{lines.join("\n")}</dd>
				</div>
			))}
		</dl>
	);
}

function ExactCommands({ setup }: { setup: DockerSetup }) {
	const { t } = useTranslation();
	const services = (setup.services ?? []).flatMap((service) => [
		[`${service.name}: ${service.image}`, service.command?.join(" "), service.port ? `:${service.port}` : ""].filter(Boolean).join(" "),
		...envLines(service.env).map((line) => `  ${line}`),
		...(service.ready ? [`  ${t("docker.facts.ready")} ${service.ready}`] : []),
	]);
	const facts: Fact[] = [
		[t("docker.facts.packages"), setup.packages?.length ? [setup.packages.join(", ")] : []],
		[t("docker.facts.install"), setup.install ?? []],
		[t("docker.facts.env"), envLines(setup.env)],
		[t("docker.facts.folders"), setup.folders?.length ? [setup.folders.join(", ")] : []],
		[t("docker.facts.prepare"), setup.prepare ?? []],
		[t("docker.facts.services"), services],
		[t("docker.facts.data"), setup.data ?? []],
		[t("docker.facts.apps"), (setup.apps ?? []).map((app) => `${app.name} :${app.port}${app.path ?? ""}  ${app.run}`)],
		[t("docker.facts.test"), setup.test ?? []],
	];
	return <FactList facts={facts} mono />;
}

function AskAgentDialog({ projectId, hostId, change, onClose }: { projectId: string; hostId?: string; change: boolean; onClose: () => void }) {
	const { t } = useTranslation();
	const id = useId();
	const navigate = useNavigateToSession();
	const closeSettings = useUiStore((state) => state.closeSettings);
	const [text, setText] = useState("");
	const start = useMutation({
		mutationFn: () => dockerApi(hostId).write(projectId, text.trim()),
		onSuccess: (session) => {
			onClose();
			closeSettings();
			navigate(projectId, session.id, hostId);
		},
	});
	const ready = !change || text.trim() !== "";
	return (
		<Dialog open onOpenChange={(open) => !open && !start.isPending && onClose()}>
			<DialogContent showCloseButton={false}>
				<DialogHeader>
					<DialogTitle>{t(change ? "docker.ask.changeTitle" : "docker.ask.writeTitle")}</DialogTitle>
					<DialogDescription>{t("docker.ask.description")}</DialogDescription>
				</DialogHeader>
				<form
					className="flex flex-col gap-4"
					onSubmit={(event) => {
						event.preventDefault();
						event.stopPropagation();
						if (ready && !start.isPending) start.mutate();
					}}
				>
					<div className="flex flex-col gap-1.5">
						<Label htmlFor={id}>{t(change ? "docker.ask.change" : "docker.ask.notes")}</Label>
						<Textarea id={id} autoFocus rows={4} value={text} placeholder={t(change ? "docker.ask.changePlaceholder" : "docker.ask.notesPlaceholder")} onChange={(event) => setText(event.target.value)} />
					</div>
					{start.error ? <p role="alert" className="text-caption text-error">{start.error.message}</p> : null}
					<div className="flex justify-end gap-2">
						<Button disabled={start.isPending} onClick={onClose} type="button" variant="secondary">{t("confirm.cancel")}</Button>
						<Button disabled={!ready} loading={start.isPending} type="submit" variant="primary">{t("docker.ask.start")}</Button>
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}
