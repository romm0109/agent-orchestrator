import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { MoreHorizontal, Pencil, Trash2 } from "@/components/app-icons";
import { reviewersApi, reviewersQueryRoot, type Reviewer } from "../../hooks/useReviewers";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "../ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "../ui/dropdown-menu";

export function ReviewerActions({ reviewer, hostId, onEdit }: { reviewer: Reviewer; hostId?: string; onEdit: () => void }) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const [confirming, setConfirming] = useState(false);
	const remove = useMutation({
		mutationFn: () => reviewersApi.remove(reviewer.id, hostId),
		onSuccess: () => {
			setConfirming(false);
			void queryClient.invalidateQueries({ queryKey: reviewersQueryRoot });
		},
	});
	return (
		<>
			<DropdownMenu>
				<DropdownMenuTrigger asChild>
					<Button type="button" variant="quiet" size="icon" className="shrink-0" aria-label={t("reviewers.actions", { name: reviewer.name })}>
						<MoreHorizontal className="size-icon-md" aria-hidden="true" />
					</Button>
				</DropdownMenuTrigger>
				<DropdownMenuContent align="end" className="min-w-40">
					<DropdownMenuItem onSelect={onEdit}>
						<Pencil aria-hidden="true" />
						{t("reviewers.edit")}
					</DropdownMenuItem>
					<DropdownMenuSeparator />
					<DropdownMenuItem variant="destructive" onSelect={() => setConfirming(true)}>
						<Trash2 aria-hidden="true" />
						{t("reviewers.delete")}
					</DropdownMenuItem>
				</DropdownMenuContent>
			</DropdownMenu>
			<ConfirmDialog
				open={confirming}
				title={t("reviewers.deleteTitle", { name: reviewer.name })}
				description={t(reviewer.projectId ? "reviewers.deleteProjectBody" : "reviewers.deleteGlobalBody")}
				confirmLabel={t("reviewers.delete")}
				destructive
				busy={remove.isPending}
				error={remove.error ? remove.error.message : null}
				onConfirm={() => remove.mutate()}
				onOpenChange={(open) => {
					setConfirming(open);
					if (!open) remove.reset();
				}}
			/>
		</>
	);
}
