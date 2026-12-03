import { CircleX, RotateCcw, TriangleAlert } from "lucide-react";
import { Link } from "@/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Button } from "@ocellus/design";
import { retrySession } from "@/agent/lib/client";
import { endReasonText } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { formatClock, formatDuration } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { type Locale, type T, useLocale, useT } from "@/i18n";
import { useNow } from "@ocellus/design";

export function sinceFailure(t: T, at: string, now: number): string {
    return t("failure.since", { span: formatDuration(t, now - Date.parse(at)) });
}

export interface FailureState {
    /** true 表示尚有自动重试计划, 隐藏手动重试按钮. */
    pending: boolean;
    retry: string;
    reason: string;
    meta: string[];
}

export function failureOf(t: T, locale: Locale, session: AgentSession, now: number): FailureState | null {
    const plan = session.retry_plan;
    const at = session.errored_at;
    if (!plan && !at) return null;
    const pending = plan ? plan.attempt <= plan.max : false;
    const due = plan ? Date.parse(plan.next_at) <= now : false;
    const retry = pending
        ? due
            ? t("retry.running", { n: plan?.attempt ?? 1 })
            : t("retry.scheduled", {
                  count: (plan?.attempt ?? 1) - 1,
                  n: plan?.attempt ?? 1,
                  time: formatClock(locale, plan?.next_at, true),
              })
        : plan
          ? t("retry.exhausted", { max: plan.max })
          : "";
    return {
        pending,
        retry,
        reason: (at && session.error) || endReasonText(t, session.end_reason),
        meta: at
            ? [session.error_model, formatClock(locale, at, true), pending ? "" : sinceFailure(t, at, now)].filter(
                  (x): x is string => Boolean(x),
              )
            : [],
    };
}

/** 重试当前轮次 (经 session.input 事件触发所属团队 Automator 同步恢复). */
export function useRetrySession(session: AgentSession, onRetried?: () => void) {
    const t = useT();
    const [busy, setBusy] = React.useState(false);
    const retry = async () => {
        setBusy(true);
        const res = await retrySession(session.id);
        setBusy(false);
        if (!res.ok) return void toast.error(t("retry.failed", { error: res.message }));
        onRetried?.();
    };
    return { busy, retry };
}

const toneBox = {
    danger: "ring-danger-line [&_[data-tone]]:text-danger",
    warning: "ring-warning-line [&_[data-tone]]:text-warning",
};

export function NoticeRow({
    tone,
    action,
    children,
}: {
    tone: "danger" | "warning";
    action?: React.ReactNode;
    children: React.ReactNode;
}) {
    const Icon = tone === "danger" ? CircleX : TriangleAlert;
    return (
        <div
            className={cn(
                "flex min-w-0 items-center gap-2.5 rounded-xl bg-background py-[9px] pr-2.5 pl-3.5 text-sm ring-1 ring-inset",
                toneBox[tone],
            )}
        >
            <Icon data-tone aria-hidden className="size-4 shrink-0" />
            <p className="min-w-0 flex-1 text-foreground select-text">{children}</p>
            {action}
        </div>
    );
}

/** 会话失败提示条; 传入 label 时渲染为概览页单行紧凑条 (自动重试等待中隐藏). */
export function FailureBanner({
    session,
    onRetried,
    label,
    href,
}: {
    session: AgentSession;
    onRetried?: () => void;
    label?: string;
    href?: string;
}) {
    const t = useT();
    const locale = useLocale();
    const now = useNow();
    const { busy, retry } = useRetrySession(session, onRetried);
    const f = failureOf(t, locale, session, now);
    if (!f) return null;
    const button = f.pending ? null : (
        <Button size="xs" variant="outline" busy={busy} onClick={() => void retry()} className="shrink-0">
            <RotateCcw />
            {label ? t("retry.short") : t("retry.round")}
        </Button>
    );
    if (label) {
        if (f.pending) return null;
        return (
            <NoticeRow tone="danger" action={button}>
                <b data-tone className="font-semibold">
                    {href ? (
                        <Link href={href} className="rounded-sm transition-opacity hover:opacity-80 focus-ring">
                            {label}
                        </Link>
                    ) : (
                        label
                    )}
                    {t("failure.runFailed")}
                </b>{" "}
                {f.reason}
                {f.retry ? <span className="ml-2 text-muted-foreground">{f.retry}</span> : null}
            </NoticeRow>
        );
    }
    const Icon = f.pending ? TriangleAlert : CircleX;
    return (
        <div
            className={cn(
                "mb-2 flex items-start gap-2.5 rounded-xl bg-background px-3.5 py-3 text-sm ring-1 ring-inset",
                toneBox[f.pending ? "warning" : "danger"],
            )}
        >
            <Icon data-tone aria-hidden className="mt-0.5 size-4 shrink-0" />
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                <p className="text-foreground select-text">
                    <b data-tone className="font-semibold">
                        {f.retry || t("failure.roundFailed")}
                    </b>
                    {f.reason ? <span className="wrap-anywhere">{`: ${f.reason}`}</span> : null}
                </p>
                {f.meta.length ? (
                    <span className="flex flex-wrap gap-x-3 text-xs text-muted-foreground">
                        {f.meta.map((m) => (
                            <span key={m}>{m}</span>
                        ))}
                    </span>
                ) : null}
                {button ? <span className="flex gap-1.5">{button}</span> : null}
            </div>
        </div>
    );
}
