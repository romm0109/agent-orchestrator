import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useUiStore, type BoardView } from "../../stores/ui-store";
import { Tabs, TabsList, TabsTrigger } from "../ui/tabs";

export function BoardViewTabs({ children, view }: { children?: ReactNode; view: BoardView }) {
	const { t } = useTranslation();
	return (
		<div className="flex min-w-0 items-center gap-2" data-testid="board-topbar-label">
			<Tabs onValueChange={(value) => useUiStore.getState().setBoardView(value as BoardView)} value={view}>
				<TabsList aria-label={t("missions.views")} variant="title">
					<TabsTrigger value="sessions">{t("shell.board")}</TabsTrigger>
					<TabsTrigger value="missions">{t("missions.title")}</TabsTrigger>
				</TabsList>
			</Tabs>
			{children}
		</div>
	);
}
