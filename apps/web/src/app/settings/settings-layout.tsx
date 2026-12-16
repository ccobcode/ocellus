import { usePathname } from "@/navigation";
import * as React from "react";
import { LedgerLayout, type LedgerLayoutProps, ledgerScroll } from "@ocellus/design";
import { useT } from "@/i18n";
import { navText, settingsSections } from "@/window/sidebar/sidebar-items";

type Toolbar = Pick<LedgerLayoutProps, "refresh" | "actions" | "create">;

const SetToolbar = React.createContext<(toolbar: Toolbar | null) => void>(() => {});

/** 将分区页声明的刷新与操作注入设置页头 (同 LedgerLayout 次序). */
export function SettingsActions({ refresh, actions, create }: Toolbar) {
    const set = React.useContext(SetToolbar);
    React.useLayoutEffect(() => set({ refresh, actions, create }), [set, refresh, actions, create]);
    React.useLayoutEffect(() => () => set(null), [set]);
    return null;
}

/** 设置分区外壳: 配置页包裹页头与单列容器 (左对齐, 与整页分区的页头同一横向位置), 整页分区 (active.page) 自行渲染外壳. */
export default function SettingsLayout({ children }: Readonly<{ children: React.ReactNode }>) {
    const pathname = usePathname();
    const t = useT();
    const [toolbar, setToolbar] = React.useState<Toolbar | null>(null);
    const sections = settingsSections.flatMap((g) => g.items);
    const active = sections.find((s) => pathname === s.url || pathname.startsWith(`${s.url}/`)) ?? sections[0];
    if (active.page) return children;

    return (
        <LedgerLayout className="w-full max-w-3xl" title={navText(active, t)} {...toolbar}>
            <div key={active.id} className={ledgerScroll}>
                <div className="flex flex-col gap-10 pb-16">
                    <SetToolbar.Provider value={setToolbar}>{children}</SetToolbar.Provider>
                </div>
            </div>
        </LedgerLayout>
    );
}
