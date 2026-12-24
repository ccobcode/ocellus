import type * as React from "react";
import { cn } from "@ocellus/design";
import { useShortcut } from "@/keyboard";
import { type PanelSpec, PanelToggle, registry } from "@/window/workspace-panels";

/** 副栏里的视图（文件，源代码管理，浏览器）：各是一份目录，从中打开的内容成为副栏的标签。 */
export interface SideViewSpec extends PanelSpec {
    render: (ctx: { workspaceID: number; open: boolean }) => React.ReactNode;
}

const views = registry<SideViewSpec>();

export const defineSideView = views.define;
export const sideViews = views.sorted;
export const isSideView = (id: string | null): id is string => id !== null && views.has(id);

export function SideViewToggle({
    spec,
    open,
    onToggle,
    disabled,
}: {
    spec: SideViewSpec;
    open: boolean;
    onToggle: () => void;
    disabled: boolean;
}) {
    useShortcut(spec.shortcut, () => (disabled ? false : onToggle()));
    return <PanelToggle spec={spec} open={open} onToggle={onToggle} disabled={disabled} />;
}

/** 视图的外壳；切到别的视图时隐藏而保留状态。 */
export function SideView({ open, className, ...props }: { open: boolean } & React.ComponentProps<"section">) {
    return (
        <section
            {...props}
            hidden={!open}
            className={cn("flex min-h-0 flex-1 flex-col px-2 pt-1 pb-2", !open && "hidden", className)}
        />
    );
}

/** 与旁边内容的工具栏同在一条水平线上。 */
export function SideViewHeader({ title, children }: { title: React.ReactNode; children?: React.ReactNode }) {
    return (
        <div className="flex h-8 shrink-0 items-center gap-0.5 pr-1 pl-2.5">
            <h2 className="flex min-w-0 flex-1 items-center gap-1.5 text-sm font-medium text-foreground">{title}</h2>
            {children}
        </div>
    );
}
