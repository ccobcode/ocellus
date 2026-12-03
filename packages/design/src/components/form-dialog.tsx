import type { LucideIcon } from "lucide-react";
import type * as React from "react";
import { useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import {
    Dialog,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "../ui/dialog.js";
import { type DialogResult, useDialogAction } from "../use-dialog-action.js";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "./tabs.js";

/** 表单分页配置; 各页通过 forceMount 叠放同一网格以固定弹窗高度. */
export interface FormDialogTabs {
    value: string;
    onChange: (value: string) => void;
    ariaLabel: string;
    items: { value: string; label: string; icon?: LucideIcon; count?: number | string; content: React.ReactNode }[];
}

export function FormDialog({
    open,
    onOpenChange,
    title,
    description,
    size = "md",
    submitText,
    canSubmit = true,
    resetKey,
    tabs,
    bodyClassName,
    onSubmit,
    children,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    title: React.ReactNode;
    description?: React.ReactNode;
    size?: "md" | "lg";
    submitText?: string;
    canSubmit?: boolean;
    resetKey?: unknown;
    tabs?: FormDialogTabs;
    bodyClassName?: string;
    onSubmit: () => Promise<DialogResult>;
    /** 无 tabs 时的表单正文. */
    children?: React.ReactNode;
}) {
    const t = useDesignT();
    const { busy, error, run } = useDialogAction(open, onSubmit, () => onOpenChange(false), resetKey);
    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent size={size}>
                <form
                    onSubmit={(e) => {
                        e.preventDefault();
                        void run();
                    }}
                    className="flex min-h-0 flex-1 flex-col"
                >
                    {tabs ? (
                        <Tabs value={tabs.value} onValueChange={tabs.onChange} className="flex min-h-0 flex-1 flex-col">
                            <DialogHeader>
                                <DialogTitle>{title}</DialogTitle>
                                {description && <DialogDescription>{description}</DialogDescription>}
                                <TabsList ariaLabel={tabs.ariaLabel} className="mt-3 -mb-4">
                                    {tabs.items.map(({ value, label, icon: Icon, count }) => (
                                        <TabsTrigger key={value} value={value} count={count}>
                                            {Icon ? <Icon className="size-3.5 shrink-0" /> : null}
                                            {label}
                                        </TabsTrigger>
                                    ))}
                                </TabsList>
                            </DialogHeader>
                            <DialogBody error={error} disabled={busy} className={bodyClassName}>
                                <div className="grid">
                                    {tabs.items.map((item) => (
                                        <TabsContent
                                            key={item.value}
                                            value={item.value}
                                            forceMount
                                            className="col-start-1 row-start-1 flex flex-col gap-3 data-[state=inactive]:invisible"
                                        >
                                            {item.content}
                                        </TabsContent>
                                    ))}
                                </div>
                            </DialogBody>
                        </Tabs>
                    ) : (
                        <>
                            <DialogHeader>
                                <DialogTitle>{title}</DialogTitle>
                                {description && <DialogDescription>{description}</DialogDescription>}
                            </DialogHeader>
                            <DialogBody error={error} disabled={busy} className={bodyClassName}>
                                {children}
                            </DialogBody>
                        </>
                    )}
                    <DialogFooter>
                        <Button
                            type="button"
                            variant="secondary"

                            onClick={() => onOpenChange(false)}
                            disabled={busy}
                        >
                            {t("common.cancel")}
                        </Button>
                        <Button type="submit" variant="default" busy={busy} disabled={!canSubmit}>
                            {submitText ?? t("form.save")}
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
