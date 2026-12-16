import { Check, CircleX, Info, TriangleAlert, X } from "lucide-react";
import { Toaster as Sonner } from "sonner";
import { StatusGlyph } from "../components/bits.js";
import { useDesignT } from "../provider.js";

/** 右上角固定浮动通知容器 (样式见 styles/base.css 的 .toast-region). */
export function Toaster({ dark }: { dark: boolean }) {
    const t = useDesignT();
    const button =
        "-my-0.5 h-6 shrink-0 rounded-md px-2 text-xs transition-colors focus-visible:ring-2 focus-visible:ring-inverse-foreground/40 outline-none pointer-coarse:h-8";
    return (
        <div className="toast-region pointer-events-none fixed right-4 bottom-4 z-50 isolate max-h-[calc(100dvh-2rem)] w-[min(22rem,calc(100vw-2rem))] overflow-y-auto overscroll-contain rounded-xl">
            <Sonner
                theme={dark ? "dark" : "light"}
                position="bottom-right"
                containerAriaLabel={t("settings.notifications")}
                closeButton
                expand
                visibleToasts={Number.POSITIVE_INFINITY}
                swipeDirections={[]}
                icons={{
                    success: <Check className="size-4" />,
                    error: <CircleX className="size-4 text-danger-on-inverse" />,
                    warning: <TriangleAlert className="size-4 text-warning-on-inverse" />,
                    info: <Info className="size-4" />,
                    loading: <StatusGlyph status="run" className="size-4" />,
                    close: <X aria-hidden className="size-3.5" />,
                }}
                toastOptions={{
                    unstyled: true,
                    closeButtonAriaLabel: t("notify.close"),
                    classNames: {
                        toast: "flex items-start gap-2.5 rounded-xl bg-inverse py-2.5 pr-2.5 pl-3 text-sm text-inverse-foreground",
                        icon: "flex h-5 w-4 shrink-0 items-center justify-center text-inverse-foreground/60 [&_svg]:size-4",
                        content: "min-w-0 flex-1 select-text",
                        title: "leading-5 text-inverse-foreground!",
                        description: "mt-0.5 text-xs leading-4 text-inverse-foreground/60!",
                        actionButton: `${button} bg-inverse-foreground/10 font-medium text-inverse-foreground hover:bg-inverse-foreground/18`,
                        cancelButton: `${button} text-inverse-foreground/60 hover:bg-inverse-foreground/10 hover:text-inverse-foreground`,
                        closeButton:
                            "order-last grid size-5 shrink-0 place-items-center rounded-md bg-transparent! text-inverse-foreground/45! transition-colors outline-none hover:bg-inverse-foreground/10! hover:text-inverse-foreground! focus-visible:ring-2 focus-visible:ring-inverse-foreground/40 pointer-coarse:size-8 pointer-coarse:-my-1.5",
                    },
                }}
            />
        </div>
    );
}
