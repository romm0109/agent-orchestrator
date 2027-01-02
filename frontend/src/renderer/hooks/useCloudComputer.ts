import { useSyncExternalStore } from "react";
import { savedRemoteHosts, subscribeSavedRemoteHosts, type SavedRemoteHost } from "../lib/saved-remote-hosts";
import { useUiStore } from "../stores/ui-store";

/** The paired computer that is this person's Cloud, and whether everything new runs there. */
export function useCloudComputer(): { host?: SavedRemoteHost; everythingOnCloud: boolean } {
	const hosts = useSyncExternalStore(subscribeSavedRemoteHosts, savedRemoteHosts, savedRemoteHosts);
	const enabled = useUiStore((state) => state.remoteHosts);
	const everythingOnCloud = useUiStore((state) => state.everythingOnCloud);
	const chosen = useUiStore((state) => state.cloudComputerId);
	const host = enabled ? hosts.find((item) => item.hostId === chosen) ?? hosts[0] : undefined;
	return { host, everythingOnCloud: Boolean(host) && everythingOnCloud };
}
