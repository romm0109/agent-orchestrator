import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type ServerConnections, type ServerConnectionsCheck, reloadOpenCodeModels, serverConnectionsApi } from "../../hooks/useServerConnections";
import type { MessageKey } from "../../i18n/messages";
import { connectedHost } from "../../lib/host-clients";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../ui/dialog";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Switch } from "../ui/switch";
import { SettingsOptionMenu } from "./SettingsOptionMenu";

const problems: Record<string, MessageKey> = {
	bad_address: "connections.problem.badAddress",
	key_needed: "connections.problem.keyNeeded",
	refused: "connections.problem.refused",
	unreachable: "connections.problem.unreachable",
	untrusted_certificate: "connections.problem.certificate",
	unexpected_answer: "connections.problem.answer",
	model_cannot_work: "connections.problem.model",
};

function Group({ title, hint, problem, children }: { title: string; hint?: string; problem?: string; children: ReactNode }) {
	const { t } = useTranslation();
	return (
		<fieldset className="flex min-w-0 flex-col gap-2">
			<legend className="mb-2 text-sm leading-none font-medium">{title}</legend>
			{children}
			{hint ? <p className="text-caption leading-4 text-settings-muted">{hint}</p> : null}
			{problem ? <p role="alert" className="text-caption leading-4 text-error">{t(problems[problem] ?? "connections.problem.answer")}</p> : null}
		</fieldset>
	);
}

/** The server's address is plain http, so the network in between can read what is sent. */
function sendsInTheOpen(hostId: string): boolean {
	const address = connectedHost(hostId)?.url;
	if (!address) return false;
	const { protocol, hostname } = new URL(address);
	return protocol === "http:" && !["localhost", "127.0.0.1", "[::1]"].includes(hostname);
}

