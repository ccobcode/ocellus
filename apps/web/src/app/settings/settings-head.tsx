import type * as React from "react";

export function SettingsHead({
    title,
    note,
    actions,
}: {
    /** 页内唯一分区与页头同名时省略. */
    title?: React.ReactNode;
    note?: React.ReactNode;
    actions?: React.ReactNode;
}) {
    return (
        <div className="flex flex-wrap items-start gap-x-4 gap-y-3">
            <div className="min-w-0 flex-1 basis-64">
                {title && <h2 className="text-sm font-medium text-foreground">{title}</h2>}
                {note && (
                    <p className={title ? "mt-1 text-xs text-muted-foreground" : "text-xs text-muted-foreground"}>
                        {note}
                    </p>
                )}
            </div>
            {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
        </div>
    );
}
