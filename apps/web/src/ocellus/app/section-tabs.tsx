import { CountBadge, SectionTabs } from "@ocellus/design";
import { type LucideIcon, Settings, Telescope } from "lucide-react";
import { usePlugins } from "@/agent/lib/client";
import { type T, useT } from "@/i18n";
import { CONSOLE_PAGES } from "@/ocellus/app/nav";
import type { OrganizationSection } from "@/ocellus/app/places";
import { NavMarks } from "@/window/sidebar/nav-marks";
import {
    type NavBadge,
    type NavBlock,
    type NavItem,
    settingsPageOf,
    settingsSections,
} from "@/window/sidebar/sidebar-items";

const PAGES = new Map(CONSOLE_PAGES.map((page) => [page.id, page]));

export function organizationSectionLabel(t: T, section: OrganizationSection): string {
    if (section === "recon" || section === "settings") return t(`organization.tab.${section}`);
    const page = PAGES.get(section);
    return page ? t(page.title) : section;
}

export function organizationSectionIcon(section: OrganizationSection): LucideIcon {
    if (section === "recon") return Telescope;
    if (section === "settings") return Settings;
    return PAGES.get(section)?.icon ?? Settings;
}

export function usePluginName(): (id: string) => string {
    const plugins = usePlugins().data;
    return (id) => plugins?.find((p) => p.id === id)?.name ?? id;
}

/** 顶栏里的标签：左栏当前一项下的各个页面。 */
export function BlockTabs({ block, current }: { block: NavBlock; current: string }) {
    return (
        <SectionTabs
            inline
            label={block.label ?? ""}
            current={current}
            tabs={block.items.map(({ id, url, label, badge, count, live }) => ({
                key: id,
                href: url,
                label: (
                    <>
                        {label}
                        <NavMarks badge={badge} count={count} live={live} />
                    </>
                ),
            }))}
        />
    );
}

/** 设置页的标签行：每个设置页一个标签。 */
export function SettingsTabs({ pathname }: { pathname: string }) {
    const t = useT();
    return (
        <SectionTabs
            center
            label={t("nav.settings")}
            current={settingsPageOf(pathname)?.id ?? ""}
            tabs={settingsSections.map((page) => ({
                key: page.id,
                href: page.url,
                label: t(page.title),
                icon: page.icon,
            }))}
        />
    );
}

/** 规则目录（指纹，Expkit）与其录入的标签行；待处理的录入数写在“录入”上，顶栏里规则目录名后的同一个数即由此而来。 */
export function RuleTabs({ page, current, badge }: { page: NavItem; current: string; badge?: NavBadge }) {
    const t = useT();
    return (
        <SectionTabs
            label={t(page.title)}
            current={current}
            tabs={[
                { key: page.id, href: page.url, label: t("nav.tab.rules") },
                ...(page.pages ?? []).map((sub) => ({
                    key: sub.id,
                    href: sub.url,
                    label: (
                        <>
                            {t("nav.tab.intakes")}
                            {badge ? (
                                <CountBadge size="sm" variant="warning" title={badge.hint}>
                                    <span aria-hidden>{badge.value}</span>
                                    <span className="sr-only">{badge.hint}</span>
                                </CountBadge>
                            ) : null}
                        </>
                    ),
                })),
            ]}
        />
    );
}
