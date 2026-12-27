import { createFileRoute } from "@tanstack/react-router";
import { PluginPage } from "../components/plugins/PluginPage";

export const Route = createFileRoute("/_shell/plugins/$pluginId/$pageId")({ component: PluginPageRoute });

function PluginPageRoute() {
	const { pluginId, pageId } = Route.useParams();
	return <PluginPage key={`${pluginId}/${pageId}`} pageId={pageId} pluginId={pluginId} />;
}
