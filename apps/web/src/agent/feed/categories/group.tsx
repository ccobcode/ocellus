import * as React from "react";
import { toolCounts } from "@/agent/lib/messages";
import { useT } from "@/i18n";
import { RowGroup, Tally } from "../row";
import type { Group } from "../types";
import { Reminder } from "./reminder";
import { StatusRow, statusName } from "./status";

function groupSummary(group: Group): { name: string; count: number }[] {
    return toolCounts(
        group.items.flatMap((e) =>
            e.category === "status" ? [statusName(e)] : e.blocks.map((b) => b.source || "system-reminder"),
        ),
    );
}

/** 连续 status 与 reminder 合并成的折叠组, 含错误条目时在末尾显示红点. */
export const GroupView = React.memo(function GroupView({ group }: { group: Group }) {
    const t = useT();
    const bad = group.items.filter((e) => e.category === "status" && e.status.kind === "error").length;
    return (
        <RowGroup
            summary={<Tally items={groupSummary(group)} />}
            trailing={
                bad > 0 ? (
                    <span
                        role="img"
                        aria-label={t("run.failed", { count: bad })}
                        title={t("run.failed", { count: bad })}
                        className="size-1.5 shrink-0 rounded-full bg-danger-solid"
                    />
                ) : null
            }
        >
            {group.items.map((e) =>
                e.category === "status" ? <StatusRow key={e.key} item={e} /> : <Reminder key={e.key} item={e} />,
            )}
        </RowGroup>
    );
});
