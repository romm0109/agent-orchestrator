import { useTranslation } from "react-i18next";
import { type PluginContext, usePluginParts } from "../../lib/plugin-ui";
import { PageTopbar, PageTopbarTitle } from "../PageTopbar";
import { pluginIcon } from "./plugin-icons";
import { PluginPartView } from "./PluginPlace";

const NO_CONTEXT: PluginContext = {};

/** A page a plugin added. */
export function PluginPage({ pluginId, pageId }: { pluginId: string; pageId: string }) {
	const { t } = useTranslation();
	const placed = usePluginParts("page").find(({ plugin, part }) => plugin.id === pluginId && part.id === pageId);
	const Icon = pluginIcon(placed?.part.icon);
	return (
		<div className="flex h-full min-h-0 flex-1 flex-col bg-background" data-testid="plugin-page">
			<PageTopbar lead={placed ? <PageTopbarTitle as="h1" icon={<Icon aria-hidden="true" className="size-icon-sm" />}>{placed.part.title}</PageTopbarTitle> : undefined} />
			<div className="min-h-0 flex-1 overflow-y-auto">
				<div className="mx-auto flex w-full max-w-6xl flex-col px-6 pt-6 pb-12">
					{placed
						? <PluginPartView context={NO_CONTEXT} density="page" name={placed.plugin.name} part={placed.part.id} plugin={placed.plugin.id} />
						: <p className="text-sm text-muted-foreground">{t("plugins.pageGone")}</p>}
				</div>
			</div>
		</div>
	);
}
