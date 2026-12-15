/** 宿主统一响应信封 (code 等于 HTTP 状态码, 2xx 为成功). */
export interface Envelope<T> {
    code: number;
    message: string;
    /** 错误词表键 (errors.<key>), 命中时 apiJSON 会本地化 message. */
    key?: string;
    args?: Record<string, string | number>;
    data?: T | null;
}

export interface Page<T> {
    items: T[];
    total: number;
}

export interface Organization {
    id: number;
    key: string;
    name: string;
    description: string;
    workspace_id: number;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export interface User {
    username: string;
    developer?: boolean;
    /** 平台级独立工作空间 ID, 供全局会话外框 (/sessions) 使用. */
    platform_workspace_id?: number;
    /** 平台级独立工作空间的显示名 (它不在组织列表里). */
    platform_workspace_name?: string;
}
