import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { HelpCircle } from "lucide-react";
import { type TKey, useT } from "@/i18n";

export interface DSLObjectGroup {
    object: string;
    labelKey: TKey;
    fields: Array<{ field: string; labelKey: TKey }>;
}

export const DSL_OBJECT_GROUPS: DSLObjectGroup[] = [
    {
        object: "host",
        labelKey: "dsl.obj.host",
        fields: [
            { field: "host.ip", labelKey: "dsl.field.host.ip" },
            { field: "host.network", labelKey: "dsl.field.host.network" },
            { field: "host.tcp_port", labelKey: "dsl.field.host.tcp_port" },
            { field: "host.udp_port", labelKey: "dsl.field.host.udp_port" },
            { field: "host.port", labelKey: "dsl.field.host.port" },
            { field: "host.transport", labelKey: "dsl.field.host.transport" },
            { field: "host.hostname", labelKey: "dsl.field.host.hostname" },
            { field: "host.asn", labelKey: "dsl.field.host.asn" },
            { field: "host.asn_name", labelKey: "dsl.field.host.asn_name" },
            { field: "host.country", labelKey: "dsl.field.host.country" },
            { field: "host.os", labelKey: "dsl.field.host.os" },
        ],
    },
    {
        object: "service",
        labelKey: "dsl.obj.service",
        fields: [
            { field: "service.protocol", labelKey: "dsl.field.service.protocol" },
            { field: "service.security", labelKey: "dsl.field.service.security" },
            { field: "service.status", labelKey: "dsl.field.service.status" },
            { field: "service.banner", labelKey: "dsl.field.service.banner" },
            { field: "service.banner.hash", labelKey: "dsl.field.service.banner.hash" },
            { field: "service.app", labelKey: "dsl.field.service.app" },
        ],
    },
    {
        object: "http",
        labelKey: "dsl.obj.http",
        fields: [
            { field: "http.status_code", labelKey: "dsl.field.http.status_code" },
            { field: "http.header", labelKey: "dsl.field.http.header" },
            { field: "http.header.hash", labelKey: "dsl.field.http.header.hash" },
            { field: "http.body.content", labelKey: "dsl.field.http.body.content" },
            { field: "http.body.title", labelKey: "dsl.field.http.body.title" },
            { field: "http.body.hash", labelKey: "dsl.field.http.body.hash" },
            { field: "http.icon.hash", labelKey: "dsl.field.http.icon.hash" },
            { field: "http.icon.md5", labelKey: "dsl.field.http.icon.md5" },
            { field: "http.icon.sha256", labelKey: "dsl.field.http.icon.sha256" },
        ],
    },
    {
        object: "tls",
        labelKey: "dsl.obj.tls",
        fields: [
            { field: "tls.version", labelKey: "dsl.field.tls.version" },
            { field: "tls.cipher", labelKey: "dsl.field.tls.cipher" },
        ],
    },
    {
        object: "cert",
        labelKey: "dsl.obj.cert",
        fields: [
            { field: "cert.subject", labelKey: "dsl.field.cert.subject" },
            { field: "cert.issuer", labelKey: "dsl.field.cert.issuer" },
            { field: "cert.san", labelKey: "dsl.field.cert.san" },
            { field: "cert.serial", labelKey: "dsl.field.cert.serial" },
            { field: "cert.sha256", labelKey: "dsl.field.cert.sha256" },
        ],
    },
    {
        object: "asset",
        labelKey: "dsl.obj.asset",
        fields: [
            { field: "asset.kind", labelKey: "dsl.field.asset.kind" },
            { field: "asset.network_id", labelKey: "dsl.field.asset.network_id" },
            { field: "asset.organization_id", labelKey: "dsl.field.asset.organization_id" },
            { field: "asset.after", labelKey: "dsl.field.asset.after" },
            { field: "asset.before", labelKey: "dsl.field.asset.before" },
        ],
    },
];

export function DSLHelpPopover({ onInsert }: { onInsert: (field: string) => void }) {
    const t = useT();
    const dslOps: Array<[string, string]> = [
        ["&&", t("assets.dsl.op.and")],
        ["||", t("assets.dsl.op.or")],
        ["==", t("assets.dsl.op.eq")],
        ["*=", t("assets.dsl.op.glob")],
        ["!=", t("assets.dsl.op.not")],
    ];

    return (
        <Popover>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    aria-label={t("assets.dsl.title")}
                    title={t("assets.dsl.title")}
                    className="focus-ring flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-sm text-subtle-foreground transition-colors hover:text-foreground"
                >
                    <HelpCircle className="size-3.5" />
                </button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-[min(100vw-2rem,520px)] p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-xs font-medium text-foreground">{t("assets.dsl.title")}</span>
                    <span className="flex flex-wrap items-center gap-1 text-2xs text-muted-foreground">
                        {dslOps.map(([op, label]) => (
                            <span key={op} className="inline-flex h-5 items-center gap-1 rounded-sm bg-muted px-1.5">
                                <span className="font-mono">{op}</span>
                                {label}
                            </span>
                        ))}
                    </span>
                </div>
                <div className="mt-2.5 flex max-h-80 flex-col gap-2.5 overflow-y-auto pr-1">
                    {DSL_OBJECT_GROUPS.map((group) => (
                        <div key={group.object} className="flex flex-col gap-0.5">
                            <div className="flex items-baseline gap-1.5 px-1.5 text-2xs font-medium text-subtle-foreground">
                                <span className="font-mono">{group.object}</span>
                                <span>{t(group.labelKey)}</span>
                            </div>
                            {group.fields.map((item) => (
                                <button
                                    key={item.field}
                                    type="button"
                                    onClick={() => onInsert(item.field)}
                                    className="focus-ring grid cursor-pointer grid-cols-[176px_1fr] gap-2 rounded-sm px-1.5 py-1 text-left text-xs transition-colors hover:bg-fill"
                                >
                                    <span className="font-mono whitespace-nowrap text-foreground">{item.field}</span>
                                    <span className="text-muted-foreground">{t(item.labelKey)}</span>
                                </button>
                            ))}
                        </div>
                    ))}
                </div>
                <p className="mt-2 border-t border-border pt-2 text-2xs text-muted-foreground">
                    {t("assets.dsl.note")}
                </p>
                <p className="mt-1 text-2xs text-subtle-foreground">{t("assets.dsl.clickHint")}</p>
            </PopoverContent>
        </Popover>
    );
}
