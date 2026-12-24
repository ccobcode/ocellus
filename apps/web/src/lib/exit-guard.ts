import * as React from "react";

/** 改动能留多久：page 随所在页面消失，tab 离开页面后还在、随浏览器标签页消失。 */
type Lifetime = "page" | "tab";

const guards = new Map<symbol, Lifetime>();

window.addEventListener("beforeunload", (e) => {
    if (guards.size > 0) e.preventDefault();
});

/** 去往站内别的页面会不会丢掉未保存的改动（见 navigation 的 leaving）。 */
export const leavingLosesEdits = () => [...guards.values()].includes("page");

/** 未保存改动的守卫：关闭或刷新页面前由浏览器确认，随页面消失的改动在站内跳转前也确认。 */
export function useExitGuard(active: boolean, lifetime: Lifetime) {
    // 会话页在后台隐藏时普通的 effect 都会撤掉，改动却还在；insertion effect 到真正卸载才撤
    React.useInsertionEffect(() => {
        if (!active) return;
        const id = Symbol("exit-guard");
        guards.set(id, lifetime);
        return () => {
            guards.delete(id);
        };
    }, [active, lifetime]);
}
