/**
 * 浮层关闭时将焦点归还至浮层外最后聚焦的元素, 覆盖代码打开浮层与内部 autoFocus 导致 Radix 无法还原焦点的场景.
 * 调用方在 onCloseAutoFocus 中 preventDefault 或目标已卸载时交由 Radix 默认处理.
 */
const OVERLAY = '[role="dialog"], [role="alertdialog"], [data-radix-popper-content-wrapper]';

let outside: HTMLElement | null = null;
let returning = false;

/** 浮层关闭归还焦点期间为 true, 供悬浮提示跳过这次程序聚焦 (只显示焦点框). */
export const returningFocus = () => returning;

if (typeof document !== "undefined") {
    document.addEventListener(
        "focusin",
        (event) => {
            const el = event.target;
            if (el instanceof HTMLElement && !el.closest(OVERLAY)) outside = el;
        },
        true,
    );
}

export function useFocusReturn({
    onOpenAutoFocus,
    onCloseAutoFocus,
}: {
    onOpenAutoFocus?: (event: Event) => void;
    onCloseAutoFocus?: (event: Event) => void;
}) {
    return {
        onOpenAutoFocus,
        onCloseAutoFocus: (event: Event) => {
            onCloseAutoFocus?.(event);
            if (event.defaultPrevented || !outside?.isConnected) return;
            event.preventDefault();
            returning = true;
            try {
                outside.focus({ preventScroll: true });
            } finally {
                returning = false;
            }
        },
    };
}
