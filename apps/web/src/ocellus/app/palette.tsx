import { useT } from "@/i18n";
import { targetOf } from "@/ocellus/components/asset-kit";
import { useRecordSearch } from "@/ocellus/lib/client";
import { findingStatusLabel } from "@/ocellus/app/pages/findings";
import { recordHref, soleOrganization } from "@/ocellus/app/places";
import { organizationSectionIcon } from "@/ocellus/app/section-tabs";
import { definePaletteSource, type PaletteContext, type PaletteRow } from "@/window";

const LIMIT = 4;

/** ⌘K 检索 Ocellus 自己的漏洞，主机与资产：在组织内只查本组织，其余页面跨组织查。 */
function useRecordGroups(ctx: PaletteContext) {
    const t = useT();
    const scope = ctx.workspaceID;
    const found = useRecordSearch(ctx.query, scope, LIMIT);
    if (!ctx.query) return { groups: [] };
    const findings = found.findings.map((f): PaletteRow => ({
        value: `finding:${f.id}`,
        workspaceID: f.organization_id,
        icon: organizationSectionIcon("findings"),
        title: f.title,
        hint: [t(`sev.${f.severity}` as "sev.critical"), findingStatusLabel(t, f.status), ctx.where(f.organization_id)],
        href: recordHref("finding", f.id, f.organization_id),
    }));
    const hosts = found.hosts.map((h): PaletteRow => ({
        value: `host:${h.id}`,
        icon: organizationSectionIcon("hosts"),
        title: h.key,
        mono: true,
        hint: scope > 0 ? [] : h.organizations.map(ctx.where),
        href: recordHref("host", h.key, scope || soleOrganization(h.organizations)),
    }));
    const assets = found.assets.map((a): PaletteRow => {
        const target = targetOf(a);
        return {
            value: `asset:${a.id}`,
            icon: organizationSectionIcon("assets"),
            title: target.label,
            mono: true,
            hint: [a.http_title, a.protocol],
            href: recordHref("asset", a.id, scope || soleOrganization(a.organizations)),
        };
    });
    return {
        busy: found.busy,
        groups: [
            { heading: t("nav.findings"), order: 20, rows: findings },
            { heading: t("nav.hosts"), order: 21, rows: hosts },
            { heading: t("nav.assets"), order: 22, rows: assets },
        ],
    };
}

/** Ocellus 界面登记的命令面板来源，在首次渲染前调用一次。 */
export function contributeOcellusPalette() {
    definePaletteSource("ocellus.records", { modes: ["all"], use: useRecordGroups });
}
