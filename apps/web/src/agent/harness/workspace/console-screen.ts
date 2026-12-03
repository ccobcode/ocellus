// i18n-allow-file: 这里拼的是随用户输入发给模型的 "控制台上开着什么", 给模型看的文字不译 (见 @docs/internals/i18n.md).
import { keyOfTab, type ScreenEnv, tabKind, type WorkspaceTab } from "@/window";

/** 同服务端 harness.MaxScreenBytes. */
const MAX_SCREEN_BYTES = 4000;
/** 生成随用户消息附带的控制台当前视图摘要 (无打开标签时返回空串). */
export function consoleScreen(
    workspaceID: number,
    tabs: WorkspaceTab[],
    activeKey: string | null,
    env: ScreenEnv,
): string {
    const opened = tabs.flatMap((t) => {
        const line = tabKind(t)?.screen?.(t as never, env);
        return line ? [{ key: keyOfTab(t), line }] : [];
    });
    if (workspaceID <= 0 || opened.length === 0) return "";
    const active = opened.find((t) => t.key === activeKey);
    const ordered = active ? [active, ...opened.filter((t) => t !== active)] : opened;
    const lines = [`工作空间 @{workspace:${workspaceID}}, 右侧开着的标签${active ? " (第一个是正在看的)" : ""}:`];
    const bytes = new TextEncoder();
    let size = bytes.encode(lines[0]).length;
    for (const [i, { line }] of ordered.entries()) {
        const rest = `- 另有 ${ordered.length - i} 个`;
        // 预留截断汇总行字节预算
        if (size + bytes.encode(line).length + bytes.encode(rest).length + 2 > MAX_SCREEN_BYTES) {
            lines.push(rest);
            break;
        }
        lines.push(line);
        size += bytes.encode(line).length + 1;
    }
    return lines.join("\n");
}
