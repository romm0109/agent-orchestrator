import type { TFunction } from "i18next";
import type { LocalProblem, LocalService, LocalSource, LocalStep } from "../../hooks/useLocalServices";

/** A folder with the home folder shortened to ~. */
export function shortFolder(folder: string): string {
	return folder.replace(/^(?:\/(?:Users|home)\/[^/]+|[A-Za-z]:\\Users\\[^\\]+)(?=[/\\]|$)/, "~");
}

/** What a folder holds, in the words the picker uses. */
export function sourceName(source: LocalSource | undefined, t: TFunction): string {
	if (source?.sessionId) return source.title || source.sessionId;
	return source?.branch || source?.commit?.slice(0, 7) || t("services.unknownCode");
}

export function problemTitle(problem: LocalProblem, t: TFunction): string {
	if (problem.code === "not_answering") return t("services.problem.notAnswering");
	if (problem.code === "switch_failed") return t("services.problem.notSwitched");
	return problem.later ? t("services.problem.stoppedLater") : t("services.problem.didNotStart");
}

export function problemReason(problem: LocalProblem, service: LocalService | undefined, t: TFunction): string {
	const detail = problem.detail ?? "";
	switch (problem.code) {
		case "address_taken":
			return t("services.reason.addressTaken", { port: detail || service?.port });
		case "package_missing":
			return detail ? t("services.reason.packageMissing", { name: detail }) : t("services.reason.aPackageMissing");
		case "file_missing":
			return t("services.reason.fileMissing", { name: detail });
		case "setting_missing":
			return t("services.reason.settingMissing", { name: detail });
		case "command_missing":
			return t("services.reason.commandMissing", { name: detail });
		case "not_answering":
			return t("services.reason.notAnswering", { address: `localhost:${service?.port ?? ""}${service?.readyPath ?? ""}` });
		case "install_failed":
			return t("services.reason.installFailed");
		case "switch_failed":
			return detail ? t("services.reason.switchFailedWith", { detail }) : t("services.reason.switchFailed");
		case "not_stopped":
			return t("services.reason.notStopped");
		case "start_failed":
			return detail ? t("services.reason.startFailedWith", { detail }) : t("services.reason.startFailed");
		default:
			return problem.exitCode === undefined ? t("services.reason.ended") : t("services.reason.endedWith", { code: problem.exitCode });
	}
}

export function stepName(step: LocalStep, to: LocalSource | undefined, t: TFunction): string {
	switch (step.kind) {
		case "check":
			return t("services.step.check");
		case "stop":
			return t("services.step.stop");
		case "switch":
			return t("services.step.switch", { target: sourceName(to, t) });
		case "install":
			return step.state === "skipped" ? t("services.step.installSkipped") : t("services.step.install");
		case "start":
			return t("services.step.start", { name: step.name });
		case "answer":
			return t("services.step.answer");
	}
}
