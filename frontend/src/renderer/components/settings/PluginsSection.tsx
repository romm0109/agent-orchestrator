import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import { ChevronRight, Loader2, MoreHorizontal, MousePointer2, Plug, Plus, RefreshCw, ScrollText, Trash2 } from "@/components/app-icons";
import { type Plugin, pluginLogQueryKey, pluginsApi, pluginsQueryKey, usePlugins } from "../../hooks/usePlugins";
import { useChooseFolder } from "../../hooks/useChooseFolder";
import { isPluginSelector, pluginAnchorKey, pluginAnchorSpots, wasPluginAnchorFound, watchPluginAnchors } from "../../lib/plugin-anchors";
import { setPluginPicking } from "../../lib/plugin-picking";
import { usePluginScreenProblems } from "../../lib/plugin-screens";
import { pluginKey, usePluginParts } from "../../lib/plugin-ui";
import { cn } from "../../lib/utils";
import { useUiStore } from "../../stores/ui-store";
import { ConfirmDialog } from "../ConfirmDialog";
import { PluginPartView } from "../plugins/PluginPlace";
import { Button } from "../ui/button";
import { Dialog, DialogClose, DialogContent, DialogTitle } from "../ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "../ui/dropdown-menu";
import { Pressable } from "../ui/pressable";
import { Switch } from "../ui/switch";
import { PluginTurnOnDialog, usePluginProjects, usePluginUses } from "./PluginTurnOnDialog";
import { SettingsHostOffline, useSettingsHost } from "./SettingsHost";
import { SettingsRow } from "./SettingsRow";
import { SettingsSection } from "./SettingsSection";

const PLUGINS_PAGE = { page: "plugins" };

export function PluginsSection({ titleHidden, hostId: initialHostId }: { titleHidden?: boolean; hostId?: string }) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const closeSettings = useUiStore((state) => state.closeSettings);
	const { hostId, isOffline, menu } = useSettingsHost(initialHostId);
	const api = pluginsApi(hostId);
	const query = usePlugins(hostId, !isOffline);
	const [turningOn, setTurningOn] = useState<Plugin | null>(null);
	const [removing, setRemoving] = useState<Plugin | null>(null);
	const [reading, setReading] = useState<Plugin | null>(null);
	const [turningAllOff, setTurningAllOff] = useState(false);
	const plugins = query.data ?? [];
	const act = useMutation({
		mutationFn: (action: { id?: string; run: () => Promise<unknown> }) => action.run(),
		onSettled: () => queryClient.invalidateQueries({ queryKey: pluginsQueryKey }),
	});
	const run = (id: string | undefined, job: () => Promise<unknown>, done?: () => void) =>
		act.mutate({ id, run: job }, { onSuccess: done, onError: (error) => showToast(error.message, undefined, "error") });
	const pickPlace = () => {
		closeSettings();
		setPluginPicking("pick");
	};
	const folders = useChooseFolder({ hostId, title: t("settings.plugins.choose"), onChoose: (path) => run(undefined, () => api.add(path)) });

	return (
		<>
			<SettingsSection
				title={t("settings.plugins")}
				titleHidden={titleHidden}
				sectionId="plugins"
				description={t("settings.plugins.description")}
				grouped
				action={(
					<>
						{menu}
						{plugins.length > 0 ? <Button onClick={pickPlace} size="sm" type="button" variant="quiet"><MousePointer2 aria-hidden="true" />{t("settings.plugins.pick")}</Button> : null}
						{plugins.some((plugin) => plugin.enabled) ? <Button onClick={() => setTurningAllOff(true)} size="sm" type="button" variant="quiet">{t("settings.plugins.turnAllOff")}</Button> : null}
						<Button disabled={isOffline} onClick={() => void folders.choose()} size="sm" type="button" variant="ghost"><Plus aria-hidden="true" />{t("settings.plugins.add")}</Button>
					</>
				)}
			>
				{isOffline ? <SettingsHostOffline /> : query.isLoading ? (
					<div className="settings-row-bar text-caption text-settings-muted">
						<span className="flex items-center gap-2"><Loader2 aria-hidden="true" className="size-icon-xs animate-spin" />{t("common.loading")}</span>
					</div>
				) : query.error && query.data === undefined ? (
					<div className="settings-row-bar text-caption text-error" role="alert">{query.error.message}</div>
				) : plugins.length === 0 ? (
					<SettingsRow icon={Plug} label={t("settings.plugins.empty")} description={t("settings.plugins.emptyHint")} />
				) : (
					<div className="divide-y divide-border" role="list">
						{plugins.map((plugin) => (
							<PluginRow
								busy={act.isPending && act.variables.id === plugin.id}
								hostId={hostId}
								key={plugin.id}
								onLog={() => setReading(plugin)}
								onReload={() => run(plugin.id, () => api.reload(plugin.id))}
								onReloadOnSave={(reloadOnSave) => run(plugin.id, () => api.turnOn(plugin.id, { hash: plugin.hash, allProjects: plugin.allProjects, projectIds: plugin.projectIds, reloadOnSave }))}
								onRemove={() => setRemoving(plugin)}
								onTurnOff={() => run(plugin.id, () => api.turnOff(plugin.id))}
								onTurnOn={() => setTurningOn(plugin)}
								plugin={plugin}
							/>
						))}
					</div>
				)}
			</SettingsSection>
			{folders.picker}
			{turningOn ? <PluginTurnOnDialog hostId={hostId} onClose={() => setTurningOn(null)} plugin={turningOn} /> : null}
			{reading ? <PluginLogDialog hostId={hostId} onClose={() => setReading(null)} plugin={reading} /> : null}
			<ConfirmDialog
				busy={act.isPending}
				confirmLabel={t("settings.plugins.remove")}
				description={t("settings.plugins.removeDescription")}
				destructive
				onConfirm={() => removing && run(removing.id, () => api.remove(removing.id), () => setRemoving(null))}
				onOpenChange={(open) => !open && setRemoving(null)}
				open={removing !== null}
				title={t("settings.plugins.removeTitle", { name: removing?.name })}
			/>
			<ConfirmDialog
				busy={act.isPending}
				confirmLabel={t("settings.plugins.turnAllOff")}
				description={t("settings.plugins.turnAllOffDescription")}
				onConfirm={() => run(undefined, api.turnAllOff, () => setTurningAllOff(false))}
				onOpenChange={setTurningAllOff}
				open={turningAllOff}
				title={t("settings.plugins.turnAllOffTitle")}
			/>
		</>
	);
}

