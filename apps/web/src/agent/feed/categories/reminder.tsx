import { ReminderBlock } from "../cards/reminder";
import type { ReminderItem } from "../types";

export function Reminder({ item, time }: { item: ReminderItem; time?: string }) {
    return item.blocks.map((block, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: 同一条消息里的块, 次序即身份
        <ReminderBlock key={`${block.source}:${i}`} block={block} time={time} />
    ));
}
