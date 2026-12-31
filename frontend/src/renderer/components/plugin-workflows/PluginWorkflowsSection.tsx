import { InspectorSection } from "@aoagents/product-ui";
import { useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Check, ChevronRight, Circle, CircleAlert, Loader2, MessageSquareDot, RotateCcw, X } from "@/components/app-icons";
import { useAnswerPluginQuestion, usePluginWorkflows, useRetryPluginWorkflow, type PluginStep, type PluginWorkflow } from "../../hooks/usePluginWorkflows";
import type { MessageKey } from "../../i18n";
import { stripAnsi } from "../../lib/ansi";
import { formatTimeCompact } from "../../lib/format-time";
import { cn } from "../../lib/utils";
import type { WorkspaceSession } from "../../types/workspace";
import { CopyButton } from "../chat/CopyButton";
import { Button } from "../ui/button";
import { Pressable } from "../ui/pressable";

const SHOWN_AT_FIRST = 3;

const EVENTS: Record<string, MessageKey> = {
	"worker.started": "pluginWorkflow.event.workerStarted",
	"worker.finished": "pluginWorkflow.event.workerFinished",
	"worker.needsInput": "pluginWorkflow.event.workerNeedsInput",
	"pr.opened": "pluginWorkflow.event.prOpened",
	"pr.updated": "pluginWorkflow.event.prUpdated",
	"pr.merged": "pluginWorkflow.event.prMerged",
	"ci.failed": "pluginWorkflow.event.ciFailed",
	"ci.passed": "pluginWorkflow.event.ciPassed",
	"review.finished": "pluginWorkflow.event.reviewFinished",
};

type Status = PluginWorkflow["state"] | PluginStep["state"] | "commandFailed";

const STATUS: Record<Status, MessageKey> = {
	open: "pluginWorkflow.state.running",
	running: "pluginWorkflow.state.running",
	waiting: "pluginWorkflow.state.waiting",
	passed: "pluginWorkflow.state.passed",
	done: "pluginWorkflow.state.done",
	sent_back: "pluginWorkflow.state.sentBack",
	failed: "pluginWorkflow.state.failed",
	cancelled: "pluginWorkflow.state.cancelled",
	stopped: "pluginWorkflow.state.stopped",
	commandFailed: "pluginWorkflow.state.commandFailed",
};

const VERDICTS = {
	approved: "inspector.review.approved",
	changes_requested: "inspector.review.changesRequested",
} as const;

function StatusIcon({ status }: { status: Status }) {
	const className = "size-icon-sm shrink-0";
	switch (status) {
		case "open":
		case "running":
			return <Loader2 aria-hidden="true" className={cn(className, "animate-spin text-status-working")} />;
		case "waiting":
			return <MessageSquareDot aria-hidden="true" className={cn(className, "text-warning")} />;
		case "passed":
		case "done":
			return <Check aria-hidden="true" className={cn(className, "text-success")} />;
		case "sent_back":
			return <RotateCcw aria-hidden="true" className={cn(className, "text-warning")} />;
		case "commandFailed":
			return <X aria-hidden="true" className={cn(className, "text-error")} />;
		case "failed":
			return <CircleAlert aria-hidden="true" className={cn(className, "text-error")} />;
		default:
			return <Circle aria-hidden="true" className={cn(className, "text-passive")} />;
	}
}

const waitingStep = (workflow: PluginWorkflow) => (workflow.state === "open" ? workflow.steps.find((step) => step.state === "waiting") : undefined);
const workflowStatus = (workflow: PluginWorkflow): Status => (waitingStep(workflow) ? "waiting" : workflow.state);

function RowToggle({ children, controls, onToggle, open }: { children: ReactNode; controls: string; onToggle: () => void; open: boolean }) {
	return (
		<Pressable aria-controls={controls} aria-expanded={open} className="group/row flex min-h-8 w-full items-center gap-2 px-2.5 py-1 text-left hover:bg-interactive-hover" onClick={onToggle}>
			{children}
			<ChevronRight aria-hidden="true" className={cn("size-icon-xs shrink-0 text-passive transition-transform group-hover/row:text-muted-foreground", open && "rotate-90")} />
		</Pressable>
	);
}