const stateTones: Partial<Record<Plugin["state"], string>> = { changed: "text-warning", paused: "text-warning", needs_update: "text-warning", broken: "text-error" };

function PluginRow({ plugin, hostId, busy, onTurnOn, onTurnOff, onReload, onReloadOnSave, onLog, onRemove }: {
	plugin: Plugin;
	hostId?: string;
	busy: boolean;
	onTurnOn: () => void;
	onTurnOff: () => void;
	onReload: () => void;
	onReloadOnSave: (on: boolean) => void;
	onLog: () => void;
	onRemove: () => void;
}) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const key = pluginKey(plugin.id, hostId);
	const parts = usePluginParts("settings").filter((placed) => placed.plugin.id === key);
	useSyncExternalStore(watchPluginAnchors, pluginAnchorSpots);
	const lost = usePluginParts("anywhere").filter((placed) => placed.plugin.id === key && !wasPluginAnchorFound(pluginAnchorKey(placed)));
	const usable = plugin.state !== "broken" && plugin.state !== "needs_update";
	const problem = usePluginScreenProblems().find(({ id }) => id === key);
	return (
		<div data-plugin-row={plugin.id} role="listitem">
			<SettingsRow
				leading={(
					<Button aria-expanded={open} aria-label={t("settings.plugins.details", { name: plugin.name })} onClick={() => setOpen(!open)} size="icon-xs" type="button" variant="quiet">
						<ChevronRight aria-hidden="true" className={cn("transition-transform duration-fast motion-reduce:transition-none", open && "rotate-90")} />
					</Button>
				)}
				label={<Pressable className="hover:text-foreground" onClick={() => setOpen(!open)} tabIndex={-1}>{plugin.name}</Pressable>}
				description={(
					<>
						<span className={stateTones[plugin.state]}>{t(`settings.plugins.state.${plugin.state}`)}</span>
						{plugin.version ? ` · ${plugin.version}` : null}
						{plugin.description ? ` · ${plugin.description}` : null}
						{plugin.reason && plugin.state !== "changed" ? <span className="block">{plugin.reason}</span> : null}
						{problem ? <span className="block text-error">{t("settings.plugins.screenProblem", { message: problem.message })}</span> : null}
						{lost.map(({ part }) => (
							<span className="block" key={part.id}>
								<span className="text-warning">{t("settings.plugins.lost")}</span>
								{` · ${part.selector} · ${isPluginSelector(part.selector ?? "") ? t("settings.plugins.lostHint") : t("settings.plugins.lostInvalid")}`}
							</span>
						))}
					</>
				)}
			>
				<div className="flex shrink-0 items-center gap-2">
					{plugin.state === "changed" ? <Button onClick={onTurnOn} size="sm" type="button" variant="secondary">{t("settings.plugins.review")}</Button> : null}
					{plugin.state === "paused" ? <Button loading={busy} onClick={onReload} size="sm" type="button" variant="secondary">{t("settings.plugins.startAgain")}</Button> : null}
					<DropdownMenu>
						<DropdownMenuTrigger asChild>
							<Button aria-label={t("settings.plugins.actions", { name: plugin.name })} size="icon-sm" type="button" variant="ghost"><MoreHorizontal aria-hidden="true" /></Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent align="end">
							{plugin.enabled && usable ? <DropdownMenuItem onSelect={onReload}><RefreshCw aria-hidden="true" />{t("settings.plugins.reload")}</DropdownMenuItem> : null}
							<DropdownMenuItem onSelect={onLog}><ScrollText aria-hidden="true" />{t("settings.plugins.log")}</DropdownMenuItem>
							<DropdownMenuSeparator />
							<DropdownMenuItem onSelect={onRemove} variant="destructive"><Trash2 aria-hidden="true" />{t("settings.plugins.remove")}</DropdownMenuItem>
						</DropdownMenuContent>
					</DropdownMenu>
					<Switch aria-label={plugin.name} checked={plugin.enabled} disabled={busy || (!plugin.enabled && !usable)} onCheckedChange={(on) => (on ? onTurnOn() : onTurnOff())} />
				</div>
			</SettingsRow>
			{open ? (
				<div className="flex flex-col gap-3 px-(--settings-row-inset) pb-4">
					<PluginFacts hostId={hostId} onChangeProjects={plugin.enabled && usable && plugin.state !== "changed" ? onTurnOn : undefined} plugin={plugin} />
					{plugin.enabled && usable && plugin.state !== "changed" ? (
						<label className="flex items-center justify-between gap-4">
							<span className="min-w-0">
								<span className="block text-control text-foreground">{t("settings.plugins.reloadOnSave")}</span>
								<span className="block text-xs text-settings-muted">{t("settings.plugins.reloadOnSaveHint")}</span>
							</span>
							<Switch checked={plugin.reloadOnSave} disabled={busy} onCheckedChange={onReloadOnSave} />
						</label>
					) : null}
					{parts.map(({ part }) => <PluginPartView className="border-t border-border pt-3" context={PLUGINS_PAGE} density="page" key={part.id} name={plugin.name} part={part.id} plugin={key} />)}
				</div>
			) : null}
		</div>
	);
}

