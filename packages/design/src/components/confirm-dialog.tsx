import type * as React from "react";
import { useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../ui/dialog.js";
import { type DialogResult, useDialogAction } from "../use-dialog-action.js";

export function ConfirmDialog({
    open,
    title,
    children,
    confirmText,
    onConfirm,
    onOpenChange,
}: {
    open: boolean;
    title: string;
    children: React.ReactNode;
    confirmText?: string;
    onConfirm: () => Promise<DialogResult>;
    onOpenChange: (open: boolean) => void;
}) {
    const t = useDesignT();
    const action = confirmText ?? t("confirm.delete");
    const { busy, error, run } = useDialogAction(open, onConfirm, () => onOpenChange(false));
    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent size="sm">
                <form
                    onSubmit={(e) => {
                        e.preventDefault();
                        if (!busy) void run();
                    }}
                    className="flex min-h-0 flex-1 flex-col"
                >
                    <DialogHeader>
                        <DialogTitle>{title}</DialogTitle>
                    </DialogHeader>
                    <DialogBody
                        error={error}
                        className="text-sm leading-relaxed [&_code]:rounded-sm [&_code]:bg-muted [&_code]:px-1 [&_code]:font-mono [&_code]:text-xs"
                    >
                        <div>{children}</div>
                    </DialogBody>
                    <DialogFooter>
                        <Button
                            type="button"
                            variant="secondary"

                            onClick={() => onOpenChange(false)}
                            disabled={busy}
                        >
                            {t("common.cancel")}
                        </Button>
                        <Button type="submit" variant="destructive" busy={busy}>
                            {error ? t("confirm.retry", { action }) : action}
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