function Question({ hostId, sessionId, step, workflowId }: { hostId?: string; sessionId: string; step: PluginStep; workflowId: string }) {
	const { t } = useTranslation();
	const answer = useAnswerPluginQuestion(sessionId, hostId);
	return (
		<div aria-label={t("pluginWorkflow.question")} className="flex flex-col gap-2 border-t border-border px-2.5 py-2.5" role="group">
			<p className="m-0 whitespace-pre-wrap break-words text-control text-foreground select-text">{step.question}</p>
			<div className="flex flex-wrap gap-1.5">
				{step.options?.map((option) => (
					<Button
						className="max-w-full"
						disabled={answer.isPending}
						key={option}
						loading={answer.isPending && answer.variables.answer === option}
						onClick={() => answer.mutate({ workflowId, step: step.name, answer: option })}
						size="sm"
						type="button"
						variant="secondary"
					>
						<span className="truncate">{option}</span>
					</Button>
				))}
			</div>
			{answer.error ? <p className="m-0 text-xs text-error" role="alert">{answer.error.message}</p> : null}
		</div>
	);
}

function StepDetails({ step }: { step: PluginStep }) {
	const { t } = useTranslation();
	const text = step.kind === "run" ? stripAnsi(step.output ?? "").trimEnd() : step.kind === "ask" ? step.question : step.kind === "review" ? step.review : step.message;
	return (
		<>
			{step.command ? <p className="m-0 break-words px-1 font-mono text-caption text-muted-foreground select-text">{step.command}</p> : null}
			{step.reviewer ? <p className="m-0 break-words px-1 text-caption text-muted-foreground">{t("pluginWorkflow.reviewer", { name: step.reviewer })}</p> : null}
			{step.commandFailed ? <p className="m-0 px-1 text-caption text-muted-foreground">{t("scriptRun.exitCode", { code: step.exitCode })}</p> : null}
			{step.error ? <p className="m-0 whitespace-pre-wrap break-words px-1 text-xs text-error select-text">{step.error}</p> : null}
			{text ? (
				<div className="relative">
					<pre aria-label={t("pluginWorkflow.outputLabel", { step: step.name })} className="scrollbar-none m-0 max-h-60 cursor-text overflow-auto whitespace-pre-wrap break-words border border-border bg-background py-2 pl-2.5 pr-9 font-mono text-caption leading-relaxed text-muted-foreground select-text" tabIndex={0}>
						{text}
					</pre>
					<CopyButton className="absolute right-1 top-1" compact copiedLabel={t("scriptRun.copied")} label={t("scriptRun.copyOutput")} size="icon-xs" text={text} />
				</div>
			) : step.kind === "run" && step.state === "done" ? (
				<p className="m-0 px-1 text-caption text-muted-foreground">{t("scriptRun.noOutput")}</p>
			) : null}
		</>
	);
}

function StepRow({ step }: { step: PluginStep }) {
	const { t } = useTranslation();
	const id = useId();
	const [open, setOpen] = useState(false);
	const status: Status = step.commandFailed ? "commandFailed" : step.state;
	const label = (
		<>
			<StatusIcon status={status} />
			<span className="min-w-0 flex-1 truncate text-xs text-foreground" title={step.name}>{step.name}</span>
			<span className="max-w-1/2 shrink-0 truncate text-caption text-muted-foreground">{step.answer || t(step.verdict ? VERDICTS[step.verdict] : STATUS[status])}</span>
		</>
	);
	if (step.state === "waiting" || !(step.command || step.question || step.message || step.review || step.reviewer || step.error)) {
		return <li className="flex min-h-8 items-center gap-2 py-1 pl-2.5 pr-7.5">{label}</li>;
	}
	return (
		<li>
			<RowToggle controls={id} onToggle={() => setOpen(!open)} open={open}>{label}</RowToggle>
			{open ? <div className="flex flex-col gap-1.5 px-2.5 pb-2.5 pt-0.5" id={id}><StepDetails step={step} /></div> : null}
		</li>
	);
}

