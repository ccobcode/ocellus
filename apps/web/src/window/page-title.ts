import * as React from "react";

/** 页面标题的接收者：外框据此写面包屑末级与 document.title，会话侧栏据此写标签名。 */
export const PageTitle = React.createContext<((title: string) => void) | null>(null);

/** 页面加载到自己的标题（记录名，会话名）后回报给所在的外框；离开时清空。 */
export function usePageTitle(title: string | null | undefined) {
    const set = React.useContext(PageTitle);
    React.useEffect(() => {
        if (!title || !set) return;
        set(title);
        return () => set("");
    }, [set, title]);
}
