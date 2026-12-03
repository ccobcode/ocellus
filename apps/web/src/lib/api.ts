import { type TKey, tNow } from "@/i18n";
import { notifyUnauthorized } from "./console";
import type { Envelope } from "./types";

/** 统一 fetch 封装: 非登录接口返回 401 时触发未授权回调. */
export async function apiFetch(path: string, init?: RequestInit): Promise<Response> {
    const res = await fetch(path, init);
    if (res.status === 401 && !path.startsWith("/api/v1/auth/")) {
        notifyUnauthorized();
    }
    return res;
}

export const ok = (env: Pick<Envelope<unknown>, "code">): boolean => env.code >= 200 && env.code < 300;

const CREATED = 201;

/** HTTP 201 表示新建记录 (200 表示命中已有记录). */
export const created = (env: Pick<Envelope<unknown>, "code">): boolean => env.code === CREATED;

/** 按 errors.<key> 翻译服务端错误码, 未命中词表返回 null. */
export function errorText(key: string, args?: Record<string, string | number>): string | null {
    const id = `errors.${key}` as TKey;
    const text = tNow(id, args);
    return text === id ? null : text;
}

export class HttpError extends Error {
    readonly status: number;
    constructor(status: number, message?: string) {
        super(message || `HTTP ${status}`);
        this.status = status;
    }
}

/** 拉取二进制响应; 失败时解析信封错误并抛出 HttpError. */
export async function apiBlob(path: string, init?: RequestInit): Promise<Blob> {
    const res = await apiFetch(path, init);
    if (res.ok) return res.blob();
    const env = (await res.json().catch(() => null)) as Envelope<unknown> | null;
    throw new HttpError(res.status, (env?.key ? errorText(env.key, env.args) : null) ?? env?.message);
}

export const isNotFound = (failure: unknown) => failure instanceof HttpError && failure.status === 404;

/** 请求并解析统一信封, 命中 errors.<key> 时以本地化文案覆盖 message. */
export async function apiJSON<T>(path: string, init?: RequestInit): Promise<Envelope<T>> {
    const res = await apiFetch(path, init);
    let env: Envelope<T>;
    try {
        env = (await res.json()) as Envelope<T>;
    } catch {
        throw new HttpError(res.status);
    }
    const text = env.key ? errorText(env.key, env.args) : null;
    return text ? { ...env, message: text } : env;
}

export function apiSend<T>(path: string, method: string, body?: unknown, keepalive?: boolean): Promise<Envelope<T>> {
    return apiJSON<T>(path, {
        method,
        headers: body === undefined ? undefined : { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
        keepalive,
    });
}
