import { useState } from "react";
import { RemoteDirectoryPicker } from "../components/RemoteDirectoryPicker";
import { aoBridge } from "../lib/bridge";
import { labelForHost } from "../lib/host-clients";
import { useConnectedHosts } from "./useHostConnection";

/** Chooses a folder on this computer, or on another one. Render `picker` outside any form. */
export function useChooseFolder({ hostId, title, initialPath, onChoose }: { hostId?: string; title: string; initialPath?: string; onChoose: (path: string) => void }) {
	const connected = useConnectedHosts();
	const [isBrowsing, setIsBrowsing] = useState(false);
	const choose = async () => {
		if (hostId) return setIsBrowsing(true);
		const path = await aoBridge.app.chooseDirectory({ title });
		if (path) onChoose(path);
	};
	const picker = hostId && isBrowsing ? (
		<RemoteDirectoryPicker
			connected={connected.includes(hostId)}
			hostId={hostId}
			hostLabel={labelForHost(hostId) ?? hostId}
			initialPath={initialPath}
			onChoose={(path) => {
				setIsBrowsing(false);
				onChoose(path);
			}}
			onClose={() => setIsBrowsing(false)}
		/>
	) : null;
	return { choose, picker };
}
