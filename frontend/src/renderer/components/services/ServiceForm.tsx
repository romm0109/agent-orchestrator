import { useId, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { LocalService, LocalServiceConfig, LocalServicesApi } from "../../hooks/useLocalServices";
import { useChooseFolder } from "../../hooks/useChooseFolder";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { Label } from "../ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "../ui/select";
import { Textarea } from "../ui/textarea";

const EXAMPLES = { command: "npm run dev", path: "/health", env: "PAYMENTS_MODE=test" };

type Install = NonNullable<LocalServiceConfig["install"]>;

const envText = (env: LocalServiceConfig["env"]) =>
	Object.entries(env ?? {})
		.map(([name, value]) => `${name}=${value}`)
		.join("\n");

function parseEnv(text: string): Record<string, string> | undefined {
	const env: Record<string, string> = {};
	for (const line of text.split("\n")) {
		if (line.trim() === "" || line.trim().startsWith("#")) continue;
		const at = line.indexOf("=");
		if (at < 1) return undefined;
		env[line.slice(0, at).trim()] = line.slice(at + 1);
	}
	return env;
}

export function ServiceForm({ service, api, hostId, onDone, onCancel }: { service?: LocalService; api: LocalServicesApi; hostId?: string; onDone: () => void; onCancel: () => void }) {
	const { t } = useTranslation();
	const id = useId();
	const [name, setName] = useState(service?.name ?? "");
	const [folder, setFolder] = useState(service?.folder ?? "");
	const [command, setCommand] = useState(service?.command ?? "");
	const [install, setInstall] = useState<Install>(service?.install ?? "changed");
	const [installCommand, setInstallCommand] = useState(service?.installCommand ?? "");
	const [port, setPort] = useState(service?.port ? String(service.port) : "");
	const [readyPath, setReadyPath] = useState(service?.readyPath ?? "");
	const [readySeconds, setReadySeconds] = useState(service?.readySeconds ? String(service.readySeconds) : "");
	const [env, setEnv] = useState(envText(service?.env));
	const [saving, setSaving] = useState(false);
	const [error, setError] = useState<string>();
	const [removing, setRemoving] = useState(false);
	const runs = service !== undefined && service.state !== "stopped" && service.state !== "outside";

	const save = async (event: FormEvent) => {
		event.preventDefault();
		const settings = parseEnv(env);
		if (!settings) {
			setError(t("services.form.envWrong"));
			return;
		}
		setSaving(true);
		setError(undefined);
		const config: LocalServiceConfig = {
			name: name.trim(),
			folder: folder.trim(),
			command: command.trim(),
			install,
			installCommand: installCommand.trim() || undefined,
			port: Number(port) || undefined,
			readyPath: readyPath.trim() || undefined,
			readySeconds: Number(readySeconds) || undefined,
			env: settings,
		};
		try {
			if (!service) {
				await api.add(config);
			} else {
				await api.update(service.id, config);
				if (runs) await api.run({ serviceIds: [service.id], restart: true });
			}
			onDone();
		} catch (cause) {
			setError(cause instanceof Error ? cause.message : String(cause));
		} finally {
			setSaving(false);
		}
	};

	const remove = async () => {
		if (!service) return;
		setSaving(true);
		try {
			await api.remove(service.id);
			onDone();
		} catch (cause) {
			setError(cause instanceof Error ? cause.message : String(cause));
			setRemoving(false);
		} finally {
			setSaving(false);
		}
	};

	const folders = useChooseFolder({ hostId, title: t("services.form.chooseFolder"), initialPath: folder, onChoose: setFolder });

	const field = (key: string, label: string, control: ReactNode, hint?: string) => (
		<div className="flex flex-col gap-1.5">
			<Label htmlFor={`${id}-${key}`}>
				{label}
			</Label>
			{control}
			{hint ? <p className="text-caption text-muted-foreground">{hint}</p> : null}
		</div>
	);

	return (
		<>
			<form className="flex flex-col gap-3" onSubmit={(event) => void save(event)}>
				{field("name", t("services.form.name"), <Input autoFocus={!service} id={`${id}-name`} required value={name} onChange={(event) => setName(event.target.value)} />)}
				{field(
					"folder",
					t("services.form.folder"),
					<div className="flex items-center gap-2">
						<Input id={`${id}-folder`} required value={folder} onChange={(event) => setFolder(event.target.value)} />
						<Button size="default" type="button" variant="secondary" onClick={() => void folders.choose()}>
							{t("services.form.choose")}
						</Button>
					</div>,
				)}
				{field(
					"command",
					t("services.form.command"),
					<Input id={`${id}-command`} placeholder={EXAMPLES.command} required value={command} onChange={(event) => setCommand(event.target.value)} />,
				)}
				{field(
					"port",
					t("services.form.port"),
					<Input id={`${id}-port`} max={65535} min={1} placeholder="3000" type="number" value={port} onChange={(event) => setPort(event.target.value)} />,
					t("services.form.portHint"),
				)}
				{field(
					"install",
					t("services.form.install"),
					<Select value={install} onValueChange={(value) => setInstall(value as Install)}>
						<SelectTrigger className="w-full" id={`${id}-install`}>
							<SelectValue />
						</SelectTrigger>
						<SelectContent>
							<SelectItem value="changed">{t("services.form.installChanged")}</SelectItem>
							<SelectItem value="never">{t("services.form.installNever")}</SelectItem>
							<SelectItem value="always">{t("services.form.installAlways")}</SelectItem>
						</SelectContent>
					</Select>,
				)}
				{install === "never"
					? null
					: field(
							"installCommand",
							t("services.form.installCommand"),
							<Input id={`${id}-installCommand`} placeholder={t("services.form.installCommandAuto")} value={installCommand} onChange={(event) => setInstallCommand(event.target.value)} />,
						)}
				<div className="grid grid-cols-2 gap-3">
					{field(
						"readyPath",
						t("services.form.readyPath"),
						<Input id={`${id}-readyPath`} placeholder={EXAMPLES.path} value={readyPath} onChange={(event) => setReadyPath(event.target.value)} />,
					)}
					{field(
						"readySeconds",
						t("services.form.readySeconds"),
						<Input id={`${id}-readySeconds`} min={1} placeholder="60" type="number" value={readySeconds} onChange={(event) => setReadySeconds(event.target.value)} />,
					)}
				</div>
				{field(
					"env",
					t("services.form.env"),
					<Textarea id={`${id}-env`} placeholder={EXAMPLES.env} spellCheck={false} value={env} onChange={(event) => setEnv(event.target.value)} />,
					t("services.form.envHint"),
				)}
				{error ? (
					<p className="text-xs text-destructive" role="alert">
						{error}
					</p>
				) : null}
				<div className="flex flex-wrap items-center gap-2 pt-1">
					<Button loading={saving && !removing} loadingLabel={t("services.form.saving")} size="sm" type="submit">
						{!service ? t("services.form.add") : runs ? t("services.form.saveRestart") : t("services.form.save")}
					</Button>
					<Button size="sm" type="button" variant="secondary" onClick={onCancel}>
						{t("services.cancel")}
					</Button>
					{service ? (
						<Button className="ml-auto" size="sm" type="button" variant="destructive-ghost" onClick={() => setRemoving(true)}>
							{t("services.form.remove")}
						</Button>
					) : null}
				</div>
				<ConfirmDialog
					busy={saving && removing}
					confirmLabel={t("services.form.remove")}
					description={t("services.form.removeDescription")}
					destructive
					initialFocus="cancel"
					open={removing}
					title={t("services.form.removeTitle", { name: service?.name })}
					onConfirm={() => void remove()}
					onOpenChange={setRemoving}
				/>
			</form>
			{folders.picker}
		</>
	);
}
