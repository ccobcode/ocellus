import { LogoMark } from "@ocellus/design";
import { ExpertMark } from "@/agent/workspace/expert-mark";
import { BASE_ROLE } from "@/agent/lib/meta";
import { usePluginIcon } from "@/agent/plugin-port";
import { cn } from "@ocellus/design";

export function rolePlugin(role: string): string {
    const i = role.indexOf(":");
    return i > 0 ? role.slice(0, i) : "";
}

/** 提取声明了图标的插件 ID 列表, 供 useEnsurePlugins 预加载前端模块. */
export function iconPlugins(roles: readonly { name: string; icon?: string }[] | null | undefined): string[] {
    return [
        ...new Set(
            (roles ?? [])
                .filter((r) => r.icon)
                .map((r) => rolePlugin(r.name))
                .filter(Boolean),
        ),
    ];
}

/** 角色图标: 内置 Agent 为 LogoMark, 插件角色取插件 icons 表, 缺省回退 ExpertMark. */
export function RoleMark({ role, icon, className }: { role: string; icon?: string; className?: string }) {
    const Glyph = usePluginIcon(rolePlugin(role), role === BASE_ROLE ? undefined : icon);
    if (role === BASE_ROLE) return <LogoMark className={cn("size-4 shrink-0 rounded-sm", className)} />;
    if (Glyph) return <Glyph className={cn("size-4 shrink-0", className)} aria-hidden />;
    return <ExpertMark className={cn("size-4", className)} />;
}
