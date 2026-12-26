import {
    CategoryTag,
    cellLink,
    cn,
    CodeBlock,
    CopyButton,
    CountBadge,
    ListLine,
    ListLineRow,
    titleLink,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { Boxes, Globe, Radio } from "lucide-react";
import type * as React from "react";
import { CertExpiredBadge, CertSANTag, HttpMethodBadge } from "@/ocellus/components/status";
import { useT } from "@/i18n";
import type { AssetDetail, AssetKind, PathRecord, Related, RelatedItem } from "@/ocellus/lib/client";
import { Link } from "@/navigation";

const bracketed = (host: string) => (host.includes(":") && !host.startsWith("[") ? `[${host}]` : host);

export function hostPort(host: string, port: number): string {
    return `${bracketed(host)}:${port}`;
}

/** 组装 Web URL，自动包裹 IPv6 并省略协议默认端口。 */
export function webURL(scheme: "http" | "https", host: string, port: number, path = "/"): string {
    const authority = port > 0 && port !== (scheme === "https" ? 443 : 80) ? hostPort(host, port) : bracketed(host);
    return `${scheme}://${authority}${path.startsWith("/") ? path : `/${path}`}`;
}

export function asnText(asn?: number | null): string {
    return asn ? `AS${asn}` : EMPTY_TEXT;
}

export function shortHash(hash?: string, n = 16): string {
    if (!hash) return "-";
    return hash.length > n ? `${hash.slice(0, n)}...` : hash;
}

export const hostHref = (host: string) => `/hosts/${encodeURIComponent(host)}`;

export function targetOf(row: { kind: AssetKind; id: number; ip?: string; hostname?: string; port: number }): {
    label: string;
    href: string;
} {
    const host = row.kind === "site" ? (row.hostname ?? "") : (row.ip ?? "");
    return { label: hostPort(host, row.port), href: `/assets/${row.id}` };
}

export function webURLOf(row: {
    kind: AssetKind;
    ip?: string;
    hostname?: string;
    port: number;
    protocol?: string;
}): string | undefined {
    if (row.protocol !== "http" && row.protocol !== "https") return undefined;
    const host = row.kind === "site" ? (row.hostname ?? "") : (row.ip ?? "");
    return host ? webURL(row.protocol, host, row.port) : undefined;
}

export function dslQuote(val: string): string {
    return `"${val.replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;
}

export interface KV {
    label: string;
    value?: React.ReactNode;
    mono?: boolean;
    wide?: boolean;
}

export function KeyValueGrid({ items, className }: { items: KV[]; className?: string }) {
    return (
        <dl className={cn("flex flex-wrap gap-x-10 gap-y-3", className)}>
            {items.map((it) => (
                <div key={it.label} className={cn("flex min-w-0 max-w-full flex-col gap-0.5", it.wide && "basis-full")}>
                    <dt className="text-xs text-muted-foreground">{it.label}</dt>
                    <dd className={cn("flex min-h-5 min-w-0 items-center break-words text-sm", it.mono && "font-mono")}>
                        {it.value === undefined || it.value === null || it.value === "" ? (
                            <span className="text-muted-foreground">{EMPTY_TEXT}</span>
                        ) : (
                            <span className="min-w-0 max-w-full">{it.value}</span>
                        )}
                    </dd>
                </div>
            ))}
        </dl>
    );
}

/** 可复制值（带 href 时为链接）；asTitle 决定链接样式，facts 拼入悬停提示。 */
export function CopyValue({
    value,
    short,
    href,
    asTitle = false,
    facts,
    className,
}: {
    value: string;
    short?: string;
    href?: string;
    asTitle?: boolean;
    facts?: Array<string | null | undefined | false>;
    className?: string;
}) {
    const text = short ?? value;
    const hint = [value, ...(facts ?? [])].filter(Boolean).join("\n");
    return (
        <span className={cn("group/copy inline-flex min-w-0 max-w-full items-center gap-0.5", className)}>
            {href ? (
                <Link
                    href={href}
                    title={hint}
                    onClick={(e) => e.stopPropagation()}
                    className={cn("truncate", asTitle ? titleLink : cellLink)}
                >
                    {text}
                </Link>
            ) : (
                <span title={hint} className="truncate">
                    {text}
                </span>
            )}
            <CopyButton
                value={value}
                className="size-4 opacity-0 transition-opacity group-hover/copy:opacity-100 focus-visible:opacity-100"
            />
        </span>
    );
}

export function StatusDot({ status }: { status: string }) {
    const t = useT();
    const tone = status === "alive" ? "bg-success" : status === "dead" ? "bg-danger" : "bg-muted-foreground";
    const label = status === "alive" ? t("status.alive") : status === "dead" ? t("status.dead") : t("status.unknown");
    return (
        <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <span className={cn("size-1.5 rounded-full", tone)} aria-hidden />
            {label}
        </span>
    );
}

export function HttpStatus({ code }: { code?: number | null }) {
    if (code == null) return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    return (
        <span
            className={cn("text-xs tabular-nums", code >= 500 ? "font-medium text-danger" : "text-muted-foreground")}
            title={`HTTP ${code}`}
        >
            {code}
        </span>
    );
}

export function KindIcon({ kind, className }: { kind: AssetKind; className?: string }) {
    const t = useT();
    const Glyph = kind === "site" ? Globe : Radio;
    return (
        <Glyph
            className={cn("size-3.5 shrink-0 text-muted-foreground", className)}
            aria-label={kind === "site" ? t("assets.kind.site") : t("assets.kind.endpoint")}
        />
    );
}

const asIs = (href: string) => href;

const TECH_SHOWN = 2;

/** 资产技术标签列表，列出前两个与其余的个数；at 将全局路径映射至当前外框（如组织内）。 */
export function TechList({ items, at = asIs }: { items?: string[] | null; at?: (href: string) => string }) {
    const list = items ?? [];
    if (list.length === 0) return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    return (
        <div className="flex min-w-0 flex-nowrap items-center gap-1 overflow-hidden" title={list.join(", ")}>
            {list.slice(0, TECH_SHOWN).map((tag) => (
                <Link
                    key={tag}
                    href={at(`/assets?q=${encodeURIComponent(`service.app==${dslQuote(tag)}`)}`)}
                    onClick={(e) => e.stopPropagation()}
                    className="focus-ring inline-flex min-w-0 rounded-full"
                >
                    <CategoryTag
                        icon={Boxes}
                        className="max-w-[120px] min-w-0 shrink hover:bg-fill hover:text-foreground"
                    >
                        <span className="truncate">{tag}</span>
                    </CategoryTag>
                </Link>
            ))}
            {list.length > TECH_SHOWN ? <CountBadge size="sm">+{list.length - TECH_SHOWN}</CountBadge> : null}
        </div>
    );
}

/** 详情页里的接口路径，一行一条。 */
export function PathLines({ items }: { items: PathRecord[] }) {
    return (
        <ListLine>
            {items.map((p) => (
                <ListLineRow
                    key={p.id}
                    triggerClassName="py-2"
                    lead={
                        <span className="w-16 shrink-0">
                            <HttpMethodBadge method={p.method} />
                        </span>
                    }
                    title={
                        <span className="block truncate font-mono text-xs font-normal">
                            {(p.port > 0 ? hostPort(p.host, p.port) : p.host) + p.path}
                        </span>
                    }
                    meta={
                        p.description ? (
                            <span className="max-w-xs truncate font-sans text-xs text-muted-foreground">
                                {p.description}
                            </span>
                        ) : undefined
                    }
                />
            ))}
        </ListLine>
    );
}

export function hasHTTP(o: AssetDetail): boolean {
    return Boolean(o.http_status_code || o.http_title || hasHTTPDetail(o));
}

export function hasHTTPDetail(o: AssetDetail): boolean {
    return Boolean(
        o.http_headers || o.http_body || o.body_sha256 || o.icon_hash != null || o.icon_md5 || o.icon_sha256,
    );
}

export function hasTLS(o: AssetDetail): boolean {
    return Boolean(o.certificate || o.tls_version || o.tls_cipher);
}

const present = (it: KV) => it.value !== undefined && it.value !== null && it.value !== "" && it.value !== false;

export function HttpBlock({ o, headline = true }: { o: AssetDetail; headline?: boolean }) {
    const t = useT();
    const items: KV[] = [
        ...(headline
            ? [
                  {
                      label: t("detail.kv.statusCode"),
                      value: o.http_status_code ? <HttpStatus code={o.http_status_code} /> : undefined,
                  },
                  { label: t("detail.kv.title"), value: o.http_title, wide: true },
              ]
            : []),
        {
            label: t("detail.http.bodySha"),
            value: o.body_sha256 ? (
                <CopyValue value={o.body_sha256} short={shortHash(o.body_sha256, 16)} className="font-mono" />
            ) : undefined,
        },
        {
            label: t("detail.http.headerSha"),
            value: o.headers_sha256 ? (
                <CopyValue value={o.headers_sha256} short={shortHash(o.headers_sha256, 16)} className="font-mono" />
            ) : undefined,
        },
        {
            label: t("detail.http.iconHash"),
            value: o.icon_hash != null ? String(o.icon_hash) : undefined,
            mono: true,
        },
    ].filter(present);

    return (
        <div className="flex flex-col gap-4">
            {items.length > 0 ? <KeyValueGrid items={items} /> : null}
            {o.http_headers ? <CodeBlock lang="http" title={t("detail.http.headers")} value={o.http_headers} /> : null}
            {o.http_body ? <CodeBlock lang="html" title={t("detail.http.body")} value={o.http_body} /> : null}
        </div>
    );
}

export function BannerBlock({ o }: { o: AssetDetail }) {
    if (!o.raw_banner) return null;
    const title = o.banner_sha256 ? shortHash(o.banner_sha256, 16) : undefined;
    return <CodeBlock lang="banner" title={title} value={o.raw_banner} />;
}

/** 协议版本取值 tls1.2 / ssl3.0 显示为 TLS 1.2 / SSL 3.0。 */
const tlsVersionText = (v?: string | null) =>
    v?.replace(/^(tls|ssl)\s*v?/i, (_, p: string) => `${p.toUpperCase()} `) ?? v;

export function TlsBlock({ o }: { o: AssetDetail }) {
    const t = useT();
    const c = o.certificate;
    const expired = c?.not_after ? new Date(c.not_after).getTime() < Date.now() : false;
    const items: KV[] = [
        { label: t("detail.tls.version"), value: tlsVersionText(o.tls_version), mono: true },
        { label: t("detail.tls.cipher"), value: o.tls_cipher, mono: true },
    ].filter(present);

    const certItems: KV[] = c
        ? [
              {
                  label: t("detail.cert.subject"),
                  value: c.subject ? <CopyValue value={c.subject} className="font-mono" /> : undefined,
                  wide: true,
              },
              {
                  label: t("detail.cert.issuer"),
                  value: c.issuer ? <CopyValue value={c.issuer} className="font-mono" /> : undefined,
                  wide: true,
              },
              {
                  label: t("detail.cert.validity"),
                  mono: true,
                  value:
                      c.not_before || c.not_after ? (
                          <span className="inline-flex flex-wrap items-center gap-2">
                              <span>
                                  {(c.not_before ?? "").slice(0, 10)} - {(c.not_after ?? "").slice(0, 10)}
                              </span>
                              {expired ? <CertExpiredBadge label={t("detail.cert.expired")} /> : null}
                          </span>
                      ) : undefined,
              },
              {
                  label: t("detail.cert.serial"),
                  value: c.serial ? (
                      <CopyValue value={c.serial} short={shortHash(c.serial, 20)} className="font-mono" />
                  ) : undefined,
              },
              {
                  label: "SHA-256",
                  value: <CopyValue value={c.sha256} short={shortHash(c.sha256, 20)} className="font-mono" />,
              },
              {
                  label: t("detail.cert.san"),
                  wide: true,
                  value: c.sans.length ? (
                      <div className="flex flex-wrap gap-1">
                          {c.sans.map((s) => (
                              <CertSANTag key={s} value={s} />
                          ))}
                      </div>
                  ) : undefined,
              },
          ].filter(present)
        : [];

    return (
        <div className="flex flex-col gap-4">
            {items.length > 0 ? <KeyValueGrid items={items} /> : null}
            {c ? (
                <div className="flex flex-col gap-2">
                    <div className="text-xs font-medium text-muted-foreground">{t("detail.cert.title")}</div>
                    <KeyValueGrid items={certItems} />
                </div>
            ) : null}
        </div>
    );
}

const relatedLinkClass =
    "focus-ring inline-flex h-5 items-center rounded-sm border border-border px-1.5 font-mono text-xs text-muted-foreground transition-colors hover:bg-fill hover:text-foreground";

function relatedLabel(it: RelatedItem): string {
    return it.kind === "site" ? hostPort(it.hostname ?? "", it.port) : hostPort(it.ip ?? "", it.port);
}

export function RelatedBlock({ related, at = asIs }: { related: Related; at?: (href: string) => string }) {
    const t = useT();
    const groups = [
        { label: t("detail.rel.cert"), items: related.by_certificate },
        { label: t("detail.rel.icon"), items: related.by_icon },
    ].filter((g) => g.items.length > 0);

    return (
        <div className="flex flex-col gap-3">
            {groups.map((g) => (
                <div key={g.label} className="flex flex-col gap-1.5 sm:flex-row sm:items-baseline sm:gap-3">
                    <span className="w-20 shrink-0 text-xs text-muted-foreground">{g.label}</span>
                    <div className="flex flex-wrap gap-1.5">
                        {g.items.map((it) => (
                            <Link key={`${it.kind}-${it.id}`} href={at(targetOf(it).href)} className={relatedLinkClass}>
                                {relatedLabel(it)}
                            </Link>
                        ))}
                    </div>
                </div>
            ))}
            {related.by_asn.length > 0 ? (
                <div className="flex flex-col gap-1.5 sm:flex-row sm:items-baseline sm:gap-3">
                    <span className="w-20 shrink-0 text-xs text-muted-foreground">{t("detail.rel.asn")}</span>
                    <div className="flex flex-wrap gap-1.5">
                        {related.by_asn.map((h) => (
                            <Link key={h.ip} href={at(hostHref(h.ip))} className={relatedLinkClass}>
                                {h.ip}
                            </Link>
                        ))}
                    </div>
                </div>
            ) : null}
        </div>
    );
}
