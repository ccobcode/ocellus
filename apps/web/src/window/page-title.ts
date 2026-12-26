import * as React from "react";

/** 记录的上一级不是它自己的列表页时，页面自报的那一页；overview 为组织概览。 */
export type PageParent = "overview";

/** 页面标题的接收者：外框据此写面包屑末级与 document.title，会话副栏据此写标签名。 */
export const PageTitle = React.createContext<((title: string, parent?: PageParent) => void) | null>(null);

/** 页面加载到自己的标题（记录名，会话名）后回报给所在的外框；离开时清空。 */
export function usePageTitle(title: string | null | undefined, parent?: PageParent) {
    const set = React.useContext(PageTitle);
    React.useEffect(() => {
        if (!title || !set) return;
        set(title, parent);
        return () => set("");
    }, [set, title, parent]);
}
