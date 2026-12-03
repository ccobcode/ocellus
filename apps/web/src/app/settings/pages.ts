import * as React from "react";

/** 按路由末段映射 settings/pages/<slug>.tsx; 模块加载期创建 React.lazy, 避免渲染期重建打断分区过渡. */
export const settingsPages: Record<string, React.ComponentType> = Object.fromEntries(
    Object.entries(import.meta.glob<{ default: React.ComponentType }>("./pages/*.tsx")).map(([path, load]) => [
        path.slice("./pages/".length, -".tsx".length),
        React.lazy(load),
    ]),
);
