import { CircleAlert, Cpu, type LucideIcon, Minimize2, RotateCcw, TriangleAlert } from "lucide-react";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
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
    const Icon = icons[s.kind];
    let text = "";
    let detail: React.ReactNode = null;
    switch (s.kind) {
        case "compaction":
            text = t("feed.compacted");
            detail = s.summary ? <ChatMarkdown text={s.summary} /> : null;
            break;
        case "model":
            text = t("feed.modelSwitched", { model: s.model });
            break;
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
    const failed = s.kind === "error" ? failedBySeq.get(item.seq) : undefined;
    return (
        <FeedRow
            glyph={
                <Icon
                    className={cn(
                        "size-3.5",
                        s.kind === "error"
                            ? "text-danger"
                            : s.kind === "blocked"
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
