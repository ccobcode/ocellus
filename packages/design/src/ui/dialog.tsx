import { AlertCircle, X } from "lucide-react";
import { Dialog as DialogPrimitive } from "radix-ui";
import * as React from "react";
import { useDesign } from "../provider.js";
import { cn } from "../utils.js";
import { Button } from "./button.js";
import { useFocusReturn } from "./focus-return.js";

function Dialog(props: React.ComponentProps<typeof DialogPrimitive.Root>) {
    return <DialogPrimitive.Root data-slot="dialog" {...props} />;
}
const DialogPortal = DialogPrimitive.Portal;

function DialogOverlay({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Overlay>) {
    return (
        <DialogPrimitive.Overlay
            data-slot="dialog-overlay"
            className={cn(
                // 退场动画期间不再拦截点击，关闭后的下一次点击直达页面
                "fixed inset-0 z-50 bg-black/35 data-[state=open]:animate-in data-[state=closed]:pointer-events-none data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0",
                className,
            )}
            {...props}
        />
    );
}

const widths = {
    sm: "sm:max-w-[480px]",
    md: "sm:max-w-[680px]",
    lg: "sm:max-w-[960px] max-sm:h-dvh max-sm:max-h-none max-sm:rounded-none",
} as const;

function DialogContent({
    className,
    size = "md",
    children,
    showCloseButton = true,
    onOpenAutoFocus,
    onCloseAutoFocus,
    onKeyDown,
    tall = false,
    style,
    ...props
}: React.ComponentProps<typeof DialogPrimitive.Content> & {
    size?: keyof typeof widths;
    showCloseButton?: boolean;
    /** 打开即固定最大高度（至多 840px），用于异步或不定长内容。 */
    tall?: boolean;
}) {
    const { t, onDialogKeyDown } = useDesign();
    const focus = useFocusReturn({ onOpenAutoFocus, onCloseAutoFocus });
    // 首次交互时锁定当前高度，避免后续表单展开或报错撑动弹窗外框
    const [height, setHeight] = React.useState<number>();
    const settle = tall
        ? undefined
        : (e: React.SyntheticEvent<HTMLDivElement>) => {
              const box = e.currentTarget.getBoundingClientRect().height;
              setHeight((h) => h ?? box);
          };
    return (
        <DialogPortal>
            <DialogOverlay />
            <DialogPrimitive.Content
                data-slot="dialog-content"
                className={cn(
                    "fixed left-[50%] top-[50%] z-50 flex max-h-[calc(100dvh-3rem)] w-full max-w-[calc(100%-2rem)] translate-x-[-50%] translate-y-[-50%] flex-col overflow-hidden rounded-2xl border border-border-strong bg-background p-0 outline-none data-[state=open]:animate-in data-[state=closed]:pointer-events-none data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 data-[state=open]:duration-150 data-[state=open]:ease-out data-[state=closed]:duration-150 data-[state=closed]:ease-out",
                    widths[size],
                    tall && "h-[min(840px,calc(100dvh-3rem))]",
                    className,
                )}
                onKeyDown={(e) => {
                    onKeyDown?.(e);
                    if (!e.defaultPrevented) onDialogKeyDown?.(e);
                }}
                onPointerDownCapture={settle}
                onMouseDownCapture={settle}
                onKeyDownCapture={settle}
                onClickCapture={settle}
                onInputCapture={settle}
                style={height === undefined ? style : { ...style, height }}
                {...props}
                {...focus}
            >
                {children}
                {showCloseButton && (
                    <DialogPrimitive.Close asChild>
                        <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            aria-label={t("common.close")}
                            className="absolute right-4 top-4 text-subtle-foreground"
                        >
                            <X />
                        </Button>
                    </DialogPrimitive.Close>
                )}
            </DialogPrimitive.Content>
        </DialogPortal>
    );
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
    return (
        <div
            data-slot="dialog-header"
            className={cn(
                "flex min-h-16 shrink-0 flex-col justify-center border-b border-border-subtle px-6 pt-5 pb-4 pr-16",
                className,
            )}
            {...props}
        />
    );
}

function DialogTitle({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Title>) {
    return (
        <DialogPrimitive.Title
            data-slot="dialog-title"
            className={cn(
                "min-w-0 max-w-full text-lg font-semibold leading-snug wrap-anywhere text-foreground",
                className,
            )}
            {...props}
        />
    );
}

function DialogDescription({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Description>) {
    return (
        <DialogPrimitive.Description
            data-slot="dialog-description"
            className={cn("mt-1 min-w-0 max-w-full text-sm wrap-anywhere text-muted-foreground", className)}
            {...props}
        />
    );
}

function DialogBody({
    className,
    error,
    disabled,
    children,
    ...props
}: React.ComponentProps<"div"> & { error?: string | null; disabled?: boolean }) {
    return (
        <div
            data-slot="dialog-body"
            className={cn(
                // 保留滚动条槽宽防止内容超出时挤压表单（样式见 base.css）
                "flex min-h-0 flex-1 flex-col gap-5 scroll-y py-5 pr-4 pl-6",
                className,
            )}
            {...props}
        >
            {error ? <DialogAlert>{error}</DialogAlert> : null}
            <fieldset disabled={disabled} className="m-0 flex min-w-0 flex-col gap-5 border-0 p-0 disabled:opacity-50">
                {children}
            </fieldset>
        </div>
    );
}

/** 提交快捷键只对弹窗里的表单生效（见 submitOnModEnter），页脚不在表单里（只读弹窗）时不显示。 */
function ShortcutHint() {
    const { t, submitShortcutLabel } = useDesign();
    return <span className="hidden [form_&]:inline">{t("dialog.hint", { key: submitShortcutLabel })}</span>;
}

function DialogFooter({
    className,
    hint = <ShortcutHint />,
    children,
    ...props
}: React.ComponentProps<"div"> & { hint?: React.ReactNode }) {
    return (
        <div
            data-slot="dialog-footer"
            className={cn(
                "flex min-h-16 shrink-0 items-center gap-3 border-t border-border-subtle px-6 py-3.5",
                className,
            )}
            {...props}
        >
            {hint ? (
                <div className="mr-auto min-w-0 truncate text-xs text-subtle-foreground max-sm:hidden">{hint}</div>
            ) : null}
            <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-2">{children}</div>
        </div>
    );
}

/** 弹窗内定高滚动区（经 className 设 h-*），避免动态结果推动下方字段。 */
function DialogPane({
    placeholder,
    className,
    children,
    ...props
}: React.ComponentProps<"div"> & { placeholder?: React.ReactNode }) {
    return (
        <div
            data-dialog-pane=""
            className={cn("flex shrink-0 flex-col gap-2 overflow-y-auto rounded-xl bg-muted p-3 text-xs", className)}
            {...props}
        >
            {children ?? <p className="m-auto text-center text-subtle-foreground">{placeholder}</p>}
        </div>
    );
}

function DialogAlert({ tone = "critical", children }: { tone?: "critical" | "warning"; children: React.ReactNode }) {
    return (
        <div
            role={tone === "critical" ? "alert" : "status"}
            className={cn(
                "flex items-start gap-2.5 rounded-xl px-4 py-3 text-sm font-medium",
                tone === "critical"
                    ? "border border-danger-line bg-danger-subtle text-danger"
                    : "border border-warning-line bg-warning-subtle text-warning",
            )}
        >
            <AlertCircle className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span className="min-w-0 break-words">{children}</span>
        </div>
    );
}

export {
    Dialog,
    DialogAlert,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogOverlay,
    DialogPane,
    DialogPortal,
    DialogTitle,
    ShortcutHint,
};
