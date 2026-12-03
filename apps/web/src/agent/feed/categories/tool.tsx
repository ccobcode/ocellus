import { StatusGlyph } from "@ocellus/design";
import { useT } from "@/i18n";
import { GenericDetail } from "../cards/steps";
import { useFeedEnv } from "../context";
import { toolMeta, toolSpec, toolState, toolSummary } from "../registries/tools";
import { CardFrame, cardSummary } from "../cards/frame";
import { Parts } from "../row";
import type { ToolItem } from "../types";

export function Tool({ item }: { item: ToolItem }) {
    const t = useT();
    const { pluginTools } = useFeedEnv();
    const spec = toolSpec(item.use.name, pluginTools);
    if (spec.Card) return <spec.Card entry={item} />;
    const state = toolState(spec, item);
    const meta = toolMeta(t, spec, item, state);
    return (
        <CardFrame
            icon={<StatusGlyph status={state} className="size-3" />}
            name={item.use.name}
            danger={state === "fail"}
            summary={<span className={cardSummary}>{toolSummary(t, item.use, pluginTools)}</span>}
            meta={
                <span className="shrink-0 text-2xs text-subtle-foreground tabular-nums">
                    <Parts parts={meta} />
                </span>
            }
        >
            <GenericDetail tool={item} />
        </CardFrame>
    );
}
