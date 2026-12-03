import { Route } from "lucide-react";
import { Button } from "@ocellus/design";
import { traceLabel } from "./graph-model";
import { t } from "./i18n";

/** 一键回溯整条链的按钮 (子条与节点详情共用一种样子): 按种类叫, 开着时是实底. compact: 所在分区窄时只留图标 (要在 @container 里). */
export function TraceButton({ kind, on, onClick, compact = false }) {
    return (
        <Button
            variant={on ? "default" : "outline"}
            size="xs"
            aria-pressed={on}
            aria-label={traceLabel(kind)}
            onClick={onClick}
            title={on ? t("trace.on") : t("trace.off")}
        >
            <Route />
            <span className={compact ? "@max-xl:hidden" : undefined}>{traceLabel(kind)}</span>
        </Button>
    );
}
