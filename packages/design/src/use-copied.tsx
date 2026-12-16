import * as React from "react";
import { toast } from "sonner";
import { useDesignT } from "./provider.js";

/**
 * 复制到剪贴板并就地回报: copied 在 1.5 秒内为刚复制的值, 由触发控件自己换成对勾或 "已复制", 不弹成功通知
 * (通知落在固定角落, 会压住正在操作的区域); 失败以通知说明原因.
 */
export function useCopied() {
    const t = useDesignT();
    const [copied, setCopied] = React.useState<string | null>(null);
    const timer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    React.useEffect(() => () => clearTimeout(timer.current), []);
    const copy = React.useCallback(
        async (value: string) => {
            try {
                await navigator.clipboard.writeText(value);
            } catch (err) {
                toast.error(t("copy.failed"), { description: err instanceof Error ? err.message : String(err) });
                return false;
            }
            setCopied(value);
            clearTimeout(timer.current);
            timer.current = setTimeout(() => setCopied(null), 1500);
            return true;
        },
        [t],
    );
    return { copied, copy };
}

/** 读屏用的复制结果播报 (视觉上不占位). */
export function CopiedStatus({ copied }: { copied: boolean }) {
    const t = useDesignT();
    return (
        <span role="status" className="sr-only">
            {copied ? t("copy.done") : ""}
        </span>
    );
}
