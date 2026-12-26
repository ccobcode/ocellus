import {
    Button,
    CopyTitle,
    cn,
    ListLine,
    ListLineRow,
    Skeleton,
    slots,
    TablePagination,
    Tabs,
    TabsContent,
    TabsList,
    TabsTrigger,
    Tip,
} from "@ocellus/design";
import { Trash2 } from "lucide-react";
import type * as React from "react";

// 左列表右详情的设置分区（Skills、记忆、工作团队、Role）共用的版式。
// 列表的文字贴页头标题的左缘，详情里的标题、事实、标签行与正文共一条左缘，右缘都贴页头操作的右缘。

/** 双栏分区的页面：宽屏占满可视区，两栏各自滚到页底；窄屏上下排列，随整页滚动。 */
export const panePage = "lg:h-(--page-h) lg:min-h-0 lg:pb-0";

const listCls =
    "flex min-h-0 shrink-0 flex-col border-border @3xl:w-80 @3xl:border-r @max-3xl:max-h-64 @max-3xl:border-b";
const detailCls = "flex min-h-0 min-w-0 flex-1 flex-col @max-3xl:pt-2 @3xl:pl-6";
// 滚动条的 8px 槽落在留白里，有没有滚动条右缘都不动：右侧留白 20px 减去槽宽，内距是 12px
const scroll = "-mr-5 min-h-0 flex-1 scroll-y pr-3";
// 行的底色向两侧各出 8px（ListLineRow），文字不动
const listScroll = `${scroll} -ml-2 pb-4 pl-2`;
const listBeside = "@3xl:mr-2 @3xl:pr-2";
/** 详情的正文：自己滚动到页底。 */
export const paneBody = `${scroll} pt-4 pb-8`;

export function Panes({ children }: { children: React.ReactNode }) {
    return (
        <div data-panes="" className="flex min-h-0 flex-1 @max-3xl:flex-col">
            {children}
        </div>
    );
}

/** 左列表；alone 时没有详情，占满整行。只有一页时不显示分页。 */
export function PaneList({
    label,
    alone = false,
    empty,
    paged,
    footer,
    children,
}: {
    label: string;
    alone?: boolean;
    /** 没有可列的项时顶替列表。 */
    empty?: React.ReactNode;
    paged?: { page: number; pageSize: number; total: number; setPage: (page: number) => void };
    footer?: React.ReactNode;
    children: React.ReactNode;
}) {
    return (
        <section aria-label={label} className={alone ? "flex min-h-0 min-w-0 flex-1 flex-col" : listCls}>
            {empty || (
                <div className={cn(listScroll, !alone && listBeside)}>
                    <ListLine>{children}</ListLine>
                </div>
            )}
            {paged && paged.total > paged.pageSize ? (
                <TablePagination
                    compact
                    page={paged.page}
                    pageSize={paged.pageSize}
                    total={paged.total}
                    onPageChange={paged.setPage}
                    className={cn("h-10 bg-transparent px-0", !alone && "@3xl:mr-6")}
                />
            ) : null}
            {footer}
        </section>
    );
}

/** 列表的一项：名称一行，说明一行；没有 onSelect 时只作展示。 */
export function PaneItem({
    title,
    mono = false,
    tag,
    note,
    danger = false,
    hint,
    meta,
    selected = false,
    onSelect,
}: {
    title: string;
    mono?: boolean;
    tag?: React.ReactNode;
    note: React.ReactNode;
    danger?: boolean;
    hint?: string;
    meta?: React.ReactNode;
    selected?: boolean;
    onSelect?: () => void;
}) {
    return (
        <ListLineRow
            title={
                <span className="flex min-w-0 items-center gap-2">
                    <span className={cn("min-w-0 truncate", mono && "font-mono text-xs leading-5")}>{title}</span>
                    {tag}
                </span>
            }
            sub={
                <span className={cn("block truncate text-xs", danger ? "text-danger" : "text-muted-foreground")}>
                    {note}
                </span>
            }
            hint={hint}
            meta={meta}
            onClick={onSelect}
            className={selected ? "[&>[data-list-line-head]]:bg-fill-strong" : undefined}
            triggerProps={{ "aria-current": selected ? "true" : undefined }}
        />
    );
}

export function PaneDetail({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <section aria-label={label} className={detailCls}>
            {children}
        </section>
    );
}

export interface PaneFact {
    label: string;
    value: React.ReactNode;
    mono?: boolean;
}

