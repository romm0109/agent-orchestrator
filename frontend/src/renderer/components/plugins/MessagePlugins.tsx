import { createContext, type ReactNode, useContext } from "react";
import type { PluginContext } from "../../lib/plugin-ui";
import type { ConversationMessage } from "../../types/conversation";
import type { PluginReplaceProps } from "../../lib/plugin-screens";
import { PluginPlace } from "./PluginPlace";
import { PluginMessage } from "./PluginReplace";

/** The worker whose chat is on screen, for the parts plugins put beside its messages. */
export const PluginChatContext = createContext<PluginContext | null>(null);

export const pluginMessage = ({ id, text, createdAt, streaming }: ConversationMessage, role: "user" | "agent") => ({ id, role, text, createdAt, streaming });

export function MessagePlugins({ message, show, children }: { message: PluginReplaceProps["chat.message"]["message"]; show: boolean; children: ReactNode }) {
	const { id, role } = message;
	const worker = useContext(PluginChatContext);
	const context = worker && show ? { ...worker, messageId: id, messageRole: role } : null;
	const className = role === "user" ? "justify-end" : undefined;
	return (
		<>
			<PluginPlace className={className} context={context} name="chat.message" position="before" />
			<PluginMessage context={worker} message={message}>{children}</PluginMessage>
			<PluginPlace className={className} context={context} name="chat.message" position="after" />
		</>
	);
}
