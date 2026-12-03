/** 浏览器 localStorage 轻量持久化 (键前缀 ocellus-, 不可写时静默降级; 读取原样返回). */
const key = (name: string) => `ocellus-${name}`;

export function recall(name: string): unknown {
    try {
        return JSON.parse(localStorage.getItem(key(name)) ?? "null") ?? undefined;
    } catch {
        return undefined;
    }
}

export function remember(name: string, value: unknown) {
    try {
        if (value === undefined) localStorage.removeItem(key(name));
        else localStorage.setItem(key(name), JSON.stringify(value));
    } catch {
        // 忽略存储写入错误.
    }
}

const byWorkspace = (name: string): Record<string, unknown> => {
    const all = recall(name);
    return all && typeof all === "object" && !Array.isArray(all) ? (all as Record<string, unknown>) : {};
};

export const recallFor = (name: string, workspaceID: number): unknown => byWorkspace(name)[String(workspaceID)];

export function rememberFor(name: string, workspaceID: number, value: unknown) {
    const all = byWorkspace(name);
    if (value === undefined) delete all[String(workspaceID)];
    else all[String(workspaceID)] = value;
    remember(name, all);
}
