import * as React from "react";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { contextText } from "@/agent/lib/context-xml";
import type { ContextBlock } from "../blocks";
import { sourceSpec } from "../registries/sources";
import { FeedRow, firstLine, RowDot } from "../row";
import type { ReminderCardProps } from "./events";

export function blockText(block: ContextBlock): string {
    return block.parts
        .map((p) => contextText(p.text ?? "").trim())
        .filter(Boolean)
        .join("\n\n");
}

function GenericReminder({ block, time }: ReminderCardProps) {
    const text = React.useMemo(() => blockText(block), [block]);
    return (
        <FeedRow
            glyph={<RowDot />}
            name={block.source || "system-reminder"}
            mono
            summary={firstLine(text)}
            meta={block.op ?? ""}
            title={time}
        >
            <div className="text-sm break-words text-muted-foreground">
                <ChatMarkdown text={text} />
            </div>
        </FeedRow>
    );
}

export function ReminderBlock(props: ReminderCardProps) {
    const Card = sourceSpec(props.block.source).Card ?? GenericReminder;
    return <Card {...props} />;
}
