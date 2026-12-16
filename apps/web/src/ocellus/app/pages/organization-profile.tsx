import { CopyTitle, formatTime, formatTimeTZ } from "@ocellus/design";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { Fact } from "@/ocellus/components/detail";
import { useOrganizationWork, WorkingStatus } from "@/ocellus/components/working-status";
import { WorkspaceMark } from "@/window";

export function OrganizationProfile({
    organizationID,
    organization,
}: {
    organizationID: number;
    organization?: Organization;
}) {
    const t = useT();
    const name = organization?.name ?? `#${organizationID}`;
    const working = useOrganizationWork().byOrganization.get(organizationID)?.working ?? false;

    return (
        <section data-organization-profile="" className="flex min-w-0 items-start gap-5">
            <WorkspaceMark
                name={name}
                className="size-14 shrink-0 rounded-2xl border border-border-strong bg-background text-xl font-medium text-foreground"
            />
            <div className="flex min-w-0 flex-col gap-1.5">
                <div className="flex min-w-0 items-center gap-2.5">
                    <h2 className="flex min-w-0 text-2xl leading-tight font-medium text-foreground">
                        <CopyTitle text={name} />
                    </h2>
                    {working ? <WorkingStatus working /> : null}
                </div>
                {organization?.description ? (
                    <p className="max-w-[48rem] text-sm leading-relaxed text-pretty text-muted-foreground select-text">
                        {organization.description}
                    </p>
                ) : null}
                <dl className="flex min-w-0 flex-wrap items-baseline gap-x-4 gap-y-1 text-xs text-muted-foreground">
                    {organization ? (
                        <Fact label={t("organization.profile.created")} title={formatTimeTZ(organization.created_at)}>
                            {formatTime(organization.created_at).slice(0, 10)}
                        </Fact>
                    ) : null}
                </dl>
            </div>
        </section>
    );
}
