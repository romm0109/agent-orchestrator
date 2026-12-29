import { useTranslation } from "react-i18next";
import type { LocalNeed, LocalSource } from "../../hooks/useLocalServices";
import { Button } from "../ui/button";
import { LogLines } from "./ServiceCard";
import { shortFolder, sourceName } from "./service-text";

/** What the user has to agree to before a switch or a start. Nothing has changed yet. */
export function NeedsPrompt({
	needs,
	target,
	busy,
	onAgree,
	onDecline,
}: {
	needs: LocalNeed[];
	/** What should run. Absent when the services only start. */
	target?: LocalSource;
	busy: boolean;
	onAgree: () => void;
	onDecline: () => void;
}) {
	const { t } = useTranslation();
	const kinds = new Set(needs.map((need) => need.kind));
	const agree = kinds.size > 1 ? "services.need.continue" : kinds.has("unfinished") ? "services.need.putAside" : kinds.has("worker") ? "services.need.switchAnyway" : kinds.has("allow") ? "services.need.allow" : "services.need.stopAndStart";
	return (
		<div className="flex flex-col gap-3 rounded-lg bg-secondary p-3 text-xs" role="alert">
			{needs.map((need) => (
				<div className="flex flex-col gap-1.5" key={`${need.kind}:${need.folder}:${need.serviceId ?? ""}`}>
					{need.kind === "unfinished" ? (
						<>
							<p className="font-medium text-foreground">{t("services.need.unfinishedTitle", { count: need.totalFiles ?? need.files?.length ?? 0 })}</p>
							<p className="text-muted-foreground">
								<span className="font-mono text-caption">{shortFolder(need.folder)}</span>, {sourceName(need.now, t)}
							</p>
							{need.files?.length ? <LogLines lines={need.files} /> : null}
							<p className="text-foreground">{t("services.need.unfinishedBody")}</p>
						</>
					) : need.kind === "worker" ? (
						<>
							<p className="font-medium text-foreground">{t("services.need.workerTitle", { worker: need.workers?.map((worker) => sourceName(worker, t)).join(", ") })}</p>
							<p className="font-mono text-caption text-muted-foreground">{shortFolder(need.folder)}</p>
							<p className="text-foreground">{t("services.need.workerBody")}</p>
						</>
					) : need.kind === "allow" ? (
						<>
							<p className="font-medium text-foreground">{t("services.need.allowTitle", { name: need.serviceName })}</p>
							<p className="font-mono text-caption text-muted-foreground">{shortFolder(need.folder)}</p>
							<LogLines lines={need.commands ?? []} />
						</>
					) : (
						<>
							<p className="font-medium text-foreground">{t("services.need.addressTitle", { port: need.outside?.port })}</p>
							<p className="text-foreground">
								{need.outside?.serviceName
									? t("services.usedBy", { name: need.outside.serviceName })
									: need.outside?.folder
										? t("services.startedOutsideFrom", { folder: shortFolder(need.outside.folder), branch: sourceName(need.outside.source, t) })
										: t("services.startedOutside")}
							</p>
							{need.outside?.canStop === false ? <p className="text-caution">{t("services.need.cannotStop")}</p> : null}
						</>
					)}
				</div>
			))}
			{kinds.has("allow") ? <p className="text-foreground">{t("services.need.allowBody")}</p> : null}
			<div className="flex flex-wrap items-center gap-2">
				{needs.some((need) => need.outside?.canStop === false) ? null : (
					<Button loading={busy} size="sm" onClick={onAgree}>
						{t(agree)}
					</Button>
				)}
				<Button disabled={busy} size="sm" variant="secondary" onClick={onDecline}>
					{target && kinds.has("unfinished") ? t("services.need.stay") : t("services.need.no")}
				</Button>
			</div>
		</div>
	);
}
