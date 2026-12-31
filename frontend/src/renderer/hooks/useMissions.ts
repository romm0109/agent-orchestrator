import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { components } from "../../api/schema";
import { apiErrorException } from "../lib/api-error-exception";
import { clientForSessionHost } from "../lib/host-clients";

type Schemas = components["schemas"];
export type Mission = Schemas["Mission"];
export type MissionWorker = Schemas["MissionWorker"];
export type MissionChange = Schemas["UpdateMissionRequest"];
export type NewMission = Pick<Schemas["AddMissionRequest"], "title" | "details" | "assignee">;

const missionsKey = (projectId: string, hostId = "local") => ["missions", hostId, projectId] as const;

async function answer<Data>(call: Promise<{ data?: Data; error?: unknown }>): Promise<Data> {
	const { data, error } = await call;
	if (error) throw apiErrorException(error);
	return data as Data;
}

export function useMissions(projectId: string, hostId?: string) {
	return useQuery({
		queryKey: missionsKey(projectId, hostId),
		queryFn: async () => (await answer(clientForSessionHost(hostId).GET("/api/v1/projects/{id}/missions", { params: { path: { id: projectId } } }))).missions,
		refetchInterval: 4_000,
	});
}

export function useMissionsApi(projectId: string, hostId?: string) {
	const queryClient = useQueryClient();
	const queryKey = missionsKey(projectId, hostId);
	const at = (missionId: string) => ({ params: { path: { id: projectId, missionId } } });
	const put = (mission: Mission) =>
		queryClient.setQueryData<Mission[]>(queryKey, (all = []) => (all.some((one) => one.id === mission.id) ? all.map((one) => (one.id === mission.id ? mission : one)) : [mission, ...all]));
	async function change(call: () => Promise<{ data?: Mission; error?: unknown }>): Promise<Mission> {
		await queryClient.cancelQueries({ queryKey });
		try {
			const mission = await answer(call());
			put(mission);
			return mission;
		} finally {
			void queryClient.invalidateQueries({ queryKey });
		}
	}
	return {
		add: (mission: NewMission) => change(() => clientForSessionHost(hostId).POST("/api/v1/projects/{id}/missions", { params: { path: { id: projectId } }, body: mission })),
		update: (missionId: string, body: MissionChange) => change(() => clientForSessionHost(hostId).PATCH("/api/v1/projects/{id}/missions/{missionId}", { ...at(missionId), body })),
		start: (missionId: string) => change(() => clientForSessionHost(hostId).POST("/api/v1/projects/{id}/missions/{missionId}/start", at(missionId))),
		show: (missions: Mission[]) => queryClient.setQueryData<Mission[]>(queryKey, missions),
	};
}
