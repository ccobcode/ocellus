import * as React from "react";
import type { User } from "@/lib/types";

/** 当前运行时会话用户信息 (经 auth.session 获取, 未就绪时为 null). */
export const UserContext = React.createContext<User | null>(null);

export function useUser(): User | null {
    return React.useContext(UserContext);
}

/** 开发者模式开关 (对应后端 OCELLUS_DEVELOPER). */
export function useDeveloper(): boolean {
    return useUser()?.developer === true;
}

/** 平台级独立工作空间 ID (未就绪时为 0). */
export function usePlatformWorkspace(): number {
    return useUser()?.platform_workspace_id ?? 0;
}