export function ServerConnectionsDialog({ hostId, label, current, onClose }: { hostId: string; label: string; current: ServerConnections; onClose: () => void }) {
	const { t } = useTranslation();
	const ids = useId();
	const queryClient = useQueryClient();
	const api = serverConnectionsApi(hostId);
	const [form, setForm] = useState({
		gitlabAddress: current.gitlabAddress || "gitlab.com",
		gitlabToken: "",
		aiAddress: current.aiAddress,
		aiKey: "",
		npmRegistry: current.npmRegistry,
		npmToken: "",
		skipCertificateChecks: current.skipCertificateChecks,
	});
	const [choice, setChoice] = useState({ model: current.model, gitName: current.gitName, gitEmail: current.gitEmail });
	const [checked, setChecked] = useState<ServerConnectionsCheck | null>(null);
	const modelFails = checked?.aiProblem === "model_cannot_work";
	const works = checked !== null && !checked.gitlabProblem && (modelFails || !checked.aiProblem) && !checked.npmProblem;
	const certificate = [checked?.gitlabProblem, checked?.aiProblem, checked?.npmProblem].includes("untrusted_certificate");

	const rest = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (works) rest.current?.scrollIntoView?.({ block: "end" });
	}, [works]);

	const change = (next: Partial<typeof form>) => {
		setForm((before) => ({ ...before, ...next }));
		setChecked(null);
	};
	const check = useMutation({
		mutationFn: () => api.check(form),
		onSuccess: (result) => {
			setChecked(result);
			setChoice((before) => ({
				model: result.models.includes(before.model) ? before.model : result.models.length === 1 ? result.models[0] : "",
				gitName: before.gitName || result.gitName || "",
				gitEmail: before.gitEmail || result.gitEmail || "",
			}));
		},
	});
	const save = useMutation({
		mutationFn: async () => {
			const result = await api.save({ ...form, ...choice });
			if (result.saved) await api.restarted();
			return result;
		},
		onSuccess: (result) => {
			if (!result.saved) return setChecked(result);
			void queryClient.invalidateQueries();
			void reloadOpenCodeModels(queryClient, hostId);
			onClose();
		},
	});
	const busy = check.isPending || save.isPending;
	const error = check.error ?? save.error;

	const text = (name: "gitlabAddress" | "aiAddress" | "npmRegistry", title: string, placeholder: string) => (
		<div className="flex flex-col gap-1.5">
			<Label htmlFor={`${ids}-${name}`}>{title}</Label>
			<Input id={`${ids}-${name}`} autoCapitalize="none" autoComplete="off" disabled={busy} inputMode="url" placeholder={placeholder} spellCheck={false} value={form[name]} onChange={(event) => change({ [name]: event.target.value })} />
		</div>
	);
	const secret = (name: "gitlabToken" | "aiKey" | "npmToken", title: string, saved: boolean) => (
		<div className="flex flex-col gap-1.5">
			<Label htmlFor={`${ids}-${name}`}>{title}</Label>
			<Input id={`${ids}-${name}`} autoComplete="off" disabled={busy} placeholder={saved ? t("connections.keepSaved") : undefined} type="password" value={form[name]} onChange={(event) => change({ [name]: event.target.value })} />
		</div>
	);

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
			<DialogContent className="max-h-11/12" showCloseButton={false}>
				<DialogHeader>
					<DialogTitle>{t("connections.title", { host: label })}</DialogTitle>
					<DialogDescription>{t("connections.description")}</DialogDescription>
				</DialogHeader>
				<form
					className="flex min-h-0 flex-col gap-4"
					onSubmit={(event) => {
						event.preventDefault();
						event.stopPropagation();
						if (busy) return;
						if (works) save.mutate();
						else check.mutate();
					}}
				>
					<div className="settings-thin-scrollbar -mx-1 grid auto-rows-max grid-cols-1 content-start gap-5 overflow-y-auto px-1">
						{sendsInTheOpen(hostId) ? <p className="text-caption leading-4 text-warning">{t("connections.notEncrypted")}</p> : null}
						<Group title={t("connections.gitlab")} hint={t("connections.gitlabHint")} problem={checked?.gitlabProblem}>
							{text("gitlabAddress", t("connections.address"), "gitlab.com")}
							{secret("gitlabToken", t("connections.token"), current.gitlabTokenSaved)}
						</Group>
						<Group title={t("connections.ai")} hint={t("connections.aiHint")} problem={modelFails ? undefined : checked?.aiProblem}>
							{text("aiAddress", t("connections.address"), "https://openrouter.ai/api/v1")}
							{secret("aiKey", t("connections.key"), current.aiKeySaved)}
						</Group>
						<Group title={t("connections.npm")} hint={t("connections.npmHint")} problem={checked?.npmProblem}>
							{text("npmRegistry", t("connections.address"), "https://registry.npmjs.org")}
							{form.npmRegistry.trim() ? secret("npmToken", t("connections.npmToken"), current.npmTokenSaved) : null}
						</Group>
						{certificate || form.skipCertificateChecks ? (
							<div className="flex items-start justify-between gap-3">
								<Label htmlFor={`${ids}-skip`} className="block">
									<span className="block">{t("connections.skipCertificates")}</span>
									<span className="mt-1 block text-pretty text-caption font-normal leading-4 text-settings-muted">{t("connections.skipCertificatesHint")}</span>
								</Label>
								<Switch id={`${ids}-skip`} checked={form.skipCertificateChecks} disabled={busy} onCheckedChange={(skipCertificateChecks) => change({ skipCertificateChecks })} />
							</div>
						) : null}
						{works ? (
							<div ref={rest}><Group title={t("connections.works")} hint={t("connections.restartHint")}>
								<div className="flex items-center justify-between gap-3">
									<span className="text-sm text-settings-label">{t("connections.model")}</span>
									<SettingsOptionMenu
										aria-label={t("connections.model")}
										disabled={busy}
										value={choice.model}
										placeholder={t("connections.chooseModel")}
										aria-invalid={modelFails}
										options={checked.models.map((model) => ({ value: model, label: model }))}
										onChange={(model) => {
											setChoice({ ...choice, model });
											setChecked({ ...checked, aiProblem: undefined });
										}}
										searchable={checked.models.length > 8}
									/>
								</div>
								{modelFails ? <p role="alert" className="text-caption leading-4 text-error">{t("connections.problem.model")}</p> : null}
								<p className="text-caption leading-4 text-settings-muted">{t("connections.modelHint")}</p>
								<div className="flex flex-col gap-1.5">
									<Label htmlFor={`${ids}-name`}>{t("connections.gitName")}</Label>
									<Input id={`${ids}-name`} disabled={busy} value={choice.gitName} onChange={(event) => setChoice({ ...choice, gitName: event.target.value })} />
								</div>
								<div className="flex flex-col gap-1.5">
									<Label htmlFor={`${ids}-email`}>{t("connections.gitEmail")}</Label>
									<Input id={`${ids}-email`} disabled={busy} type="email" value={choice.gitEmail} onChange={(event) => setChoice({ ...choice, gitEmail: event.target.value })} />
								</div>
							</Group></div>
						) : null}
						{error ? <p role="alert" className="text-caption leading-4 text-error">{error.message}</p> : null}
					</div>
					<div className="flex justify-end gap-2">
						<Button type="button" variant="secondary" disabled={busy} onClick={onClose}>{t("confirm.cancel")}</Button>
						<Button type="submit" variant="primary" loading={busy} loadingLabel={t(save.isPending ? "connections.restarting" : "connections.checking")} disabled={works && (modelFails || !choice.model || !choice.gitName.trim() || !choice.gitEmail.trim())}>
							{t(works ? "connections.save" : "connections.check")}
						</Button>
					</div>
				</form>
			</DialogContent>
		</Dialog>
	);
}
