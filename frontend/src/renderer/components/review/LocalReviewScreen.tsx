import { useMutation, useQueries, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { Check, ChevronLeft, ChevronRight, ExternalLink, Lock } from "@/components/app-icons";
import { formatFileAnnotationMessages, type FileAnnotationComment } from "../../../shared/file-annotations";
import { useLocalReview, useLocalReviewAction, type LocalReview, type LocalReviewComment, type LocalReviewedRepo } from "../../hooks/useLocalReview";
import { sessionWorkspaceCommitSelectionQueryOptions, type ReviewTarget, type WorkspaceFileSummary } from "../../hooks/useSessionWorkspaceFiles";
import { apiErrorMessage } from "../../lib/api-client";
import { apiErrorException } from "../../lib/api-error-exception";
import { threadExcerpt } from "../../lib/diff-threads";
import { ALL_COMMITS, annotationSource, sumChanges, viewedKey, workspaceSelectionKey, workspaceViewParams } from "../../lib/files-review-selection";
import { clientForSessionHost } from "../../lib/host-clients";
import { sessionUiKey } from "../../lib/hosts";
import { sessionReviewsQueryKey, type ReviewsResponse } from "../../lib/session-reviews";
import { cn } from "../../lib/utils";
import { statusLabel, statusTone } from "../../lib/workspace-file-status";
import { useLocalReviewStore, useOwnReviewComments, type OwnReviewComment } from "../../stores/local-review-store";
import { useReviewSentKeys, useReviewSentStore } from "../../stores/review-sent-store";
import { sortedPRs, type WorkspaceSession } from "../../types/workspace";
import { AgentAvatar } from "../AgentAvatar";
import { useViewedFiles, WorkspaceReviewPane, type ReviewLineCard } from "../diffs/WorkspaceReviewPane";
import { EmptyState } from "../EmptyState";
import { PRCommentBody } from "../PRComments";
import { gitActionMessage, useAgentGitAction } from "../SessionBranchSummary";
import { SessionFilesPopOut } from "../SessionFilesPopOut";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import { Pressable } from "../ui/pressable";
import { Tabs, TabsList, TabsTrigger } from "../ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip";
import { fileAnnotationKey, RetryButton, type ActiveFileAnnotationTarget, type FileAnnotationModel } from "../WorkspaceDiffView";
import { isOpenComment, isPublishing, localReviewText } from "./LocalReviewSummary";
import { BUILT_IN_REVIEWER, canRetryReviewer, retryReviews, reviewerName, reviewerStatus, RunReviewerMenu } from "./ReviewRounds";

type RepoReview = { change: LocalReviewedRepo; target: ReviewTarget; retry: () => void };
type JumpTarget = { url: string; path: string; line?: number; side?: "additions" | "deletions" };
type OpenBox = { target: ActiveFileAnnotationTarget; draft: string; editing?: string };

const repoName = (change: LocalReviewedRepo) => change.folder || change.repo;
const fileName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

export function LocalReviewScreen({ hostId, onClose, session, split }: { hostId?: string; onClose: () => void; session: WorkspaceSession; split: boolean }) {
	const { t } = useTranslation();
	return (
		<SessionFilesPopOut label={t("localReview.title")} onClose={onClose}>
			{(topbar) => <Screen hostId={hostId} onClose={onClose} session={session} split={split} topbar={topbar} />}
		</SessionFilesPopOut>
	);
}

function Screen({ hostId, onClose, session, split, topbar }: { hostId?: string; onClose: () => void; session: WorkspaceSession; split: boolean; topbar: HTMLElement }) {
	const { t } = useTranslation();
	const sessionKey = sessionUiKey(session.id, hostId);
	const { error, local, manifest, refreshing, retry, reviews } = useLocalReview(session, hostId);
	const [since, setSince] = useState(false);
	const [picked, setPicked] = useState<string>();
	const [jump, setJump] = useState<JumpTarget & { key: number }>();
	const jumps = useRef(0);
	const changes = useMemo(() => local?.changes ?? [], [local?.changes]);
	const canShowSince = changes.some((change) => change.reviewedSha);
	const repos = useRepoReviews(session.id, hostId, changes, since && canShowSince);
	const shown = repos.find(({ change }) => change.url === picked) ?? repos[0];
	const next = shown ? repos[repos.indexOf(shown) + 1] : undefined;
	const ownComments = useOwnReviewComments(sessionKey);
	const sentByHand = useReviewSentKeys(sessionKey);
	const comments = useMemo(() => (local?.comments ?? []).map((comment) =>
		comment.state === "not_sent" && sentByHand.has(comment.id) ? { ...comment, state: "sent" as const } : comment), [local?.comments, sentByHand]);
	const { annotation, edit } = useOwnCommentBoxes(sessionKey, shown);
	const send = useSendComments(session, hostId, changes);
	const goTo = (target: JumpTarget) => {
		setPicked(target.url);
		setJump({ ...target, key: jumps.current++ });
	};

	const files = repos.flatMap(({ target }) => target.files ?? []);
	const totals = sumChanges(files);
	const cards = useMemo((): ReviewLineCard[] => {
		if (!shown) return [];
		const { change } = shown;
		const reviewers = comments
			.filter((comment) => comment.url === change.url && comment.path && comment.line && comment.state !== "earlier")
			.map((comment): ReviewLineCard => ({
				key: `${comment.id}:${comment.state}`, path: comment.path!, line: comment.line!, side: comment.side === "LEFT" ? "deletions" : "additions",
				content: <ReviewerCommentCard comment={comment} />,
			}));
		const own = ownComments
			.filter((comment) => comment.url === change.url && comment.headSha === change.headSha && comment.target.line && !annotation.targets.some((open) => fileAnnotationKey(open) === fileAnnotationKey(comment.target)))
			.map((comment): ReviewLineCard => ({
				key: `${comment.id}:${comment.sentAt ?? ""}:${comment.body}`, path: comment.target.path, line: comment.target.line!, side: comment.target.side === "old" ? "deletions" : "additions",
				content: <OwnCommentCard comment={comment} onEdit={() => edit(comment)} onRemove={() => useLocalReviewStore.getState().remove(sessionKey, comment.id)} />,
			}));
		return [...reviewers, ...own];
	}, [annotation.targets, comments, edit, ownComments, sessionKey, shown]);

	const unsent = ownComments.filter((comment) => !comment.sentAt);
	const unsentReviewer = session.autoInjectReview === false ? comments.filter((comment) => comment.state === "not_sent") : [];

	return (
		<>
			{createPortal(
				<Header
					changes={changes}
					files={files}
					hostId={hostId}
					local={local}
					onClose={onClose}
					session={session}
					totals={totals}
					uncommitted={manifest?.sections.uncommitted?.length ?? 0}
				/>,
				topbar,
			)}
			<div className="flex min-h-0 min-w-0 flex-1" data-testid="local-review">
				{repos.length > 0 ? (
					<nav aria-label={t("localReview.files")} className="board-scrollbar flex w-60 shrink-0 flex-col gap-4 overflow-y-auto border-r border-border p-3 max-lg:hidden">
						{repos.map((repo) => (
							<RepoFiles
								comments={comments}
								key={repo.change.url}
								named={repos.length > 1}
								onPick={(path) => goTo({ url: repo.change.url, path })}
								own={unsent}
								pickedPath={shown?.change.url === repo.change.url ? jump?.path : undefined}
								repo={repo}
								sessionKey={sessionKey}
							/>
						))}
					</nav>
				) : null}
				<div className="flex min-w-0 flex-1 flex-col">
					{shown ? (
						<>
							<div className="flex min-h-10 shrink-0 items-center gap-3 px-3">
								{canShowSince ? (
									<Tabs onValueChange={(value) => setSince(value === "since")} value={since ? "since" : "all"}>
										<TabsList variant="segmented">
											<TabsTrigger value="all">{t("localReview.allChanges")}</TabsTrigger>
											<TabsTrigger value="since">{t("localReview.sinceLast")}</TabsTrigger>
										</TabsList>
									</Tabs>
								) : <span className="text-xs text-muted-foreground">{t("localReview.allChanges")}</span>}
								{repos.length > 1 ? <span className="min-w-0 truncate text-xs font-medium text-foreground">{repoName(shown.change)}</span> : null}
								<ViewedCount repos={repos} sessionKey={sessionKey} />
								{next ? <Button className="shrink-0" onClick={() => { setJump(undefined); setPicked(next.change.url); }} size="sm" variant="secondary">{t("localReview.nextRepo", { repo: repoName(next.change) })}<ChevronRight aria-hidden="true" /></Button> : null}
							</div>
							<div className="min-h-0 flex-1">
								<WorkspaceReviewPane
									annotation={annotation}
									cards={cards}
									filter=""
									hideSummary
									hostId={hostId}
									key={shown.change.url}
									onRetry={shown.retry}
									scrollRequest={jump?.url === shown.change.url ? { ...jump, onMount: true } : undefined}
									sessionId={session.id}
									split={split}
									target={shown.target}
								/>
							</div>
						</>
					) : (
						<div className="flex flex-1 items-center justify-center p-6">
							{error ? <div className="flex flex-col items-center gap-3 text-control text-muted-foreground"><p>{apiErrorMessage(error, t("inspector.reviewRequestFailed"))}</p><RetryButton onClick={retry} /></div>
								: reviews.isPending || refreshing ? <p className="text-control text-muted-foreground">{t("files.loading")}</p>
								: <EmptyState description={t("localReview.state.noChangesBody")} drawing title={t("localReview.state.noChanges")} />}
						</div>
					)}
				</div>
				{local && reviews.data ? (
					<ReviewRail
						comments={comments}
						data={reviews.data}
						goTo={goTo}
						hostId={hostId}
						local={local}
						onClose={onClose}
						own={ownComments}
						refreshError={shown ? error : null}
						send={send}
						session={session}
						unsent={unsent}
						unsentReviewer={unsentReviewer}
					/>
				) : null}
			</div>
		</>
	);
}

function useRepoReviews(sessionId: string, hostId: string | undefined, changes: readonly LocalReviewedRepo[], since: boolean): RepoReview[] {
	const targets = changes.map((change) => {
		const branch = { kind: "local" as const, name: change.repo, url: change.url, tipSha: change.headSha, baseSha: (since && change.reviewedSha) || change.baseSha };
		const view = workspaceViewParams(branch);
		return { change, branch, view, selectionKey: workspaceSelectionKey(view) };
	});
	const selections = useQueries({
		queries: targets.map(({ selectionKey, view }) => sessionWorkspaceCommitSelectionQueryOptions({ commitShas: [], hostId, selectionKey, sessionId, view })),
	});
	return targets.map(({ branch, change, selectionKey, view }, index) => {
		const { data, error, isPending, refetch } = selections[index];
		return {
			change,
			retry: () => void refetch(),
			target: {
				key: `${viewedKey(branch, ALL_COMMITS)}${since ? ":since" : ""}`,
				branch, view, selectionKey,
				changes: ALL_COMMITS,
				scope: "committed",
				files: data?.files,
				openable: false,
				state: isPending ? "pending" : error ? "error" : "ready",
				error: error ?? undefined,
			},
		};
	});
}

function useOwnCommentBoxes(sessionKey: string, shown: RepoReview | undefined) {
	const [boxes, setBoxes] = useState<OpenBox[]>([]);
	const key = shown?.target.key;
	const headSha = shown?.change.headSha;
	const url = shown?.change.url;
	useEffect(() => setBoxes((current) => (current.length > 0 ? [] : current)), [key]);
	return useMemo(() => {
		const same = (target: ActiveFileAnnotationTarget) => (box: OpenBox) => fileAnnotationKey(box.target) === fileAnnotationKey(target);
		const edit = (comment: OwnReviewComment) => {
			const target: ActiveFileAnnotationTarget = { ...comment.target, surface: "review" };
			setBoxes((current) => [...current.filter((box) => !same(target)(box)), { target, draft: comment.body, editing: comment.id }]);
		};
		const add = (box: OpenBox, text: string) => {
			if (!url || !headSha || !text.trim()) return;
			useLocalReviewStore.getState().save(sessionKey, {
				id: box.editing ?? crypto.randomUUID(), url, headSha, target: box.target, body: text.trim(),
			});
		};
		const annotation: FileAnnotationModel = {
			collects: true,
			targets: boxes.map((box) => box.target),
			status: "idle",
			statusFor: () => "idle",
			error: "",
			begin: (target) => setBoxes((current) => (current.some(same(target)) ? current.filter((box) => !same(target)(box)) : [...current, { target, draft: "" }])),
			draftFor: (target) => boxes.find(same(target))?.draft ?? "",
			setDraft: (target, draft) => setBoxes((current) => (current.some((box) => same(target)(box) && box.draft !== draft) ? current.map((box) => (same(target)(box) ? { ...box, draft } : box)) : current)),
			cancel: (target) => setBoxes((current) => (target ? current.filter((box) => !same(target)(box)) : [])),
			submit: async (target, text) => {
				if (target) {
					const box = boxes.find(same(target));
					if (box) add(box, text ?? box.draft);
					setBoxes((current) => current.filter((entry) => !same(target)(entry)));
					return;
				}
				setBoxes((current) => {
					for (const box of current) add(box, box.draft);
					return [];
				});
			},
		};
		return { annotation, edit };
	}, [boxes, headSha, sessionKey, url]);
}

type SendComments = ReturnType<typeof useSendComments>;

function useSendComments(session: WorkspaceSession, hostId: string | undefined, changes: readonly LocalReviewedRepo[]) {
	const { t } = useTranslation();
	const sessionKey = sessionUiKey(session.id, hostId);
	return useMutation({
		mutationFn: async ({ own, reviewers }: { own: readonly OwnReviewComment[]; reviewers: readonly LocalReviewComment[] }) => {
			const place = (url: string, headSha: string | undefined, target: FileAnnotationComment["target"]): FileAnnotationComment["target"] => {
				const change = changes.find((entry) => entry.url === url);
				const sha = headSha ?? change?.headSha;
				return {
					...target,
					path: change?.folder && target.path ? `${change.folder}/${target.path}` : target.path,
					source: change && sha ? annotationSource({ kind: "local", name: change.repo, url, baseSha: change.baseSha, tipSha: sha }) : undefined,
				};
			};
			const entries = [
				...own.map((comment) => ({ comment: { target: place(comment.url, comment.headSha, comment.target), feedback: comment.body }, sent: () => useLocalReviewStore.getState().markSent(sessionKey, [comment.id]) })),
				...reviewers.map((comment) => ({
					comment: {
						target: place(comment.url, undefined, { path: comment.path || changes.find((entry) => entry.url === comment.url)?.folder || ".", side: comment.line ? comment.side === "LEFT" ? "old" as const : "new" as const : "file" as const, line: comment.line || undefined }),
						feedback: `${comment.reviewerName || t("reviewers.builtIn")}: ${comment.body}`,
					},
					sent: () => useReviewSentStore.getState().markSent(sessionKey, [comment.id]),
				})),
			];
			let done = 0;
			for (const { count, message } of formatFileAnnotationMessages(entries.map(({ comment }) => comment))) {
				const { error } = await clientForSessionHost(hostId).POST("/api/v1/sessions/{sessionId}/send", {
					params: { path: { sessionId: session.id } },
					body: { message, userAuthored: true },
				});
				if (error) throw apiErrorException(error, t("localReview.sendFailed"));
				for (const entry of entries.slice(done, done + count)) entry.sent();
				done += count;
			}
		},
	});
}

function Header({ changes, files, hostId, local, onClose, session, totals, uncommitted }: {
	changes: readonly LocalReviewedRepo[];
	files: readonly WorkspaceFileSummary[];
	hostId?: string;
	local?: LocalReview;
	onClose: () => void;
	session: WorkspaceSession;
	totals: { additions: number; deletions: number };
	uncommitted: number;
}) {
	const { t } = useTranslation();
	const publish = useLocalReviewAction(session.id, hostId);
	const commit = useAgentGitAction(session, hostId, "", () => uncommitted === 0);
	const published = changes.length > 0 && changes.every((change) => change.pullRequestUrl);
	const hasPR = sortedPRs(session).some((pr) => pr.state === "open" || pr.state === "draft");
	const problem = publish.error ? apiErrorMessage(publish.error, t("inspector.git.actionFailed")) : commit.error;
	return (
		<div className="files-popout-titlebar__start w-full max-w-none flex-1 gap-3 pr-3">
			<Button aria-label={t("createProject.back")} onClick={onClose} size="icon-sm" variant="quiet"><ChevronLeft aria-hidden="true" /></Button>
			<h1 className="min-w-0 truncate text-body font-semibold text-foreground">{session.title}</h1>
			{published ? null : (
				<Tooltip>
					<TooltipTrigger asChild>
						<span className="inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full bg-muted px-2.5 text-xs text-foreground" tabIndex={0}>
							<Lock aria-hidden="true" className="size-icon-xs" />
							{t("localReview.onlyHere")}
						</span>
					</TooltipTrigger>
					<TooltipContent side="bottom">{t("localReview.onlyHereHint")}</TooltipContent>
				</Tooltip>
			)}
			{files.length > 0 ? (
				<span className="flex shrink-0 gap-2 text-xs tabular-nums text-muted-foreground max-md:hidden">
					{t("localReview.stats", { count: files.length })}
					<span className="text-success">+{totals.additions}</span>
					<span className="text-error">−{totals.deletions}</span>
				</span>
			) : null}
			<span className="ml-auto min-w-0 truncate text-xs text-error" role="alert">{problem}</span>
			{uncommitted > 0 && !published ? (
				<Button className="shrink-0" loading={commit.pending?.kind === "commit"} loadingLabel={t("localReview.committing")} onClick={() => commit.run("commit", gitActionMessage("commit", undefined, undefined))} size="sm" variant="secondary">
					{t("localReview.commit")}
				</Button>
			) : null}
			{published ? (
				<Button asChild className="shrink-0" size="sm" variant="secondary">
					<a href={changes[0].pullRequestUrl} rel="noreferrer" target="_blank">{t("localReview.openPR")}<ExternalLink aria-hidden="true" /></a>
				</Button>
			) : (
				<Button
					className="shrink-0"
					disabled={changes.length === 0}
					loading={publish.isPending || isPublishing(local, session)}
					loadingLabel={t("localReview.publishing")}
					onClick={() => publish.mutate({ action: "publish" })}
					size="sm"
					variant={local?.state === "approved" ? "primary" : "secondary"}
				>
					{t(hasPR ? "localReview.updatePR" : "localReview.createPR")}
				</Button>
			)}
		</div>
	);
}

function ViewedCount({ repos, sessionKey }: { repos: readonly RepoReview[]; sessionKey: string }) {
	const { t } = useTranslation();
	const [viewed, setViewed] = useState<Record<string, number>>({});
	const total = repos.reduce((sum, { target }) => sum + (target.files?.length ?? 0), 0);
	return (
		<span className="ml-auto text-xs tabular-nums text-muted-foreground">
			{repos.map(({ target }) => <CountViewed files={target.files} key={target.key} onCount={(count) => setViewed((current) => (current[target.key] === count ? current : { ...current, [target.key]: count }))} sessionKey={sessionKey} targetKey={target.key} />)}
			{t("localReview.viewed", { viewed: repos.reduce((sum, { target }) => sum + (viewed[target.key] ?? 0), 0), total })}
		</span>
	);
}

const noFiles: WorkspaceFileSummary[] = [];

function CountViewed({ files = noFiles, onCount, sessionKey, targetKey }: { files?: WorkspaceFileSummary[]; onCount: (count: number) => void; sessionKey: string; targetKey: string }) {
	const { viewed } = useViewedFiles(sessionKey, targetKey, files);
	useEffect(() => onCount(viewed.size));
	return null;
}

function RepoFiles({ comments, named, onPick, own, pickedPath, repo: { change, target }, sessionKey }: {
	comments: readonly LocalReviewComment[];
	named: boolean;
	onPick: (path: string) => void;
	own: readonly OwnReviewComment[];
	pickedPath?: string;
	repo: RepoReview;
	sessionKey: string;
}) {
	const { t } = useTranslation();
	const files = target.files ?? noFiles;
	const { toggle, viewed } = useViewedFiles(sessionKey, target.key, files);
	const counts = new Map<string, number>();
	for (const comment of comments) if (comment.url === change.url && comment.path && isOpenComment(comment)) counts.set(comment.path, (counts.get(comment.path) ?? 0) + 1);
	for (const comment of own) if (comment.url === change.url) counts.set(comment.target.path, (counts.get(comment.target.path) ?? 0) + 1);
	return (
		<section className="flex min-w-0 flex-col gap-0.5">
			{named ? <h2 className="truncate px-2 pb-1 text-xs font-medium text-muted-foreground" title={repoName(change)}>{repoName(change)}</h2> : null}
			{files.map((file) => {
				const count = counts.get(file.path);
				const label = t(viewed.has(file.path) ? "files.markUnviewed" : "files.markViewed", { file: file.path });
				return (
					<div className={cn("flex h-7 min-w-0 items-center gap-2 rounded-md px-2 hover:bg-interactive-hover", pickedPath === file.path && "bg-interactive-active")} key={file.path}>
						<Checkbox aria-label={label} checked={viewed.has(file.path)} onCheckedChange={() => toggle(file)} />
						<Pressable className={cn("min-w-0 flex-1 truncate text-left text-control", viewed.has(file.path) ? "text-muted-foreground" : "text-foreground")} onClick={() => onPick(file.path)} title={file.path}>{fileName(file.path)}</Pressable>
						{count ? <span className="shrink-0 rounded-full bg-muted px-1.5 text-caption font-medium tabular-nums text-warning">{count}</span>
							: <span className={cn("shrink-0 text-caption font-medium", statusTone[file.status])}>{statusLabel[file.status]}</span>}
					</div>
				);
			})}
		</section>
	);
}

function CommentShell({ avatar, children, foot, name, tag }: { avatar?: ReactNode; children: ReactNode; foot?: ReactNode; name: string; tag?: ReactNode }) {
	return (
		<div className="w-full whitespace-normal px-2.5 py-1.5 font-sans [contain:inline-size]" data-testid="local-review-comment">
			<article className="flex min-w-0 max-w-[44rem] flex-col gap-1 rounded-lg bg-muted px-3 py-2 text-xs">
				<div className="flex min-w-0 items-center gap-2">
					{avatar}
					<span className="min-w-0 truncate font-semibold text-foreground">{name}</span>
					{tag}
				</div>
				{children}
				{foot ? <div className="flex min-h-6 items-center gap-1 text-muted-foreground">{foot}</div> : null}
			</article>
		</div>
	);
}

const FixedTag = () => {
	const { t } = useTranslation();
	return <span className="inline-flex shrink-0 items-center gap-1 font-medium text-success"><Check aria-hidden="true" className="size-icon-xs" />{t("localReview.fixed")}</span>;
};

function findingParts(body: string) {
	const match = /^\s*(?:\*\*)?\[P([0-3])\](?:\*\*)?\s*/.exec(body);
	return match ? { severity: Number(match[1]), text: body.slice(match[0].length) } : { severity: undefined, text: body };
}

const SeverityTag = ({ severity }: { severity?: number }) => {
	const { t } = useTranslation();
	if (severity === undefined || severity > 2) return null;
	return <span className={cn("shrink-0 font-medium", severity < 2 ? "text-error" : "text-warning")}>{t(severity < 2 ? "localReview.mustFix" : "localReview.shouldFix")}</span>;
};

const COMMENT_STATE = { not_sent: "localReview.notSent", sent: "localReview.sent", changed: "localReview.changedSince", earlier: "localReview.replaced" } as const;

function ReviewerCommentCard({ comment }: { comment: LocalReviewComment }) {
	const { t } = useTranslation();
	const { severity, text } = findingParts(comment.body);
	return (
		<CommentShell
			avatar={<AgentAvatar className="size-4 shrink-0" decorative provider={comment.harness} />}
			foot={comment.state === "fixed" ? undefined : t(COMMENT_STATE[comment.state])}
			name={comment.reviewerName || t("reviewers.builtIn")}
			tag={comment.state === "fixed" ? <FixedTag /> : <SeverityTag severity={severity} />}
		>
			<PRCommentBody body={text} />
		</CommentShell>
	);
}

function OwnCommentCard({ comment, onEdit, onRemove }: { comment: OwnReviewComment; onEdit: () => void; onRemove: () => void }) {
	const { t } = useTranslation();
	return (
		<CommentShell
			foot={comment.sentAt ? t("localReview.sent") : (
				<>
					<span className="mr-auto">{t("localReview.notSent")}</span>
					<Button onClick={onEdit} size="xs" variant="quiet">{t("localReview.edit")}</Button>
					<Button onClick={onRemove} size="xs" variant="quiet">{t("localReview.remove")}</Button>
				</>
			)}
			name={t("localReview.you")}
		>
			<PRCommentBody body={comment.body} />
		</CommentShell>
	);
}

function RailSection({ action, children, title }: { action?: ReactNode; children: ReactNode; title: string }) {
	return (
		<section className="flex min-w-0 flex-col gap-2">
			<div className="flex min-h-7 items-center gap-2">
				<h2 className="mr-auto min-w-0 truncate text-xs font-medium text-muted-foreground">{title}</h2>
				{action}
			</div>
			{children}
		</section>
	);
}

function CommentRow({ body, line, onGo, path, state, tag }: { body: string; line?: number; onGo?: () => void; path?: string; state?: string; tag?: ReactNode }) {
	const { t } = useTranslation();
	const place = !path ? t("localReview.wholeChange") : line ? t("localReview.location", { file: fileName(path), line }) : fileName(path);
	const content = (
		<>
			<span className="flex min-w-0 items-center gap-2"><span className="min-w-0 truncate font-medium text-foreground" title={path}>{place}</span>{tag}</span>
			<span className="line-clamp-3 break-words text-muted-foreground">{onGo ? threadExcerpt(body) : body}</span>
			{state ? <span className="text-caption text-muted-foreground">{state}</span> : null}
		</>
	);
	return onGo
		? <Pressable className="flex w-full min-w-0 flex-col items-start gap-0.5 rounded-md px-2 py-1.5 text-left text-xs hover:bg-interactive-hover" onClick={onGo}>{content}</Pressable>
		: <div className="flex min-w-0 flex-col gap-0.5 px-2 py-1.5 text-xs">{content}</div>;
}

function ReviewRail({ comments, data, goTo, hostId, local, onClose, own, refreshError, send, session, unsent, unsentReviewer }: {
	comments: readonly LocalReviewComment[];
	data: ReviewsResponse;
	goTo: (target: JumpTarget) => void;
	hostId?: string;
	local: LocalReview;
	onClose: () => void;
	own: readonly OwnReviewComment[];
	refreshError: unknown;
	send: SendComments;
	session: WorkspaceSession;
	unsent: readonly OwnReviewComment[];
	unsentReviewer: readonly LocalReviewComment[];
}) {
	const { t } = useTranslation();
	const queryClient = useQueryClient();
	const action = useLocalReviewAction(session.id, hostId);
	const retry = useMutation({
		mutationFn: (body: { reviewer: string; prUrl: string }) => retryReviews(session.id, body, hostId),
		onSuccess: (next) => queryClient.setQueryData(sessionReviewsQueryKey(session.id, hostId), next),
	});
	const rounds = local.changes.flatMap((change) => {
		const round = data.rounds.findLast((entry) => entry.prUrl === change.url);
		return round && round.reviewers.length > 0 ? [{ change, round }] : [];
	});
	const past = comments.filter((comment) => !isOpenComment(comment));
	const pastReviews = [...new Set(past.map((comment) => comment.review))];
	const error = action.error ?? retry.error ?? refreshError;
	const sendCount = unsent.length + unsentReviewer.length;
	const reviewer = (comment: LocalReviewComment) => comment.path && comment.line ? () => goTo({ url: comment.url, path: comment.path!, line: comment.line, side: comment.side === "LEFT" ? "deletions" : "additions" }) : undefined;
	return (
		<aside aria-label={t("localReview.reviewers")} className="flex w-80 shrink-0 flex-col border-l border-border">
			<div className="board-scrollbar flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-3">
				<StateCard action={action} comments={comments} local={local} onClose={onClose} session={session} unsentReviewer={unsentReviewer.length} />
				{error ? <p className="text-xs leading-normal text-error" role="alert">{apiErrorMessage(error, t("inspector.reviewRequestFailed"))}</p> : null}
				<RailSection
					action={<RunReviewerMenu disabled={local.state === "no_changes" || action.isPending} hostId={hostId} onRun={(id) => action.mutate({ action: "trigger", reviewer: id })} projectId={session.workspaceId} />}
					title={local.round > 0 ? t("localReview.review", { number: local.round }) : t("localReview.reviewers")}
				>
					{rounds.length === 0 ? <p className="text-xs text-muted-foreground">{t("localReview.noReviewers")}</p> : null}
					{rounds.map(({ change, round }) => (
						<div className="flex min-w-0 flex-col gap-1" key={change.url}>
							{rounds.length > 1 ? <h3 className="truncate text-caption text-muted-foreground">{repoName(change)}</h3> : null}
							{round.reviewers.map((entry) => {
								const status = reviewerStatus(t, entry);
								const mine = comments.filter((comment) => comment.runId === entry.runId && isOpenComment(comment));
								const older = round.targetSha !== change.headSha && entry.status === "approved";
								const label = older ? t("localReview.olderCode") : entry.status === "changes_requested" && mine.length > 0 ? t("localReview.toFix", { count: mine.length }) : status.label;
								const target = entry.profileId ?? BUILT_IN_REVIEWER;
								return (
									<div className="flex min-w-0 flex-col rounded-lg bg-muted p-1" key={entry.id}>
										<div className="flex min-h-7 min-w-0 items-center gap-2 px-2 text-control">
											<AgentAvatar className="size-4 shrink-0" decorative provider={entry.harness ?? "reviewer"} />
											<span className="min-w-0 flex-1 truncate text-foreground">{reviewerName(t, entry)}</span>
											<span className={cn("inline-flex shrink-0 items-center gap-1 text-xs", older ? "text-muted-foreground" : status.tone)}>
												{entry.status === "approved" && !older ? <Check aria-hidden="true" className="size-icon-xs" /> : null}
												{label}
											</span>
											{canRetryReviewer(entry) ? (
												<Button
													aria-label={t("reviewers.retryNamed", { name: reviewerName(t, entry) })}
													disabled={retry.isPending}
													loading={retry.isPending && retry.variables.reviewer === target && retry.variables.prUrl === change.url}
													onClick={() => retry.mutate({ reviewer: target, prUrl: change.url })}
													size="xs"
													variant="secondary"
												>
													{t("inspector.review.retry")}
												</Button>
											) : null}
										</div>
										{entry.detail && entry.status !== "running" && mine.length === 0 ? <p className="break-words px-2 pb-1 text-xs leading-normal text-muted-foreground">{entry.detail}</p> : null}
										{mine.map((comment) => <CommentRow body={findingParts(comment.body).text} key={comment.id} line={comment.line} onGo={reviewer(comment)} path={comment.path} state={comment.state === "sent" ? undefined : t(COMMENT_STATE[comment.state as keyof typeof COMMENT_STATE])} tag={<SeverityTag severity={findingParts(comment.body).severity} />} />)}
									</div>
								);
							})}
						</div>
					))}
				</RailSection>
				<RailSection title={t("localReview.yourComments")}>
					{own.length === 0 ? <p className="text-xs text-muted-foreground">{t("localReview.commentHint")}</p> : (
						<div className="flex min-w-0 flex-col rounded-lg bg-muted p-1">
							{own.map((comment) => {
								const current = local.changes.some((change) => change.url === comment.url && change.headSha === comment.headSha);
								return (
									<div className="flex min-w-0 items-start" key={comment.id}>
										<CommentRow
											body={comment.body}
											line={comment.target.line}
											onGo={current ? () => goTo({ url: comment.url, path: comment.target.path, line: comment.target.line, side: comment.target.side === "old" ? "deletions" : "additions" }) : undefined}
											path={comment.target.path}
											state={t(comment.sentAt ? "localReview.sent" : "localReview.notSent")}
										/>
										{!comment.sentAt && (!current || !comment.target.line) ? <Button className="ml-auto mt-1 shrink-0" onClick={() => useLocalReviewStore.getState().remove(sessionUiKey(session.id, hostId), comment.id)} size="xs" variant="quiet">{t("localReview.remove")}</Button> : null}
									</div>
								);
							})}
						</div>
					)}
				</RailSection>
				{pastReviews.map((number) => <PastReview comments={past.filter((comment) => comment.review === number)} go={reviewer} key={number} number={number} />)}
			</div>
			{sendCount > 0 ? (
				<div className="flex shrink-0 flex-col gap-2 border-t border-border p-3">
					{send.error ? <p className="text-xs leading-normal text-error" role="alert">{apiErrorMessage(send.error, t("localReview.sendFailed"))}</p> : null}
					<Button className="w-full" loading={send.isPending} loadingLabel={t("localReview.sending")} onClick={() => send.mutate({ own: unsent, reviewers: unsentReviewer })} variant="primary">
						{t("localReview.send", { count: sendCount })}
					</Button>
				</div>
			) : null}
		</aside>
	);
}

function PastReview({ comments, go, number }: { comments: readonly LocalReviewComment[]; go: (comment: LocalReviewComment) => (() => void) | undefined; number: number }) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	return (
		<section className="flex min-w-0 flex-col rounded-lg bg-muted p-1">
			<Pressable aria-expanded={open} className="flex min-h-7 w-full items-center gap-2 rounded-md px-2 text-left text-control text-muted-foreground hover:text-foreground" onClick={() => setOpen(!open)}>
				<ChevronRight aria-hidden="true" className={cn("size-icon-sm shrink-0 transition-transform duration-normal motion-reduce:transition-none", open && "rotate-90")} />
				{t("localReview.earlier", { count: comments.length, number })}
			</Pressable>
			{open ? comments.map((comment) => <CommentRow body={findingParts(comment.body).text} key={comment.id} line={comment.line} onGo={go(comment)} path={comment.path} state={comment.state === "fixed" ? undefined : t("localReview.replaced")} tag={comment.state === "fixed" ? <FixedTag /> : undefined} />) : null}
		</section>
	);
}

