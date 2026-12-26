import { SessionName } from "@/agent/lib/names";
import { sessionHref } from "@/lib/console";
import { MessageSquare, Minimize2 } from "lucide-react";
import { Link } from "@/navigation";
import * as React from "react";
import { CategoryTag, textLink } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { CodeBlock } from "@ocellus/design";
import { CopyButton } from "@ocellus/design";
import { Dialog, DialogBody, DialogContent, DialogHeader, DialogTitle } from "@ocellus/design";
import { Skeleton } from "@ocellus/design";
import { type T, type TKey, useT } from "@/i18n";
import type { AgentFailedRequest, FailedRequestAttempt, FailedRequestCause } from "@/agent/lib/types";
import { formatBytes, formatDuration, formatTime, formatTimeTZ } from "@ocellus/design";
import { useFailedRequest, useProviders } from "@/agent/lib/client";
import { cn } from "@ocellus/design";

const FAILURE_CAUSES: Record<FailedRequestCause, [TKey, TKey]> = {
    auth: ["failure.auth", "failure.auth.hint"],
    billing: ["failure.billing", "failure.billing.hint"],
    rate_limit: ["failure.rate_limit", "failure.rate_limit.hint"],
    server: ["failure.server", "failure.server.hint"],
    invalid_request: ["failure.invalid_request", "failure.invalid_request.hint"],
    context_window: ["failure.context_window", "failure.context_window.hint"],
    network: ["failure.network", "failure.network.hint"],
    timeout: ["failure.timeout", "failure.timeout.hint"],
    malformed: ["failure.malformed", "failure.malformed.hint"],
    other: ["failure.other", "failure.other.hint"],
};

export function failureCause(t: T, cause: string): { label: string; hint: string } | undefined {
    const keys = FAILURE_CAUSES[cause as FailedRequestCause];
    return keys ? { label: t(keys[0]), hint: t(keys[1]) } : undefined;
}

/** 失败模型请求详情弹窗；inSession 为 true 时隐藏跳转会话链接。 */
export function FailedRequestDialog({
    id,
    inSession = false,
    onClose,
}: {
    id: number | null;
    inSession?: boolean;
    onClose: () => void;
}) {
    const t = useT();
    const res = useFailedRequest(id);
    const f = res.data?.id === id ? res.data : null;
    return (
        <Dialog open={id !== null} onOpenChange={(open) => !open && onClose()}>
            <DialogContent size="lg" tall aria-describedby={undefined}>
                <DialogHeader>
                    <DialogTitle>{(f && failureCause(t, f.cause)?.label) || t("failure.other")}</DialogTitle>
                </DialogHeader>
                <DialogBody error={res.error}>
                    {f ? <Detail f={f} inSession={inSession} /> : res.error ? null : <Skeleton className="h-48" />}
                </DialogBody>
            </DialogContent>
        </Dialog>
    );
}

function Detail({ f, inSession }: { f: AgentFailedRequest; inSession: boolean }) {
    const t = useT();
    const cause = failureCause(t, f.cause) ?? { label: t("failure.other"), hint: t("failure.other.hint") };
    const said = React.useMemo(() => providerSaid(f.response_body ?? ""), [f.response_body]);
    const req = React.useMemo(() => requestShape(f.request_body ?? ""), [f.request_body]);
    const retries = f.attempts.length - 1;
    const tailOnly = f.response_size > new Blob([f.response_body ?? ""]).size;
    const provider = useProviders(f.provider_id > 0).data?.find((p) => p.id === f.provider_id);

    return (
        <div className="flex flex-col gap-5">
            <div className="flex flex-col gap-3">
                <p className="text-sm text-muted-foreground">{cause.hint}</p>
                <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 gap-y-1.5 text-xs">
                    {f.model ? (
                        <Row label={t("meta.model")}>
                            <span className="font-mono select-text">{f.model}</span>
                        </Row>
                    ) : null}
                    {provider ? <Row label={t("failure.provider")}>{provider.name}</Row> : null}
                    <Row label={t("failure.at")}>
                        <span className="tabular-nums">{formatTimeTZ(f.created_at)}</span>
                    </Row>
                    <Row label={t("failure.status")}>
                        {f.http_status ? `HTTP ${f.http_status}` : t("failure.noResponse")}
                    </Row>
                    {said ? (
                        <Row label={t("failure.providerSaid")}>
                            <span className="break-words text-foreground select-text">{said}</span>
                        </Row>
                    ) : null}
                    <Row label={t("failure.retries")}>
                        {retries > 0 ? t("failure.retriedFailed", { count: retries }) : t("failure.noRetries")}
                    </Row>
                    <Row label={t("failure.call")}>
                        <CategoryTag icon={f.kind === "compaction" ? Minimize2 : MessageSquare}>
                            {f.kind === "compaction" ? t("failure.call.compaction") : t("failure.call.reply")}
                        </CategoryTag>
                    </Row>
                    {f.request_id ? (
                        <Row label={t("failure.requestId")}>
                            <span className="inline-flex items-center gap-1 font-mono">
                                {f.request_id}
                                <CopyButton value={f.request_id} label={t("failure.copyRequestId")} />
                            </span>
                        </Row>
                    ) : null}
                    {inSession ? null : (
                        <Row label={t("failure.session")}>
                            <Link href={sessionHref(f.session_id, f.workspace_id)} className={textLink}>
                                <SessionName id={f.session_id} />
                            </Link>
                        </Row>
                    )}
                </dl>
            </div>

            <Section title={t("failure.error")}>
                <pre className="font-mono text-xs leading-5 break-all whitespace-pre-wrap text-danger select-text">
                    {f.error}
                </pre>
            </Section>

            {f.attempts.length > 1 ? (
                <Section title={t("failure.attempts")}>
                    <ol className="flex flex-col gap-1 text-xs">
                        {f.attempts.map((a, i) => (
                            <AttemptRow key={a.at} n={i + 1} a={a} />
                        ))}
                    </ol>
                </Section>
            ) : null}

            <Section title={t("failure.response")}>
                {f.response_body ? (
                    <CodeBlock
                        title={t("failure.responseBody")}
                        value={pretty(f.response_body)}
                        lang={isJSON(f.response_body) ? "json" : undefined}
                        label={
                            tailOnly
                                ? t("failure.responseTail", {
                                      kept: formatBytes(new Blob([f.response_body]).size),
                                      total: formatBytes(f.response_size),
                                  })
                                : undefined
                        }
                    />
                ) : (
                    <p className="text-xs text-subtle-foreground">
                        {f.http_status ? t("failure.responseEmpty") : t("failure.noResponse")}
                    </p>
                )}
                {f.response_headers && Object.keys(f.response_headers).length ? (
                    <CodeBlock title={t("failure.responseHeaders")} value={headerText(f.response_headers)} />
                ) : null}
            </Section>

            <Section title={t("failure.request")}>
                <p className="font-mono text-xs break-all text-muted-foreground select-text">
                    POST {f.url || EMPTY_TEXT}
                </p>
                {f.request_body ? (
                    <CodeBlock
                        title={t("failure.requestBody")}
                        value={pretty(f.request_body)}
                        lang="json"
                        label={requestLabel(t, f, req)}
                    />
                ) : null}
                {f.request_headers && Object.keys(f.request_headers).length ? (
                    <CodeBlock title={t("failure.requestHeaders")} value={headerText(f.request_headers)} />
                ) : null}
            </Section>
        </div>
    );
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <>
            <dt className="text-subtle-foreground">{label}</dt>
            <dd className="min-w-0 text-muted-foreground">{children}</dd>
        </>
    );
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
    return (
        <section className="flex flex-col gap-2 [&>.not-md]:my-0">
            <h3 className="text-xs font-medium text-subtle-foreground">{title}</h3>
            {children}
        </section>
    );
}

