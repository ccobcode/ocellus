import { Check, MessageCircleQuestion } from "lucide-react";
import { answersOf, splitAnswer } from "@/agent/lib/question-answer";
import { StatusBadge, StatusGlyph } from "@ocellus/design";
import { useT } from "@/i18n";
import { cn } from "@ocellus/design";
import type { ToolUse } from "../types";
import { CardFrame, cardSummary } from "./frame";

interface Asked {
    question?: string;
    header?: string;
    options?: { label: string; description?: string }[];
    multiSelect?: boolean;
}

function Choice({
    label,
    description,
    chosen,
    multi,
}: {
    label: string;
    description?: string;
    chosen: boolean;
    multi: boolean;
}) {
    const t = useT();
    return (
        <li className="flex min-w-0 items-start gap-2 py-0.5 text-sm leading-5">
            <span className="grid h-5 w-3.5 shrink-0 place-items-center">
                {chosen ? (
                    <Check role="img" aria-label={t("question.chosen")} className="size-3.5 text-foreground" />
                ) : (
                    <span
                        aria-hidden
                        className={cn("size-2.5 border border-border-strong", multi ? "rounded-[2px]" : "rounded-full")}
                    />
                )}
            </span>
            <span className="min-w-0 flex-1 wrap-anywhere">
                <span className={chosen ? "font-medium text-foreground" : "text-muted-foreground"}>{label}</span>
                {chosen && description ? (
                    <span className="block whitespace-pre-wrap text-xs text-subtle-foreground">{description}</span>
                ) : null}
            </span>
        </li>
    );
}

/** AskUserQuestion 工具卡片: 展示各题选项与已提交回答 (待答表单位于时间线末尾). */
export function QuestionCard({ entry: e }: { entry: ToolUse }) {
    const t = useT();
    const asked = (Array.isArray(e.use.input.questions) ? e.use.input.questions : []) as Asked[];
    const answers = e.status === "done" ? answersOf(e.result?.text) : null;
    const title = asked
        .map((q) => q.header || q.question)
        .filter(Boolean)
        .join(" · ");
    const meta =
        e.status === "done"
            ? t("question.answered")
            : e.status === "run"
              ? t("question.waiting")
              : e.status === "fail"
                ? t("question.unanswered")
                : "";
    return (
        <CardFrame
            icon={
                e.status === "run" ? (
                    <StatusGlyph status="run" className="size-3.5" />
                ) : (
                    <MessageCircleQuestion aria-hidden className="size-3.5 text-subtle-foreground" />
                )
            }
            name={e.use.name}
            danger={e.status === "fail"}
            summary={<span className={cardSummary}>{title}</span>}
            meta={meta ? <StatusBadge size="sm" status={e.status} label={meta} /> : null}
        >
            <div className="flex flex-col gap-3 py-0.5 select-text">
                {asked.map((q) => {
                    const options = q.options ?? [];
                    const multi = Boolean(q.multiSelect);
                    const answer = answers?.[q.question ?? ""];
                    const { chosen, own } = answer
                        ? splitAnswer({ options, multiSelect: multi }, answer)
                        : { chosen: [], own: "" };
                    return (
                        <div key={q.question} className="flex min-w-0 flex-col gap-1">
                            <p className="min-w-0 text-sm leading-5 whitespace-pre-wrap wrap-anywhere text-foreground">
                                {q.header ? (
                                    <span className="mr-2 inline-block rounded-sm bg-fill px-1.5 align-baseline text-2xs leading-4 text-muted-foreground">
                                        {q.header}
                                    </span>
                                ) : null}
                                {q.question}
                            </p>
                            <ul className="flex min-w-0 flex-col">
                                {options.map((o) => (
                                    <Choice
                                        key={o.label}
                                        label={o.label}
                                        description={o.description}
                                        chosen={chosen.includes(o.label)}
                                        multi={multi}
                                    />
                                ))}
                                {own ? (
                                    <Choice label={t("question.other")} description={own} chosen multi={multi} />
                                ) : null}
                            </ul>
                        </div>
                    );
                })}
                {e.status === "fail" && e.result?.text ? (
                    <p className="font-mono text-code whitespace-pre-wrap wrap-anywhere text-danger">{e.result.text}</p>
                ) : null}
            </div>
        </CardFrame>
    );
}