function StateCard({ action, comments, local, onClose, session, unsentReviewer }: {
	action: ReturnType<typeof useLocalReviewAction>;
	comments: readonly LocalReviewComment[];
	local: LocalReview;
	onClose: () => void;
	session: WorkspaceSession;
	unsentReviewer: number;
}) {
	const { t } = useTranslation();
	const { body, title } = localReviewText(t, local, comments, session, unsentReviewer);
	const published = local.changes.length > 0 && local.changes.every((change) => change.pullRequestUrl);
	const busy = (kind: string) => action.isPending && action.variables.action === kind;
	return (
		<section aria-live="polite" className="flex min-w-0 flex-col gap-1 rounded-lg bg-muted p-3" data-local-review-state={local.state}>
			<p className={cn("text-control font-semibold", local.state === "stuck" || local.state === "incomplete" ? "text-warning" : "text-foreground")}>{title}</p>
			<p className="text-xs leading-normal text-muted-foreground">{body}</p>
			{local.state === "reviewing" ? (
				<Button className="mt-2 self-start" loading={busy("cancel")} loadingLabel={t("inspector.review.cancelling")} onClick={() => action.mutate({ action: "cancel" })} size="sm" variant="secondary">{t("localReview.stop")}</Button>
			) : null}
			{local.state === "stuck" && !isPublishing(local, session) && !published ? (
				<div className="mt-2 flex flex-col gap-1.5">
					<Button disabled={action.isPending} loading={busy("release")} onClick={() => action.mutate({ action: "release" })} size="sm" variant="primary">{t("localReview.anotherRound")}</Button>
					<Button disabled={action.isPending} loading={busy("publish")} onClick={() => action.mutate({ action: "publish" })} size="sm" variant="secondary">{t("localReview.openAnyway")}</Button>
					<Button onClick={onClose} size="sm" variant="quiet">{t("localReview.fixMyself")}</Button>
				</div>
			) : null}
		</section>
	);
}