function AttemptRow({ n, a }: { n: number; a: FailedRequestAttempt }) {
    const t = useT();
    return (
        <li className="flex min-w-0 items-baseline gap-3">
            <span className="w-10 shrink-0 text-subtle-foreground">{t("failure.attempt", { n })}</span>
            <span className="shrink-0 tabular-nums text-muted-foreground">{formatTime(a.at).slice(11)}</span>
            <span className="w-16 shrink-0 truncate text-right tabular-nums text-muted-foreground">
                {formatDuration(t, a.ms, "milliseconds")}
            </span>
            <span className={cn("w-8 shrink-0 tabular-nums", a.status ? "text-danger" : "text-subtle-foreground")}>
                {a.status || EMPTY_TEXT}
            </span>
            <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground">{a.error}</span>
        </li>
    );
}

function requestLabel(t: T, f: AgentFailedRequest, req: RequestShape | null): React.ReactNode {
    const parts = [formatBytes(f.request_size)];
    if (req) {
        parts.push(
            f.messages_omitted
                ? t("failure.omitted", { omitted: f.messages_omitted, kept: req.messages })
                : t("failure.messages", { count: req.messages }),
        );
        if (req.tools) parts.push(t("failure.tools", { count: req.tools }));
    }
    return (
        <span className="flex gap-3">
            {parts.map((p) => (
                <span key={p}>{p}</span>
            ))}
        </span>
    );
}

interface RequestShape {
    messages: number;
    tools: number;
}

function requestShape(body: string): RequestShape | null {
    try {
        const v = JSON.parse(body) as { messages?: unknown[]; tools?: unknown[] };
        return { messages: v.messages?.length ?? 0, tools: v.tools?.length ?? 0 };
    } catch {
        return null;
    }
}

/** 从 JSON 错误体或末条 SSE data 事件中提取供应商错误信息。 */
function providerSaid(body: string): string {
    const from = (text: string) => {
        try {
            const v = JSON.parse(text) as { error?: { type?: string; code?: string; message?: string } };
            const e = v.error;
            if (!e) return "";
            const kind = e.type || e.code || "";
            return [kind, e.message].filter(Boolean).join(": ");
        } catch {
            return "";
        }
    };
    const whole = from(body);
    if (whole) return whole;
    const lines = body.split("\n");
    for (let i = lines.length - 1; i >= 0; i--) {
        const ln = lines[i].trim();
        if (!ln.startsWith("data:")) continue;
        const said = from(ln.slice(5).trim());
        if (said) return said;
    }
    return "";
}

function isJSON(s: string): boolean {
    try {
        JSON.parse(s);
        return true;
    } catch {
        return false;
    }
}

function pretty(s: string): string {
    try {
        return JSON.stringify(JSON.parse(s), null, 2);
    } catch {
        return s;
    }
}

function headerText(h: Record<string, string>): string {
    return Object.keys(h)
        .sort()
        .map((k) => `${k}: ${h[k]}`)
        .join("\n");
}
