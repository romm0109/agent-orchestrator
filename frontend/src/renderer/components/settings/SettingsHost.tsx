import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useConnectedHosts } from "../../hooks/useHostConnection";
import { labelForHost } from "../../lib/host-clients";
import { LOCAL_HOST } from "../../lib/hosts";
import { SettingsOptionMenu } from "./SettingsOptionMenu";

/** Which computer a settings page is about. The menu shows only when there is another one. */
export function useSettingsHost(initial?: string) {
	const { t } = useTranslation();
	const connected = useConnectedHosts();
	const [picked, setPicked] = useState(initial ?? LOCAL_HOST);
	useEffect(() => setPicked(initial ?? LOCAL_HOST), [initial]);
	const isOffline = picked !== LOCAL_HOST && !connected.includes(picked);
	const options = [
		{ value: LOCAL_HOST, label: t("settings.harness.thisComputer") },
		...connected.map((id) => ({ value: id, label: labelForHost(id) ?? id, group: t("remote.hosts") })),
		...(isOffline ? [{ value: picked, label: t("remote.hostLabel", { hostId: picked }), group: t("remote.hosts") }] : []),
	];
	return {
		hostId: picked === LOCAL_HOST ? undefined : picked,
		isOffline,
		menu: options.length > 1
			? <SettingsOptionMenu aria-label={t("settings.harness.runsOn")} onChange={setPicked} options={options} triggerClassName="w-fit max-w-60 shrink-0" value={picked} />
			: null,
	};
}

export function SettingsHostOffline() {
	const { t } = useTranslation();
	return <div className="settings-row-bar text-caption text-error" role="alert">{t("remote.hostOffline")}</div>;
}
