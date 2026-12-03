import { attachScrollActivity, TooltipProvider } from "@ocellus/design";
import { QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { startChanges } from "@/lib/changes";
import { queryClient } from "@/lib/use-fetch";

const INPUT = ["pointerdown", "click", "keydown"] as const;

/*
 * 包装 Document.prototype.startViewTransition:
 * - 页面隐藏时直接抛出 InvalidStateError, 避免后台标签触发 React 过渡中止报错;
 * - 提交至浏览器截帧期间拦截点击与按键, 先在捕获阶段执行更新回调, 浏览器回调时复用结果.
 */
if ("startViewTransition" in Document.prototype) {
    const start = Document.prototype.startViewTransition;
    Document.prototype.startViewTransition = function (this: Document, options) {
        if (this.hidden) throw new DOMException("Document hidden", "InvalidStateError");
        const update = typeof options === "function" ? options : options?.update;
        if (!update) return start.call(this, options);
        let done = false;
        let result: unknown;
        const run = () => {
            if (!done) {
                done = true;
                for (const type of INPUT) window.removeEventListener(type, run, true);
                result = update();
            }
            return result;
        };
        const transition = start.call(this, typeof options === "function" ? run : { ...options, update: run });
        if (!done) for (const type of INPUT) window.addEventListener(type, run, true);
        return transition;
    };
}

export function Providers({ children }: { children: React.ReactNode }) {
    React.useEffect(() => startChanges(), []);
    React.useEffect(() => attachScrollActivity(), []);

    return (
        <QueryClientProvider client={queryClient}>
            <TooltipProvider delayDuration={200}>{children}</TooltipProvider>
        </QueryClientProvider>
    );
}
