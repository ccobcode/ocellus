const pending = new Map<string, Promise<void>>();

/** 注册组件前等样式就绪; 失败的样式节点移除, 下次可重试. */
export function loadPluginStyles(id: string, href: string): Promise<void> {
    const existing = pending.get(id);
    if (existing) return existing;
    const ready = new Promise<void>((resolve, reject) => {
        const link = document.createElement("link");
        link.rel = "stylesheet";
        link.href = href;
        link.dataset.pluginCss = id;
        link.onload = () => resolve();
        link.onerror = () => {
            link.remove();
            reject(new Error(`Failed to load styles for plugin ${id}`));
        };
        // 宿主工具类在后, 同名样式由宿主决定.
        document.head.insertBefore(link, document.head.firstChild);
    }).catch((error) => {
        pending.delete(id);
        throw error;
    });
    pending.set(id, ready);
    return ready;
}
