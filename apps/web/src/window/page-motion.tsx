import { cn, mainSurface } from "@ocellus/design";
import * as React from "react";
import type { Relation } from "@/navigation";

type Motion = { [type in Relation | "default"]?: string } & { default: string };

/** 路由层级 ViewTransition 动画类名映射 (样式见 app/globals.css). */
const enter: Motion = {
    "drill-in": "vt-page-child",
    "layer-open": "vt-page-child",
    "drill-out": "vt-page-parent",
    "layer-close": "vt-page-parent",
    default: "none",
};
const exit: Motion = {
    "drill-in": "vt-page-parent",
    "layer-open": "vt-page-parent",
    "drill-out": "vt-page-child",
    "layer-close": "vt-page-child",
    default: "none",
};
const update: Motion = {
    "drill-in": "vt-page-child",
    "drill-out": "vt-page-parent",
    default: "none",
};

/** 外框级 ViewTransition (置于外框根节点外层以触发整块进出场动画). */
export function FrameMotion({ name, children }: { name: string; children: React.ReactElement }) {
    return (
        <React.ViewTransition
            name={`frame-${name}`}
            enter={enter}
            exit={exit}
            share="vt-swap"
            update="none"
            default="none"
        >
            {children}
        </React.ViewTransition>
    );
}

export function PageMotion({ name, page, children }: { name: string; page?: string; children: React.ReactElement }) {
    return (
        <React.ViewTransition
            key={page}
            name={name}
            enter={enter}
            exit={exit}
            share="vt-swap"
            update={update}
            default="none"
        >
            {children}
        </React.ViewTransition>
    );
}

export function MainCard({ name, page, children }: { name: string; page?: string; children: React.ReactNode }) {
    return (
        <PageMotion name={name} page={page}>
            <div className="flex min-h-0 min-w-0 flex-1 flex-col">
                <main data-main-surface className={cn("flex min-h-0 flex-1 flex-col", mainSurface)}>
                    {children}
                </main>
            </div>
        </PageMotion>
    );
}