function PluginFacts({ plugin, hostId, onChangeProjects }: { plugin: Plugin; hostId?: string; onChangeProjects?: () => void }) {
	const { t } = useTranslation();
	const uses = usePluginUses(plugin);
	const projects = usePluginProjects(hostId);
	const names = plugin.projectIds.map((id) => projects.find((project) => project.id === id)?.name ?? id);
	return (
		<dl className="flex flex-col gap-1.5 text-control">
			<Fact label={t("settings.plugins.uses")}>{uses.length > 0 ? uses.map((use) => use.label).join(", ") : t("settings.plugins.usesNothing")}</Fact>
			{plugin.enabled ? (
				<Fact label={t("settings.plugins.projects")}>
					{plugin.allProjects ? t("settings.plugins.allProjects") : names.join(", ")}
					{onChangeProjects ? <Button className="ml-2" onClick={onChangeProjects} type="button" variant="link">{t("settings.plugins.change")}</Button> : null}
				</Fact>
			) : null}
			<Fact label={t("settings.plugins.folder")}><span className="break-all font-mono text-xs leading-5">{plugin.path}</span></Fact>
		</dl>
	);
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
	return (
		<div className="flex gap-4">
			<dt className="w-20 shrink-0 text-settings-muted">{label}</dt>
			<dd className="min-w-0 flex-1 text-foreground">{children}</dd>
		</div>
	);
}

function PluginLogDialog({ plugin, hostId, onClose }: { plugin: Plugin; hostId?: string; onClose: () => void }) {
	const { t } = useTranslation();
	const query = useQuery({ queryKey: pluginLogQueryKey(plugin.id, hostId), queryFn: () => pluginsApi(hostId).log(plugin.id), refetchInterval: 3000 });
	return (
		<Dialog onOpenChange={(open) => !open && onClose()} open>
			<DialogContent aria-describedby={undefined} className="max-h-11/12 max-w-3xl" showCloseButton={false}>
				<DialogTitle>{t("settings.plugins.logTitle", { name: plugin.name })}</DialogTitle>
				<pre className="flex max-h-96 min-h-24 flex-col-reverse overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-5 whitespace-pre-wrap text-foreground" tabIndex={0}>
					{query.error ? query.error.message : query.data || (query.isLoading ? t("common.loading") : t("settings.plugins.logEmpty"))}
				</pre>
				<div className="flex justify-end">
					<DialogClose asChild><Button type="button" variant="secondary">{t("common.close")}</Button></DialogClose>
				</div>
			</DialogContent>
		</Dialog>
	);
}
