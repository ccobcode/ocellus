import * as React from "react";
import { LedgerLayout, type LedgerLayoutProps } from "@ocellus/design";
import { useT } from "@/i18n";
import { type NavItem, navText } from "@/window/sidebar/sidebar-items";

type Toolbar = Pick<LedgerLayoutProps, "refresh" | "actions" | "create">;

const SetToolbar = React.createContext<(toolbar: Toolbar | null) => void>(() => {});

/** 将分区页声明的刷新与操作注入设置页头（同 LedgerLayout 次序）。 */
export function SettingsActions({ refresh, actions, create }: Toolbar) {
    const set = React.useContext(SetToolbar);
    React.useLayoutEffect(() => set({ refresh, actions, create }), [set, refresh, actions, create]);
    React.useLayoutEffect(() => () => set(null), [set]);
    return null;
}

/** 设置页的正文：配置页包裹页头与单列容器，整页分区（page）自行渲染页头与列表。 */
export default function SettingsLayout({ page, children }: { page: NavItem; children: React.ReactNode }) {
    const t = useT();
    const [toolbar, setToolbar] = React.useState<Toolbar | null>(null);
    if (page.page) return children;
    return (
        <LedgerLayout
            key={page.id}
            className="w-full max-w-3xl"
            title={navText(page, t)}
            description={page.description && t(page.description)}
            {...toolbar}
        >
            <div className="flex flex-col gap-10">
                <SetToolbar.Provider value={setToolbar}>{children}</SetToolbar.Provider>
            </div>
        </LedgerLayout>
    );
}
