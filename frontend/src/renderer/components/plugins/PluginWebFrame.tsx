import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { getApiBaseUrl, subscribeApiBaseUrl } from "../../lib/api-client";
import { clampRenderHeight, readRenderContentHeight, renderThemeFragment, renderThemeMessage } from "../../lib/render-frame";
import { useRenderTheme } from "../../hooks/useRenderTheme";

/** A plugin's own web page. Its origin is opaque, so it reaches nothing but the plugin that made it. */
export function PluginWebFrame({ plugin, page, title, height, data, onMessage }: {
	plugin: string;
	page: string;
	title: string;
	height: number;
	data?: unknown;
	onMessage?: (value: unknown) => void;
}) {
	const frameRef = useRef<HTMLIFrameElement>(null);
	const theme = useRenderTheme();
	const latest = useRef({ theme, data, onMessage });
	latest.current = { theme, data, onMessage };
	const baseUrl = useSyncExternalStore(subscribeApiBaseUrl, getApiBaseUrl, getApiBaseUrl);
	const src = useMemo(
		() => `${baseUrl}/api/v1/plugins/${encodeURIComponent(plugin)}/ui/pages/${encodeURIComponent(page)}${renderThemeFragment(latest.current.theme, "inline")}`,
		[baseUrl, plugin, page],
	);
	const [contentHeight, setContentHeight] = useState<number>();
	const post = (message: unknown) => frameRef.current?.contentWindow?.postMessage(message, "*");
	const sentData = JSON.stringify(data ?? null);
	useEffect(() => post(renderThemeMessage(theme, "inline")), [theme]);
	useEffect(() => post({ type: "ao/plugin-data", data: latest.current.data ?? null }), [sentData]);
	useLayoutEffect(() => {
		const listen = (event: MessageEvent) => {
			if (!frameRef.current || event.source !== frameRef.current.contentWindow) return;
			const next = readRenderContentHeight(event.data);
			if (next !== undefined) setContentHeight(next);
			else if (event.data?.type === "ao/plugin-ready") post({ type: "ao/plugin-data", data: latest.current.data ?? null });
			else if (event.data?.type === "ao/plugin-message") latest.current.onMessage?.(event.data.value ?? null);
		};
		window.addEventListener("message", listen);
		return () => window.removeEventListener("message", listen);
	}, []);
	return (
		<iframe
			className="block w-full border-0"
			height={clampRenderHeight(contentHeight ?? height)}
			onLoad={() => post(renderThemeMessage(latest.current.theme, "inline"))}
			ref={frameRef}
			sandbox="allow-scripts allow-forms"
			src={src}
			title={title}
		/>
	);
}
