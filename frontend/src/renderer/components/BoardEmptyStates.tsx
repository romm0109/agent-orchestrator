import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useCloudComputer } from "../hooks/useCloudComputer";
import { useOnboardingStep } from "../lib/onboarding-telemetry";
import { useShell } from "../lib/shell-context";
import { CreateProjectFlow } from "./CreateProjectFlow";
import { EmptyState } from "./EmptyState";
import { WelcomePanel } from "./WelcomePanel";
import { useUiStore } from "../stores/ui-store";
import { STANDALONE_WORKSPACE_ID } from "../types/workspace";

// Board empty states: first-launch welcome (`BoardWelcome`) and project board
// with no worker sessions yet (`ProjectBoardEmpty`).
export function BoardWelcome() {
	const { cloneProject, createProject, createRemoteProject, initializeProjectRepository, initializeRemoteProject, remoteHosts } = useShell();
	const cloud = useCloudComputer();
	const hostId = cloud.everythingOnCloud && createRemoteProject && initializeRemoteProject ? cloud.host?.hostId : undefined;
	const requestNewTask = useUiStore((state) => state.requestNewTask);
	const completeWelcome = useOnboardingStep("welcome", true);
	// Adding the first project ends the welcome screen, which unmounts this
	// component, so completion is reported from the handlers rather than an effect.
	const done = <A extends unknown[]>(fn: (...args: A) => Promise<void>) => async (...args: A) => {
		await fn(...args);
		completeWelcome();
	};
	return (
		<WelcomePanel>
			<div
				className="flex h-full min-h-0 items-center justify-center overflow-y-auto px-6 py-8"
				data-testid="board-welcome"
				data-telemetry-zone="board.empty"
			>
				<div className="flex w-full max-w-preview-content flex-col items-center gap-4">
					<CreateProjectFlow
						embedded
						mode="choose"
						onCloneProject={done(cloneProject)}
						remoteHosts={remoteHosts}
						hostId={hostId}
						hostLabel={hostId ? cloud.host?.label : undefined}
						connected={!hostId || cloud.host?.status === "connected"}
						onCreateProject={done((input) => hostId && createRemoteProject ? createRemoteProject(hostId, input) : createProject(input))}
						onInitializeProject={done((path) => hostId && initializeRemoteProject ? initializeRemoteProject(hostId, path) : initializeProjectRepository(path))}
						onCreateStandaloneAgent={() => {
							completeWelcome();
							requestNewTask(STANDALONE_WORKSPACE_ID, hostId);
						}}
					/>
				</div>
			</div>
		</WelcomePanel>
	);
}

// The center owns the prominent actions while the header keeps quiet copies.
export function ProjectBoardEmpty({ actions, offer, illustration = true }: { actions: ReactNode; offer?: ReactNode; illustration?: boolean }) {
	const { t } = useTranslation();
	return (
		<div className="flex h-full min-h-0 items-center justify-center overflow-y-auto" data-testid="project-board-empty" data-telemetry-zone="board.empty">
			<div className="flex w-full max-w-xl flex-col items-center px-4 pb-empty-offset-y text-center">
				<EmptyState
					actions={actions}
					className="w-full max-w-preview-content"
					description={t("board.empty.body")}
					drawing={illustration}
					title={t("board.empty.title")}
				/>
				{offer}
			</div>
		</div>
	);
}
