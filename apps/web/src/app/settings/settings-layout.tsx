import * as React from "react";
import { LedgerLayout, type LedgerLayoutProps } from "@ocellus/design";
import { useT } from "@/i18n";
import type { NavItem } from "@/window/sidebar/sidebar-items";

type Toolbar = Pick<LedgerLayoutProps, "refresh" | "actions" | "create">;

const SetToolbar = React.createContext<(toolbar: Toolbar | null) => void>(() => {});

/** 将分区页声明的刷新与操作注入设置页头（同 LedgerLayout 次序）。 */
export function SettingsActions({ refresh, actions, create }: Toolbar) {
    const set = React.useContext(SetToolbar);
    React.useLayoutEffect(() => set({ refresh, actions, create }), [set, refresh, actions, create]);
    React.useLayoutEffect(() => () => set(null), [set]);
    return null;
}

/** 全部设置页（含组织设置）共用的居中一列：换标签时页名与正文的左右缘不动。 */
export const settingsColumn = "mx-auto w-full max-w-5xl";

/** 设置页的正文：配置页包裹页头，整页分区（page）自行渲染页头与列表。 */
export default function SettingsLayout({ page, children }: { page: NavItem; children: React.ReactNode }) {
    const t = useT();
    const [toolbar, setToolbar] = React.useState<Toolbar | null>(null);
    if (page.page) return <div className={settingsColumn}>{children}</div>;
    return (
        <LedgerLayout
            key={page.id}
            className={settingsColumn}
            title={t(page.title)}
            description={page.description && t(page.description)}
            {...toolbar}
        >
            <div className="flex flex-col gap-10">
                <SetToolbar.Provider value={setToolbar}>{children}</SetToolbar.Provider>
            </div>
        </LedgerLayout>
    );
}
