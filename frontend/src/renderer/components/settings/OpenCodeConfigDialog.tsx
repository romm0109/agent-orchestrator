import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { openCodeConfigApi, reloadOpenCodeModels } from "../../hooks/useServerConnections";
import { apiErrorCode, apiErrorDetails } from "../../lib/api-client";
import { Button } from "../ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../ui/dialog";
import { Textarea } from "../ui/textarea";

const configKey = (hostId?: string) => ["opencode-config", hostId ?? "local"] as const;

export function OpenCodeConfigDialog({ hostId, label, onClose }: { hostId?: string; label?: string; onClose: () => void }) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const api = openCodeConfigApi(hostId);
	const field = useRef<HTMLTextAreaElement>(null);
	const file = useQuery({ queryKey: configKey(hostId), queryFn: api.read, staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false });
	const [edited, setEdited] = useState<string | null>(null);
	const content = edited ?? file.data?.content ?? "";

	const showLine = (line: number) => {
		const before = content.split("\n").slice(0, line - 1).join("\n").length + (line > 1 ? 1 : 0);
		const end = content.indexOf("\n", before);
		field.current?.focus();
		field.current?.setSelectionRange(before, end < 0 ? content.length : end);
	};
	const save = useMutation({
		mutationFn: () => api.save({ content, revision: file.data?.revision ?? "" }),
		onSuccess: (saved) => {
			queryClient.setQueryData(configKey(hostId), saved);
			setEdited(null);
			void reloadOpenCodeModels(queryClient, hostId);
		},
		onError: (error) => {
			const line = apiErrorDetails(error.cause)?.line;
			if (typeof line === "number") showLine(line);
		},
	});
	const changedElsewhere = save.error && apiErrorCode(save.error.cause) === "CONFIG_CHANGED";
	const changed = edited !== null && edited !== file.data?.content;
	const ignored = save.data?.ignored ?? [];

	return (
		<Dialog open onOpenChange={(open) => { if (!open && !save.isPending && !changed) onClose(); }}>
			<DialogContent className="max-h-11/12 max-w-3xl" showCloseButton={false}>
				<DialogHeader>
					<DialogTitle>{label ? t("openCodeConfig.titleHost", { host: label }) : t("openCodeConfig.title")}</DialogTitle>
					<DialogDescription>{t("openCodeConfig.description")}</DialogDescription>
				</DialogHeader>
				{file.data ? <p className="truncate font-mono text-caption text-settings-muted">{file.data.path}</p> : null}
				<div className="min-h-0 flex-1 font-mono">
					<Textarea
						aria-label={t("openCodeConfig.title")}
						autoCapitalize="none"
						className="h-full resize-none"
						disabled={!file.data || save.isPending}
						onChange={(event) => {
							setEdited(event.target.value);
							if (!save.isIdle) save.reset();
						}}
						placeholder={file.isPending ? t("common.loading") : undefined}
						ref={field}
						rows={22}
						spellCheck={false}
						value={content}
						wrap="off"
					/>
				</div>
				{file.error ? <p role="alert" className="text-caption leading-4 text-error">{file.error.message}</p> : null}
				{save.error ? <p role="alert" className="text-caption leading-4 text-error">{changedElsewhere ? t("openCodeConfig.changedElsewhere") : save.error.message}</p> : null}
				{save.isSuccess ? (
					<p role="status" className="text-caption leading-4 text-settings-muted">
						{t("openCodeConfig.saved")}
						{ignored.length > 0 ? <span className="mt-1 block text-warning">{t("openCodeConfig.ignored", { settings: ignored.join(", ") })}</span> : null}
					</p>
				) : null}
				<div className="flex justify-end gap-2">
					{changedElsewhere ? (
						<Button
							type="button"
							variant="secondary"
							onClick={() => {
								save.reset();
								setEdited(null);
								void file.refetch();
							}}
						>
							{t("openCodeConfig.reload")}
						</Button>
					) : null}
					<Button type="button" variant="secondary" disabled={save.isPending} onClick={onClose}>{t(changed ? "confirm.cancel" : "common.close")}</Button>
					<Button type="button" variant="primary" loading={save.isPending} loadingLabel={t("openCodeConfig.checking")} disabled={!changed} onClick={() => save.mutate()}>{t("connections.save")}</Button>
				</div>
			</DialogContent>
		</Dialog>
	);
}
