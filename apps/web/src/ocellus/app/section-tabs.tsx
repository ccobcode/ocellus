import { SectionTabs } from "@ocellus/design";
import { type LucideIcon, Settings, Telescope } from "lucide-react";
import * as React from "react";
import { type T, useT } from "@/i18n";
import { CONSOLE_NAV, NavBadgesContext } from "@/ocellus/app/console-layout";
import {
    ORGANIZATION_OWN_SECTIONS,
    ORGANIZATION_SECTIONS,
    type OrganizationSection,
    organizationHref,
} from "@/ocellus/app/places";
import { type NavItem, navText } from "@/window/sidebar/sidebar-items";

const MERGED = CONSOLE_NAV.flatMap((group) => group.items).filter((item): item is NavItem & { sections: NavItem[] } =>
    Boolean(item.sections),
);

const CONSOLE_PAGES = new Map<string, NavItem>(
    CONSOLE_NAV.flatMap((group) => group.items)
        .flatMap((item) => [item, ...(item.sections ?? [])])
        .map((item) => [item.id, item]),
);

type OwnSection = (typeof ORGANIZATION_OWN_SECTIONS)[number];
const isOwn = (section: OrganizationSection): section is OwnSection =>
    (ORGANIZATION_OWN_SECTIONS as readonly string[]).includes(section);

const consolePageOf = (section: OrganizationSection) => (isOwn(section) ? undefined : CONSOLE_PAGES.get(section));

export function organizationSectionLabel(t: T, section: OrganizationSection): string {
    const page = consolePageOf(section);
    return page ? navText(page, t) : t(`organization.tab.${section as OwnSection}`);
}

const OWN_ICONS: Record<OwnSection, LucideIcon> = { recon: Telescope, settings: Settings };

export function organizationSectionIcon(section: OrganizationSection): LucideIcon {
    return consolePageOf(section)?.icon ?? OWN_ICONS[section as OwnSection];
}

const inOrganization = (id: string): id is OrganizationSection =>
    (ORGANIZATION_SECTIONS as readonly string[]).includes(id);

function mergedOf(section: string, organization: boolean) {
    for (const item of MERGED) {
        const pages = organization ? item.sections.filter((s) => inOrganization(s.id)) : item.sections;
        if (pages.some((s) => s.id === section)) return { item, pages };
    }
    return null;
}

/** 查询组织分区所属的合成导航项 (仅保留组织内存在的子页), 不在合成项内时返回 null. */
export function organizationMergedItem(section: OrganizationSection) {
    const merged = mergedOf(section, true);
    return merged ? { id: merged.item.id, item: merged.item, keys: merged.pages.map((s) => s.id) } : null;
}

/** 返回合成页页头所需的 SectionTabs; 非合成项或当前作用域不足两页时返回 null. */
export function useSectionTabs(current: string, organizationID = 0): React.ReactNode {
    const t = useT();
    const badges = React.useContext(NavBadgesContext);
    const merged = mergedOf(current, organizationID > 0);
    if (!merged || merged.pages.length < 2) return null;
    return (
        <SectionTabs
            label={navText(merged.item, t)}
            current={current}
            tabs={merged.pages.map((page) =>
                organizationID > 0 && inOrganization(page.id)
                    ? {
                          key: page.id,
                          href: organizationHref(organizationID, page.id),
                          label: organizationSectionLabel(t, page.id),
                      }
                    : { key: page.id, href: page.url, label: navText(page, t), badge: badges[page.id] },
            )}
        />
    );
}
