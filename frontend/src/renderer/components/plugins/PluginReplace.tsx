import { useNavigate } from "@tanstack/react-router";
import { Component, type JSX, type ReactNode, Suspense, type SyntheticEvent, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { LayoutGrid, MoreHorizontal, Plug, Settings2, Undo2 } from "@/components/app-icons";
import {
	enterPluginScreen, failPluginScreen, type PluginReplacement, type PluginReplaceName, type PluginReplaceProps, type PluginScreenName, releasePluginHold, showBuiltIn, startPluginScreens,
	usePluginHold, usePluginReplacement, usePluginScreenProblems, useShowsBuiltIn,
} from "../../lib/plugin-screens";
import { loadPluginUi, type PluginContext, type PluginUi, turnPluginOff } from "../../lib/plugin-ui";
import { useUiStore } from "../../stores/ui-store";
import { PageTopbar, PageTopbarTitle } from "../PageTopbar";
import { Button } from "../ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from "../ui/dropdown-menu";
import { countPluginClick, makePluginScreenApi, setPluginNavigate } from "./PluginScreenApi";

/** Draws a plugin's own version of one part, and PullCrew's own once that fails. */
function PluginReplacementView<Name extends PluginReplaceName>({ name, replacement: { plugin, Component: Part }, props, frame, children }: {
	name: Name;
	replacement: PluginReplacement<Name>;
	props: PluginReplaceProps[Name];
	frame?: (part: ReactNode) => ReactNode;
	children: ReactNode;
}) {
	enterPluginScreen(plugin);
	const enter = (event: SyntheticEvent) => {
		enterPluginScreen(plugin);
		countPluginClick(event);
	};
	const part = (
		<div className="contents" data-plugin={plugin.id} data-plugin-replaces={name} onKeyDownCapture={enter} onPointerDownCapture={enter}>
			<Suspense fallback={null}><Part {...(props as PluginReplaceProps[Name] & JSX.IntrinsicAttributes)} /></Suspense>
		</div>
	);
	return <ReplaceBoundary fallback={children} name={name} plugin={plugin}>{frame ? frame(part) : part}</ReplaceBoundary>;
}

class ReplaceBoundary extends Component<{ plugin: PluginUi; name: PluginReplaceName; fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
	override state = { failed: false };
	static getDerivedStateFromError() {
		return { failed: true };
	}
	override componentDidCatch(error: unknown) {
		failPluginScreen(this.props.plugin, this.props.name, error);
	}
	override render() {
		return this.state.failed ? this.props.fallback : this.props.children;
	}
}

export function PluginMessage({ context, message, children }: { context: PluginContext | null; message: PluginReplaceProps["chat.message"]["message"]; children: ReactNode }) {
	const replacement = usePluginReplacement("chat.message", context);
	if (!replacement || !context?.workerId || !context.projectId) return children;
	return (
		<PluginReplacementView key={replacement.plugin.id} name="chat.message" props={{ message, workerId: context.workerId, projectId: context.projectId, hostId: context.hostId, original: children }} replacement={replacement}>
			{children}
		</PluginReplacementView>
	);
}

/** A whole screen that a plugin may replace. `props` also says which projects' plugins count. */
export function ReplaceableScreen<Name extends PluginScreenName>({ name, title, props, children }: { name: Name; title: string; props: PluginReplaceProps[Name]; children: ReactNode }) {
	const replacement = usePluginReplacement(name, props);
	if (!replacement) return children;
	return (
		<PluginReplacementView key={replacement.plugin.id} frame={(part) => <ReplacedScreenFrame name={name} plugin={replacement.plugin} title={title}>{part}</ReplacedScreenFrame>} name={name} props={props} replacement={replacement}>
			{children}
		</PluginReplacementView>
	);
}

/** The top bar stays PullCrew's, so the way back is there whatever the plugin draws. */
function ReplacedScreenFrame({ name, title, plugin, children }: { name: PluginScreenName; title: string; plugin: PluginUi; children: ReactNode }) {
	const { t } = useTranslation();
	const openGlobalSettings = useUiStore((state) => state.openGlobalSettings);
	const turnOff = useTurnOff();
	return (
		<div className="flex h-full min-h-0 flex-col bg-background text-foreground" data-testid="plugin-screen">
			<PageTopbar
				actions={(
					<DropdownMenu>
						<DropdownMenuTrigger asChild>
							<Button aria-label={t("plugins.from", { name: plugin.name })} size="sm" type="button" variant="quiet"><Plug aria-hidden="true" />{plugin.name}<MoreHorizontal aria-hidden="true" /></Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent align="end">
							<DropdownMenuLabel>{t("plugins.from", { name: plugin.name })}</DropdownMenuLabel>
							<DropdownMenuItem onSelect={() => showBuiltIn(name, true)}><Undo2 aria-hidden="true" />{t("plugins.showBuiltIn")}</DropdownMenuItem>
							<DropdownMenuItem onSelect={() => openGlobalSettings("plugins")}><Settings2 aria-hidden="true" />{t("plugins.openSettings")}</DropdownMenuItem>
							<DropdownMenuItem onSelect={() => turnOff(plugin)}><Plug aria-hidden="true" />{t("plugins.turnOff")}</DropdownMenuItem>
						</DropdownMenuContent>
					</DropdownMenu>
				)}
				lead={<PageTopbarTitle>{title}</PageTopbarTitle>}
			/>
			<div className="min-h-0 flex-1 overflow-auto">{children}</div>
		</div>
	);
}

export function ShowPluginVersion({ name }: { name: PluginScreenName }) {
	const { t } = useTranslation();
	return useShowsBuiltIn(name) ? <Button onClick={() => showBuiltIn(name, false)} size="sm" type="button" variant="quiet"><LayoutGrid aria-hidden="true" />{t("plugins.showReplacement")}</Button> : null;
}

function useTurnOff() {
	const { t } = useTranslation();
	const showToast = useUiStore((state) => state.showGlobalToast);
	return (plugin: { id: string; name: string }) => turnPluginOff(plugin.id).then(
		() => showToast(t("plugins.turnedOff", { name: plugin.name })),
		(error: unknown) => showToast(error instanceof Error ? error.message : String(error), undefined, "error"),
	);
}

/** Starts plugins' screen code in the shell, and says so when one failed or all are held back. */
export function PluginScreens() {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const hold = usePluginHold();
	const problems = usePluginScreenProblems();
	const turnOff = useTurnOff();
	const showToast = useUiStore((state) => state.showGlobalToast);
	const [busy, setBusy] = useState(false);
	useEffect(() => {
		setPluginNavigate((target) => void navigate(target));
		startPluginScreens(makePluginScreenApi);
	}, [navigate]);
	useEffect(() => {
		for (const { name, message } of problems) showToast(t("plugins.screenFailed", { name }), message, "error");
	}, [problems, showToast, t]);
	if (!hold) return null;
	const start = async (culprit?: { id: string; name: string }) => {
		setBusy(true);
		try {
			if (culprit) await turnOff(culprit);
			await releasePluginHold();
			await loadPluginUi();
		} finally {
			setBusy(false);
		}
	};
	const name = hold.plugin?.name ?? "";
	return (
		<div className="fixed inset-x-0 bottom-6 z-overlay flex justify-center px-4" data-testid="plugins-held" role="status">
			<div className="flex max-w-xl flex-col gap-3 rounded-lg border border-border bg-popover p-4 text-control text-popover-foreground shadow-lg">
				<p>{t(`plugins.hold.${hold.reason}`, { name })}</p>
				<div className="flex flex-wrap justify-end gap-2">
					<Button disabled={busy} onClick={() => void start()} size="sm" type="button" variant={hold.plugin ? "quiet" : "secondary"}>{t("plugins.hold.start")}</Button>
					{hold.plugin ? <Button disabled={busy} onClick={() => void start(hold.plugin)} size="sm" type="button" variant="secondary">{t("plugins.hold.turnOff", { name })}</Button> : null}
				</div>
			</div>
		</div>
	);
}
