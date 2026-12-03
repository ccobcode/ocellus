import * as React from "react";
import { toolCounts } from "@/agent/lib/messages";
import { ThinkingFeather } from "@ocellus/design";
import { type Status, StatusGlyph } from "@ocellus/design";
import { ClosedEye, StillEye } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { formatSpan } from "@ocellus/design";
import { GenericDetail, ThinkingDetail } from "../cards/steps";
import { useFeedEnv } from "../context";
import { toolMeta, toolSpec, toolState, toolSummary } from "../registries/tools";
import { FeedRow, firstLine, Parts, RowGroup, Tally } from "../row";
import type { Chain, StepItem } from "../types";
import { Reminder } from "./reminder";
import { StatusRow } from "./status";

const thoughtLabel = (t: T, ms = 0) => (ms >= 1000 ? t("run.thoughtFor", { time: formatSpan(ms) }) : t("run.thought"));

function StepGlyph({ thinking, state }: { thinking: boolean; state: Status }) {
    if (thinking) return <ThinkingFeather className="size-3.5 text-subtle-foreground" />;
    if (state === "run") return <StatusGlyph status="run" className="size-3" />;
    if (state === "fail") return <StillEye className="size-3 text-danger" />;
    if (state === "stop") return <ClosedEye className="size-3.5" />;
    return <StillEye className="size-3 text-subtle-foreground" />;
}

export function Step({ item }: { item: StepItem }) {
    const t = useT();
    const { pluginTools } = useFeedEnv();
    if (item.kind === "thinking") {
        return (
            <FeedRow
                glyph={<StepGlyph thinking state={item.live ? "run" : "done"} />}
                name={item.live ? t("run.thinking") : thoughtLabel(t, item.ms)}
                summary={item.live ? "" : firstLine(item.text)}
            >
                <ThinkingDetail text={item.text} />
            </FeedRow>
        );
    }
    const spec = toolSpec(item.use.name, pluginTools);
    const state = toolState(spec, item);
    const Detail = spec.Detail ?? GenericDetail;
    const meta = toolMeta(t, spec, item, state);
    return (
        <FeedRow
            glyph={<StepGlyph thinking={false} state={state} />}
            name={item.use.name}
            mono
            summary={toolSummary(t, item.use, pluginTools)}
            meta={meta.length ? <Parts parts={meta} /> : ""}
            danger={state === "fail"}
            openSummary={spec.keepSummary ? "keep" : "below"}
        >
            <Detail tool={item} />
        </FeedRow>
    );
}

function ChainSummary({ steps }: { steps: StepItem[] }) {
    const t = useT();
    const thoughts = steps.filter((e) => e.kind === "thinking");
    const ms = thoughts.reduce((n, e) => n + (e.ms ?? 0), 0);
    const names = steps.flatMap((e) => (e.kind === "tool" ? [e.use.name] : []));
    return (
        <>
            {thoughts.length ? <span>{thoughtLabel(t, ms)}</span> : null}
            <Tally items={toolCounts(names)} after={thoughts.length > 0} />
        </>
    );
}

/** 工具链折叠组 (运行态英文摘要, 默认折叠); 含失败步骤或错误时末尾标红点. */
export const ChainView = React.memo(function ChainView({ chain }: { chain: Chain }) {
    const t = useT();
    const { pluginTools } = useFeedEnv();
    const steps = chain.items.filter((e): e is StepItem => e.category === "step");
    const states = steps.map((e): Status => {
        if (e.kind === "thinking") return e.live ? "run" : "done";
        return toolState(toolSpec(e.use.name, pluginTools), e);
    });
    const bad =
        states.filter((s) => s === "fail").length +
        chain.items.filter((e) => e.category === "status" && e.status.kind === "error").length;
    const total = steps.reduce((n, e) => n + (e.ms ?? 0), 0);
    return (
        <RowGroup
            summary={<ChainSummary steps={steps} />}
            trailing={
                <>
                    {bad > 0 ? (
                        <span
                            role="img"
                            aria-label={t("run.failed", { count: bad })}
                            title={t("run.failed", { count: bad })}
                            className="size-1.5 shrink-0 rounded-full bg-danger-solid"
                        />
                    ) : null}
                    {states.includes("run") ? (
                        <StatusGlyph status="run" className="size-3 shrink-0" />
                    ) : total >= 1000 ? (
                        <span className="min-w-0 max-w-[30%] shrink-0 truncate text-2xs tabular-nums text-subtle-foreground">
                            {formatSpan(total)}
                        </span>
                    ) : null}
                </>
            }
        >
            {chain.items.map((e) =>
                e.category === "step" ? (
                    <Step key={e.key} item={e} />
                ) : e.category === "status" ? (
                    <StatusRow key={e.key} item={e} />
                ) : (
                    <Reminder key={e.key} item={e} />
                ),
            )}
        </RowGroup>
    );
});
