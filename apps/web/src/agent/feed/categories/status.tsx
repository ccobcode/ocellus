import { CircleAlert, Cpu, type LucideIcon, Minimize2, RotateCcw, TriangleAlert } from "lucide-react";
import { failureCause } from "@/agent/harness/failed-request-dialog";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { useProviders } from "@/agent/lib/client";
import { useT } from "@/i18n";
import { cn } from "@ocellus/design";
import { useFeedEnv } from "../context";
import { FeedRow } from "../row";
import type { StatusItem } from "../types";

export const statusName = (item: StatusItem): string => item.status.kind;

const icons: Record<StatusItem["status"]["kind"], LucideIcon> = {
    compaction: Minimize2,
    model: Cpu,
    error: CircleAlert,
    blocked: TriangleAlert,
    retry: RotateCcw,
};

export function StatusRow({ item, time }: { item: StatusItem; time?: string }) {
    const t = useT();
    const { failedBySeq, onOpenFailed } = useFeedEnv();
    const s = item.status;
    const providers = useProviders(s.kind === "model").data;
    // 同一模型 id 可配在多个供应商下, 带上供应商名才分得清
    const label = (model: string, provider?: number) => {
        const name = provider ? providers?.find((p) => p.id === provider)?.name : undefined;
        return name ? t("feed.modelLabel", { model, provider: name }) : model;
    };
    const replaced = s.kind === "model" ? s.replaced : undefined;
    const Icon = icons[s.kind];
    let text = "";
    let detail: React.ReactNode = null;
    switch (s.kind) {
        case "compaction":
            text = t("feed.compacted");
            detail = s.summary ? <ChatMarkdown text={s.summary} /> : null;
            break;
        case "model": {
            const to = label(s.model, s.provider);
            const from = replaced ? label(replaced.model, replaced.provider) : "";
            text = !replaced
                ? t("feed.modelSwitched", { model: to })
                : replaced.cause
                  ? t("feed.modelReplaced", {
                        from,
                        cause: failureCause(t, replaced.cause)?.label ?? replaced.cause,
                        to,
                    })
                  : t("feed.modelGoneReplaced", { from, to });
            break;
        }
        case "retry":
            text = t("input.source.retry");
            detail = s.text ? <p className="whitespace-pre-wrap">{s.text}</p> : null;
            break;
        case "blocked":
            text = t(s.textKey, s.textArgs);
            break;
        case "error":
            text = s.text.split("\n").find((l) => l.trim()) ?? "";
            detail = <p className="font-mono text-code whitespace-pre-wrap">{s.text}</p>;
            break;
    }
    // 错误行链到本轮最后失败的请求; 接替行链到被接替模型的那次失败 (调用前因冷却改用时没有)
    const atSeq = failedBySeq.get(item.seq) ?? [];
    const failed =
        s.kind === "error"
            ? atSeq.reduce<number | undefined>(
                  (last, f) => (last === undefined || f.id > last ? f.id : last),
                  undefined,
              )
            : replaced
              ? atSeq.find((f) => f.model === replaced.model && (!f.provider_id || f.provider_id === replaced.provider))
                    ?.id
              : undefined;
    return (
        <FeedRow
            glyph={
                <Icon
                    className={cn(
                        "size-3.5",
                        s.kind === "error"
                            ? "text-danger"
                            : s.kind === "blocked" || replaced
                              ? "text-warning"
                              : "text-subtle-foreground",
                    )}
                />
            }
            name={statusName(item)}
            mono
            summary={text}
            danger={s.kind === "error"}
            title={time}
        >
            <div className="text-sm break-words text-muted-foreground select-text">
                {detail ?? <p className="whitespace-pre-wrap">{text}</p>}
                {failed ? (
                    <button
                        type="button"
                        onClick={() => onOpenFailed(failed)}
                        className="mt-2 text-xs text-foreground underline underline-offset-3 hover:no-underline"
                    >
                        {t("feed.viewRequest")}
                    </button>
                ) : null}
            </div>
        </FeedRow>
    );
}