function WorkflowCard({ hostId, latest, sessionId, workflow }: { hostId?: string; latest: boolean; sessionId: string; workflow: PluginWorkflow }) {
	const { t } = useTranslation();
	const id = useId();
	const retry = useRetryPluginWorkflow(sessionId, hostId);
	const [toggled, setToggled] = useState<boolean>();
	const status = workflowStatus(workflow);
	const question = waitingStep(workflow);
	const open = toggled ?? (workflow.state === "open" || (latest && workflow.state !== "passed" && workflow.state !== "cancelled"));
	const event = EVENTS[workflow.event];
	return (
		<section aria-label={workflow.pluginName} className={cn("flex min-w-0 flex-col overflow-hidden rounded-md border bg-surface/60", workflow.state === "failed" ? "border-error/40" : "border-border")} data-testid="plugin-workflow">
			<RowToggle controls={id} onToggle={() => setToggled(!open)} open={open}>
				<StatusIcon status={status} />
				<span className="flex min-w-0 flex-1 flex-col py-0.5">
					<span className="truncate text-xs font-medium text-foreground">{workflow.pluginName}</span>
					<span className="truncate text-caption text-muted-foreground">{t(STATUS[status])}{event ? ` · ${t(event)}` : ""}</span>
				</span>
				<time className="shrink-0 text-caption tabular-nums text-muted-foreground" dateTime={workflow.createdAt}>{formatTimeCompact(workflow.createdAt)}</time>
			</RowToggle>
			{open ? (
				<div id={id}>
					{workflow.reason ? (
						<p className={cn("m-0 whitespace-pre-wrap break-words border-t border-border px-2.5 py-2 text-xs select-text", workflow.state === "failed" ? "text-error" : "text-muted-foreground")}>
							{workflow.reason}
						</p>
					) : null}
					{workflow.steps.length > 0 ? (
						<ol className="m-0 flex list-none flex-col divide-y divide-border border-t border-border p-0">
							{workflow.steps.map((step) => <StepRow key={step.name} step={step} />)}
						</ol>
					) : null}
				</div>
			) : null}
			{question ? <Question hostId={hostId} sessionId={sessionId} step={question} workflowId={workflow.id} /> : null}
			{workflow.state === "failed" && open ? (
				<div className="flex flex-col items-start gap-1.5 border-t border-border px-2.5 py-2">
					<Button loading={retry.isPending} onClick={() => retry.mutate(workflow.id)} size="sm" type="button" variant="secondary">{t("notify.retry")}</Button>
					{retry.error ? <p className="m-0 text-xs text-error" role="alert">{retry.error.message}</p> : null}
				</div>
			) : null}
		</section>
	);
}

/** What plugins did for a worker: each workflow with its steps, their output and any question that waits. */
export function PluginWorkflowsSection({ session, hostId = session.hostId }: { session: WorkspaceSession; hostId?: string }) {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const workflows = usePluginWorkflows(session.id, !session.cloud, hostId).data ?? [];
	if (workflows.length === 0) return null;
	const shown = all ? workflows : workflows.filter((workflow, index) => index < SHOWN_AT_FIRST || workflow.state === "open");
	return (
		<InspectorSection surface={false} title={t("pluginWorkflow.title")}>
			<div className="flex flex-col gap-1.5">
				{shown.map((workflow) => (
					<WorkflowCard hostId={hostId} key={workflow.id} latest={workflows.find((other) => other.pluginId === workflow.pluginId) === workflow} sessionId={session.id} workflow={workflow} />
				))}
				{shown.length < workflows.length ? (
					<Button className="self-start" onClick={() => setAll(true)} size="sm" type="button" variant="quiet">{t("pluginWorkflow.showEarlier")}</Button>
				) : null}
			</div>
		</InspectorSection>
	);
}
