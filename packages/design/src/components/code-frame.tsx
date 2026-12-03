import type * as React from "react";
import { cn } from "../utils.js";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "./tabs.js";

export interface CodeFrameFile {
    value: string;
    label?: React.ReactNode;
    icon?: React.ReactNode;
    note?: React.ReactNode;
}

/** 多文件代码框 (顶栏标签 + 工具栏 + 正文); flush 模式铺满容器并省去外框. */
export function CodeFrame({
    files,
    value,
    onValueChange,
    ariaLabel,
    toolbar,
    flush = false,
    className,
    children,
    ...rest
}: {
    files: CodeFrameFile[];
    value: string;
    onValueChange: (value: string) => void;
    ariaLabel: string;
    toolbar?: React.ReactNode;
    flush?: boolean;
    className?: string;
    children: React.ReactNode;
} & { [data: `data-${string}`]: string | undefined }) {
    return (
        <Tabs
            {...rest}
            value={value}
            onValueChange={onValueChange}
            className={cn(
                "flex flex-col",
                flush ? "min-h-0 flex-1" : "overflow-hidden rounded-lg border border-border",
                className,
            )}
        >
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/30 px-2.5 py-1.5">
                <TabsList variant="frame" ariaLabel={ariaLabel}>
                    {files.map((file) => (
                        <TabsTrigger key={file.value} value={file.value} className="font-mono">
                            {file.icon}
                            <span>{file.label ?? file.value}</span>
                            {file.note}
                        </TabsTrigger>
                    ))}
                </TabsList>
                {toolbar ? <div className="ml-auto flex items-center gap-2">{toolbar}</div> : null}
            </div>
            <TabsContent value={value} className={flush ? "flex min-h-0 flex-1 flex-col" : undefined}>
                {children}
            </TabsContent>
        </Tabs>
    );
}
