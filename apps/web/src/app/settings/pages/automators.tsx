import { Users } from "lucide-react";
import { useCatalogTeams } from "@/agent/lib/client";
import type { CatalogTeam } from "@/agent/lib/types";
import { page, SkeletonLines } from "@ocellus/design";
import { ListEmpty } from "@ocellus/design";
import { ListLine, ListLineRow } from "@ocellus/design";
import { PageHeader } from "@ocellus/design";
import { SourceTag } from "@ocellus/design";
import { useT } from "@/i18n";

export default function AutomatorsPage() {
    const t = useT();
    const teams = useCatalogTeams();
    const list = teams.data ?? [];

    return (
        <div className={page}>
            <PageHeader title={t("settings.automators")} description={t("settings.automators.description")} />
            {teams.error && !teams.data ? (
                <ListEmpty kind="error" message={teams.error} onRetry={teams.reload} />
            ) : teams.loading && !teams.data ? (
                <SkeletonLines lines={4} />
            ) : list.length === 0 ? (
                <ListEmpty kind="never" icon={Users} noun={t("settings.automators.nouns")} />
            ) : (
                <ListLine>
                    {list.map((tm) => (
                        <CatalogTeamRow key={tm.key} team={tm} />
                    ))}
                </ListLine>
            )}
        </div>
    );
}

function CatalogTeamRow({ team: tm }: { team: CatalogTeam }) {
    return (
        <ListLineRow
            href={tm.has_templates ? "/settings/teams" : undefined}
            chevron={tm.has_templates}
            chevronSlot
            lead={<Users aria-hidden className="size-4 shrink-0 text-muted-foreground" />}
            title={
                <span className="flex min-w-0 items-baseline gap-2">
                    <span className="truncate">{tm.name}</span>
                    <span className="max-w-[50%] shrink-0 truncate font-mono text-2xs font-normal text-subtle-foreground select-text">
                        {tm.key}
                    </span>
                </span>
            }
            sub={
                tm.description ? (
                    <span className="block truncate text-xs text-subtle-foreground">{tm.description}</span>
                ) : undefined
            }
            meta={<SourceTag source="plugin" name={tm.plugin} />}
        />
    );
}