/** 详情的头：名称与操作一行（与列表第一项的名称同高），事实一行，说明一行。 */
export function PaneHeader({
    title,
    mono = false,
    actions,
    facts = [],
    note,
    ruled = false,
    children,
}: {
    title: string;
    mono?: boolean;
    actions?: React.ReactNode;
    facts?: Array<PaneFact | null | undefined | false | "">;
    note?: React.ReactNode;
    /** 下面不是标签行或表格时，自带底线。 */
    ruled?: boolean;
    /** 头里的提示条。 */
    children?: React.ReactNode;
}) {
    const items = facts.filter((f): f is PaneFact => !!f && f.value !== "" && f.value != null);
    return (
        <header
            data-pane-header=""
            className={cn("flex shrink-0 flex-col gap-0.5 pb-3", ruled && "border-b border-border")}
        >
            <div className="flex min-h-10 min-w-0 items-center gap-3">
                <h2 className={cn("flex min-w-0 flex-1 text-sm font-semibold", mono && "font-mono")}>
                    <CopyTitle text={title} />
                </h2>
                {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
            </div>
            {items.length ? (
                <dl className="flex flex-wrap gap-x-6 gap-y-1 text-xs">
                    {items.map((f) => (
                        <div key={f.label} className="flex min-h-5 min-w-0 max-w-full items-center gap-2">
                            <dt className="shrink-0 text-subtle-foreground">{f.label}</dt>
                            <dd
                                className={cn(
                                    "flex min-w-0 items-center wrap-anywhere text-foreground select-text",
                                    f.mono && "font-mono",
                                )}
                            >
                                {f.value}
                            </dd>
                        </div>
                    ))}
                </dl>
            ) : null}
            {note ? <p className="text-xs leading-5 text-muted-foreground select-text">{note}</p> : null}
            {children}
        </header>
    );
}

/** 详情头里的删除键。 */
export function PaneDelete({ label, disabled, onClick }: { label: string; disabled?: boolean; onClick: () => void }) {
    return (
        <Tip label={label}>
            <Button
                size="icon-xs"
                variant="outline"
                aria-label={label}
                disabled={disabled}
                className="hover:text-danger"
                onClick={onClick}
            >
                <Trash2 />
            </Button>
        </Tip>
    );
}

/** 详情头下的标签行（文件或视图）与右侧的操作，标签行的底线是详情里唯一的横线。 */
export function PaneTabs<T extends string>({
    value,
    onChange,
    ariaLabel,
    tabs,
    toolbar,
    children,
}: {
    value: T;
    onChange: (value: T) => void;
    ariaLabel: string;
    tabs: Array<{ value: T; label: React.ReactNode; mono?: boolean }>;
    toolbar?: React.ReactNode;
    children: React.ReactNode;
}) {
    return (
        <Tabs value={value} onValueChange={(next) => onChange(next as T)} className="flex min-h-0 flex-1 flex-col">
            <div className="flex shrink-0 items-center justify-between gap-3 border-b border-border">
                <TabsList ariaLabel={ariaLabel} className="-mb-px">
                    {tabs.map((tab) => (
                        <TabsTrigger key={tab.value} value={tab.value} className={cn(tab.mono && "font-mono text-xs!")}>
                            {tab.label}
                        </TabsTrigger>
                    ))}
                </TabsList>
                {toolbar ? <div className="flex shrink-0 items-center gap-2 pb-1">{toolbar}</div> : null}
            </div>
            <TabsContent value={value} className="flex min-h-0 flex-1 flex-col">
                {children}
            </TabsContent>
        </Tabs>
    );
}

const widths = ["w-11/12", "w-4/5", "w-3/4", "w-2/3"];

/** 加载骨架：与载入后的双栏同一几何。 */
export function PaneSkeleton() {
    const line = (h: string, w: string, box = "h-5") => (
        <span className={cn("flex items-center", box)}>
            <Skeleton className={cn(h, w)} />
        </span>
    );
    return (
        <div data-panes="" className="flex min-h-0 flex-1 @max-3xl:flex-col" aria-busy="true">
            <section className={listCls}>
                <div className={cn(listScroll, listBeside)}>
                    <ListLine>
                        {slots(6).map(({ key, at }) => (
                            <li key={key} className="flex flex-col gap-0.5 py-2.5">
                                {line("h-2.5", "w-28")}
                                {line("h-2.5", widths[at % widths.length], "h-4")}
                            </li>
                        ))}
                    </ListLine>
                </div>
            </section>
            <section className={detailCls}>
                <div className="flex shrink-0 flex-col gap-0.5 border-b border-border pb-3">
                    {line("h-3", "w-40", "h-10")}
                    {line("h-2.5", "w-64")}
                </div>
                <div className="flex flex-col gap-3 pt-4">
                    {widths.map((w) => (
                        <Skeleton key={w} className={cn("h-3", w)} />
                    ))}
                </div>
            </section>
        </div>
    );
}
