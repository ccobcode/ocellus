// 事件列表的读法: 按序号读一页事件, 连同最新的序号与 planner 的游标. planner 补课时用它读新事件, 普通会话与控制台用它读时间线.
import { timelineEvent } from "./messages.js";

export const EVENT_PAGE_MAX = 100;

/** 按序号读取一页事件 (after 之后至多 limit 条); planner 未按 kinds 筛选时同步推进游标. */
export async function eventPage(store, { after = 0, limit = 50, kinds = [] } = {}, { planner = false } = {}) {
    if (!Number.isInteger(after) || after < 0) throw new Error("after must be a nonnegative integer sequence number");
    if (!Number.isInteger(limit) || limit < 1 || limit > EVENT_PAGE_MAX)
        throw new Error(`limit must be between 1 and ${EVENT_PAGE_MAX}`);
    if (!Array.isArray(kinds) || kinds.some((kind) => typeof kind !== "string"))
        throw new Error("kinds must be an array of event kinds");
    const rows = await store.events({ after, kinds, limit: limit + 1 });
    const shown = rows.slice(0, limit);
    if (planner && !kinds.length && shown.length) await store.readEvents(after, shown.at(-1).seq);
    return {
        head: await store.eventHead(),
        planner_read: await store.eventCursor(),
        events: shown.map((row) => timelineEvent(row)),
        next_after: rows.length > limit ? shown.at(-1).seq : null,
    };
}

/** event_list 参数 schema. */
export const EVENT_SCHEMA = {
    type: "object",
    properties: {
        after: {
            type: "integer",
            minimum: 0,
            description: "Sequence number preceding the first requested event, as supplied by the cursor",
        },
        limit: {
            type: "integer",
            minimum: 1,
            maximum: EVENT_PAGE_MAX,
            description: "Maximum number of events. Defaults to 50.",
        },
        kinds: { type: "array", items: { type: "string" }, description: "Optional event kinds to include" },
    },
    additionalProperties: false,
};
