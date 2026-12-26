import { cn } from "@ocellus/design";
import { SessionName } from "@ocellus/runtime";
import { whoShort } from "./chain-model";

/** Graph 子条计数与操作按钮。 */
export function ChipButton({ className, children, ...props }) {
    return (
        <button
            type="button"
            {...props}
            className={cn(
                "inline-flex h-6 items-center gap-1 whitespace-nowrap rounded-sm px-2 text-xs text-muted-foreground hover:bg-fill hover:text-foreground disabled:cursor-default disabled:opacity-45 disabled:hover:bg-transparent disabled:hover:text-muted-foreground [&_b]:font-medium [&_b]:tabular-nums [&_b]:text-foreground [&_svg]:size-3.5",
                className,
            )}
        >
            {children}
        </button>
    );
}

/** 操作者：会话给出角色与会话名，其余只有称呼。 */
export function Who({ m, by, id }) {
    const who = whoShort(m, by, id);
    if (by !== "session") return who;
    return (
        <>
            {who} · <SessionName id={Number(id)} />
        </>
    );
}
