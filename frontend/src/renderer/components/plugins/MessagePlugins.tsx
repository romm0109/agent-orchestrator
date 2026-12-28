import { createContext, type ReactNode, useContext } from "react";
import type { PluginContext } from "../../lib/plugin-ui";
import { PluginPlace } from "./PluginPlace";

/** The worker whose chat is on screen, for the parts plugins put beside its messages. */
export const PluginChatContext = createContext<PluginContext | null>(null);

export function MessagePlugins({ id, role, show, children }: { id: string; role: "user" | "agent"; show: boolean; children: ReactNode }) {
	const worker = useContext(PluginChatContext);
	const context = worker && show ? { ...worker, messageId: id, messageRole: role } : null;
	const className = role === "user" ? "justify-end" : undefined;
	return (
		<>
			<PluginPlace className={className} context={context} name="chat.message" position="before" />
			{children}
			<PluginPlace className={className} context={context} name="chat.message" position="after" />
		</>
	);
}
