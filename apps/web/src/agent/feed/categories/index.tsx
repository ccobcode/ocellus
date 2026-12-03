import type * as React from "react";
import type { Category, FeedItem, Placement, Row } from "../types";
import { DeveloperMessage } from "./developer";
import { Reminder } from "./reminder";
import { Reply } from "./reply";
import { StatusRow } from "./status";
import { Step } from "./step";
import { Tool } from "./tool";
import { UserMessage } from "./user";

type ItemOf<C extends Category> = Extract<FeedItem, { category: C }>;

export type CategorySpec<C extends Category> = {
    chain: Placement;
    Render: React.ComponentType<{ item: ItemOf<C>; time?: string }>;
};

export const categories: { [C in Category]: CategorySpec<C> } = {
    user: { chain: "breaks", Render: UserMessage },
    developer: { chain: "breaks", Render: DeveloperMessage },
    reply: { chain: "breaks", Render: Reply },
    step: { chain: "step", Render: Step },
    tool: { chain: "breaks", Render: Tool },
    status: { chain: "group", Render: StatusRow },
    reminder: { chain: "group", Render: Reminder },
};

export const placement = (c: Category): Placement => categories[c].chain;

export function CategoryView({ item, time }: { item: Exclude<Row, { category: "chain" | "group" }>; time?: string }) {
    const Render = categories[item.category].Render as React.ComponentType<{ item: typeof item; time?: string }>;
    return <Render item={item} time={time} />;
}
