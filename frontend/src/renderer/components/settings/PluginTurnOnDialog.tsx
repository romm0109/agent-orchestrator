import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { type Plugin, pluginsApi, pluginsQueryKey } from "../../hooks/usePlugins";
import { useRemoteHostWorkspacesQuery, useWorkspaceQuery } from "../../hooks/useWorkspaceQuery";
import { labelForHost } from "../../lib/host-clients";
import { isMacPlatform } from "../../lib/platform";
import { CLOUD_PROJECT_KIND, STANDALONE_PROJECT_KIND } from "../../types/workspace";
import { ConfirmDialog } from "../ConfirmDialog";
import { Badge } from "../ui/badge";
import { Checkbox } from "../ui/checkbox";
import { RadioGroup, RadioGroupItem } from "../ui/radio-group";
import { Switch } from "../ui/switch";
import type { MessageKey } from "../../i18n/messages";

/** What a plugin asks for, in words. An unknown name shows as the plugin wrote it. */
export function usePluginUses(plugin: Plugin) {
	const { t } = useTranslation();
	return (["events", "actions", "ui"] as const).flatMap((kind) =>
		plugin.uses[kind].map((name) => ({
			name,
			label: t(`plugins.uses.${name}` as MessageKey, { defaultValue: name }),
			fresh: plugin.enabled && !plugin.approvedUses[kind].includes(name),
		})));
}

/** The projects on one computer that a plugin can be on for. */
export function usePluginProjects(hostId?: string) {
	const local = useWorkspaceQuery({ enabled: !hostId }).data;
	const remote = useRemoteHostWorkspacesQuery(hostId ?? "").data;
	return (hostId ? remote : local?.filter((project) => !project.hostId))?.filter((project) => project.kind !== CLOUD_PROJECT_KIND && project.kind !== STANDALONE_PROJECT_KIND) ?? [];
}

/** Turns a plugin on, approves its new code, or changes the projects it is on for. */
export function PluginTurnOnDialog({ plugin, hostId, onClose }: { plugin: Plugin; hostId?: string; onClose: () => void }) {
	const { t } = useTranslation();
	const id = useId();
	const queryClient = useQueryClient();
	useEffect(() => void queryClient.invalidateQueries({ queryKey: pluginsQueryKey }), [queryClient]);
	const uses = usePluginUses(plugin);
	const projects = usePluginProjects(hostId);
	const [all, setAll] = useState(plugin.allProjects || plugin.projectIds.length === 0);
	const [chosen, setChosen] = useState(plugin.projectIds);
	const [reloadOnSave, setReloadOnSave] = useState(plugin.reloadOnSave);
	const changed = plugin.state === "changed";
	const editing = plugin.enabled && !changed;
	const turnOn = useMutation({
		mutationFn: () => pluginsApi(hostId).turnOn(plugin.id, { hash: plugin.hash, allProjects: all, projectIds: all ? [] : chosen, reloadOnSave }),
		onSuccess: onClose,
		onSettled: () => queryClient.invalidateQueries({ queryKey: pluginsQueryKey }),
	});
	return (
		<ConfirmDialog
			busy={turnOn.isPending}
			confirmDisabled={!all && chosen.length === 0}
			confirmLabel={editing ? t("plugins.save") : changed ? t("settings.plugins.approve") : t("settings.plugins.turnOn")}
			description={editing ? null : hostId ? t("settings.plugins.accessHost", { host: labelForHost(hostId) ?? hostId }) : t("settings.plugins.access")}
			error={turnOn.error?.message}
			initialFocus={editing ? "confirm" : "cancel"}
			onConfirm={() => turnOn.mutate()}
			onOpenChange={(open) => !open && onClose()}
			open
			title={editing ? t("settings.plugins.projectsTitle", { name: plugin.name }) : changed ? t("settings.plugins.approveTitle", { name: plugin.name }) : t("settings.plugins.turnOnTitle", { name: plugin.name })}
		>
			<div className="flex flex-col gap-4 text-control text-foreground">
				{editing ? null : (
					<div className="flex flex-col gap-1.5">
						{plugin.description ? <p>{plugin.description}</p> : null}
						{plugin.screen ? <p className="text-warning">{t("settings.plugins.screenAccess", { keys: isMacPlatform() ? "⌘⌥⇧P" : "Ctrl+Alt+Shift+P" })}</p> : null}
						<p className="text-settings-muted">{uses.length > 0 ? t("settings.plugins.usesIntro") : t("settings.plugins.usesNothing")}</p>
						{uses.length > 0 ? (
							<ul className="flex max-h-48 list-disc flex-col gap-1 overflow-y-auto pl-5">
								{uses.map((use) => <li key={use.name}><span className="inline-flex items-center gap-2">{use.label}{use.fresh ? <Badge variant="warning">{t("settings.plugins.new")}</Badge> : null}</span></li>)}
							</ul>
						) : null}
					</div>
				)}
				<RadioGroup aria-label={t("settings.plugins.projects")} onValueChange={(value) => setAll(value === "all")} value={all ? "all" : "some"}>
					<label className="flex items-center gap-2" htmlFor={`${id}-all`}><RadioGroupItem id={`${id}-all`} value="all" />{t("settings.plugins.allProjects")}</label>
					<label className="flex items-center gap-2" htmlFor={`${id}-some`}><RadioGroupItem id={`${id}-some`} value="some" />{t("settings.plugins.someProjects")}</label>
				</RadioGroup>
				{all ? null : (
					<div className="flex max-h-48 flex-col gap-2 overflow-y-auto pl-6">
						{projects.map((project) => (
							<label className="flex min-w-0 items-center gap-2" htmlFor={`${id}-${project.id}`} key={project.id}>
								<Checkbox checked={chosen.includes(project.id)} id={`${id}-${project.id}`} onCheckedChange={(on) => setChosen((current) => (on === true ? [...current, project.id] : current.filter((one) => one !== project.id)))} />
								<span className="truncate">{project.name}</span>
							</label>
						))}
						{projects.length === 0 ? <p className="text-settings-muted">{t("settings.plugins.noProjects")}</p> : null}
					</div>
				)}
				{editing ? null : (
					<label className="flex items-center justify-between gap-4" htmlFor={`${id}-reload`}>
						<span className="min-w-0">
							<span className="block">{t("settings.plugins.reloadOnSave")}</span>
							<span className="block text-xs text-settings-muted">{t("settings.plugins.reloadOnSaveHint")}</span>
						</span>
						<Switch checked={reloadOnSave} id={`${id}-reload`} onCheckedChange={setReloadOnSave} />
					</label>
				)}
			</div>
		</ConfirmDialog>
	);
}
