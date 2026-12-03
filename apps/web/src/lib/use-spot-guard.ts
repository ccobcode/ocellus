import * as React from "react";

const GUARD_MS = 450;

/** 同位置短时间连点防护 (忽略键盘触发), 返回 true 时应丢弃本次点击. */
export function useSpotGuard(): (e?: React.MouseEvent) => boolean {
    const last = React.useRef<{ x: number; y: number; t: number } | null>(null);
    return React.useCallback((e?: React.MouseEvent) => {
        if (!e || e.detail === 0) return false;
        const at = last.current;
        const now = e.timeStamp;
        const same = at && Math.hypot(e.clientX - at.x, e.clientY - at.y) <= 4;
        last.current = { x: e.clientX, y: e.clientY, t: now };
        // 被忽略的点击同样刷新时间戳, 持续拦截快速连点.
        return Boolean(same && at && now - at.t < GUARD_MS);
    }, []);
}
