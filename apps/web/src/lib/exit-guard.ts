import * as React from "react";

/** 全局未保存离开守卫: 任意活跃守卫触发浏览器 beforeunload 提示并阻止 Esc 返回. */
const guards = new Set<symbol>();

window.addEventListener("beforeunload", (e) => {
    if (guards.size > 0) e.preventDefault();
});

export const hasExitGuard = () => guards.size > 0;

export function useExitGuard(active: boolean) {
    React.useEffect(() => {
        if (!active) return;
        const id = Symbol("exit-guard");
        guards.add(id);
        return () => {
            guards.delete(id);
        };
    }, [active]);
}
