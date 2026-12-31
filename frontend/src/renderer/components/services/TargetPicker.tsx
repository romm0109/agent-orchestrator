import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, GitBranch, Undo2 } from "@/components/app-icons";
import { useLocalServiceTargets, type LocalSource, type LocalTarget, type RunLocalServices } from "../../hooks/useLocalServices";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "../ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover";
import { sourceName } from "./service-text";

export type PickedTarget = { source: LocalSource; request: RunLocalServices };

/** Chooses the code to run: a worker's task, a branch, or what the folder had before. */
export function TargetPicker({
	projectId,
	hostId,
	value,
	placeholder,
	label,
	folder,
	home,
	disabled,
	onPick,
}: {
	projectId: string;
	hostId?: string;
	value?: LocalSource;
	placeholder?: string;
	label: string;
	/** Lists only what this folder has. */
	folder?: string;
	/** What the folder had before a switch. */
	home?: LocalSource;
	disabled?: boolean;
	onPick: (picked: PickedTarget) => void;
}) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const targets = useLocalServiceTargets(projectId, open, hostId);
	const [tasks, branches] = useMemo(() => {
		const has = (target: LocalTarget) => folder === undefined || target.folders.includes(folder);
		return [(targets.data?.tasks ?? []).filter(has), (targets.data?.branches ?? []).filter(has)];
	}, [targets.data, folder]);
	const pick = (picked: PickedTarget) => {
		setOpen(false);
		onPick(picked);
	};
	return (
		<Popover open={open} onOpenChange={setOpen}>
			<PopoverTrigger asChild>
				<Button aria-label={label} className="min-w-0 max-w-full shrink" disabled={disabled} size="sm" variant="secondary">
					<span className={cn("min-w-0 truncate", !value && "text-muted-foreground")}>{value ? sourceName(value, t) : placeholder}</span>
					<ChevronDown aria-hidden="true" className="size-icon-sm text-muted-foreground" />
				</Button>
			</PopoverTrigger>
			<PopoverContent align="start" className="w-72 overflow-hidden">
				<div className="**:[[cmdk-group-heading]]:px-3 **:[[cmdk-group-heading]]:pt-2 **:[[cmdk-group-heading]]:pb-1 **:[[cmdk-group-heading]]:text-caption **:[[cmdk-group-heading]]:text-muted-foreground">
				<Command loop>
					<CommandInput placeholder={t("services.pick.search")} />
					<CommandList className="max-h-64">
						{targets.data ? <CommandEmpty>{t("services.pick.nothing")}</CommandEmpty> : null}
						{targets.isPending ? <p className="px-3 py-3 text-xs text-muted-foreground">{t("services.pick.loading")}</p> : null}
						{targets.isError ? <p className="px-3 py-3 text-xs text-destructive">{targets.error.message}</p> : null}
						{home ? (
							<CommandGroup>
								<CommandItem value={`home ${sourceName(home, t)}`} onSelect={() => pick({ source: home, request: { target: "home" } })}>
									<Undo2 aria-hidden="true" />
									<span className="min-w-0 flex-1 truncate">{t("services.pick.home", { branch: sourceName(home, t) })}</span>
								</CommandItem>
							</CommandGroup>
						) : null}
						{tasks.length > 0 ? (
							<CommandGroup heading={t("services.pick.tasks")}>
								{tasks.map((task) => (
									<CommandItem
														key={task.sessionId}
										keywords={[task.title ?? "", task.branch ?? ""]}
										value={`task ${task.sessionId}`}
										onSelect={() => pick({ source: task, request: { target: "task", sessionId: task.sessionId } })}
									>
										<span className="min-w-0 flex-1 truncate">{sourceName(task, t)}</span>
									</CommandItem>
								))}
							</CommandGroup>
						) : null}
						{branches.length > 0 ? (
							<CommandGroup heading={t("services.pick.branches")}>
								{branches.map((branch) => (
									<CommandItem
														key={branch.branch}
										value={`branch ${branch.branch}`}
										onSelect={() => pick({ source: branch, request: { target: "branch", branch: branch.branch } })}
									>
										<GitBranch aria-hidden="true" />
										<span className="min-w-0 flex-1 truncate">{branch.branch}</span>
									</CommandItem>
								))}
							</CommandGroup>
						) : null}
					</CommandList>
				</Command>
				</div>
			</PopoverContent>
		</Popover>
	);
}
