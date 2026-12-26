import type { components } from "../../api/schema";

type Reviewer = components["schemas"]["ReviewerProfile"];
type CapabilitySupport = components["schemas"]["ReviewerCapabilitySupport"];

const stamp = new Date(0).toISOString();

const security: Reviewer = {
	id: "demo-security",
	name: "Security",
	harness: "codex",
	instructions: "Look for injection, broken access checks and leaked secrets. Say how each one could be used.",
	timeLimitMinutes: 60,
	createdAt: stamp,
	updatedAt: stamp,
};

const performance: Reviewer = {
	id: "demo-performance",
	name: "Performance",
	harness: "claude-code",
	instructions: "Look for slow queries, repeated work and large bundles.",
	capabilities: { commands: ["npm test", "npm run bench"] },
	timeLimitMinutes: 60,
	createdAt: stamp,
	updatedAt: stamp,
};

export const previewReviewers: Reviewer[] = [security, performance];

export const previewUITester: Reviewer = {
	id: "demo-ui-tester",
	name: "UI tester",
	harness: "claude-code",
	instructions: "Open the app, sign in with the test account and try the changed screens.",
	capabilities: { liveTesting: true },
	timeLimitMinutes: 90,
	createdAt: stamp,
	updatedAt: stamp,
};

export function previewProjectReviewers(projectId: string): components["schemas"]["ListProjectReviewersResponse"] {
	return {
		builtIn: { harness: "claude-code", mode: "automatic" },
		reviewers: [
			{ reviewer: security, enabled: true, mode: "automatic" },
			{ reviewer: performance, enabled: false, mode: "on_demand" },
			{ reviewer: { ...previewUITester, projectId }, enabled: true, mode: "on_demand" },
		],
	};
}

const yes = { supported: true };
const no = (reason: string) => ({ supported: false, reason });

export const previewReviewerCapabilities: CapabilitySupport[] = [
	{ harness: "claude-code", commands: yes, liveTesting: yes, web: yes, mcp: yes },
	{ harness: "codex", commands: no("Codex's sandbox limits what a command can change, not which commands run, so it can't be held to a list."), liveTesting: yes, web: yes, mcp: no("Orchestrator hasn't confirmed that Codex can use connected tools without a person to approve each call.") },
];
