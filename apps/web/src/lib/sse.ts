import { apiFetch, HttpError } from "./api";

const isFatal = (err: unknown) =>
    err instanceof HttpError && (err.status === 401 || err.status === 403 || err.status === 404);

export const retryDelay = (attempt: number) => Math.min(30_000, 1000 * 2 ** Math.max(0, attempt - 1));

/** 基于 fetch 的 SSE 读取器 (以读取 HTTP 状态码), 按空行切帧并合并 data 行. */
export async function streamEvents(
    url: string,
    signal: AbortSignal,
    onEvent: (data: string) => void,
    onOpen: () => void,
): Promise<void> {
    const res = await apiFetch(url, {
        headers: { Accept: "text/event-stream" },
        signal,
        cache: "no-store",
    });
    if (!res.ok || !res.body) throw new HttpError(res.status);
    onOpen();
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    let rest = "";
    let data: string[] = [];
    for (;;) {
        const { value, done } = await reader.read();
        if (done) return;
        const lines = (rest + value).split("\n");
        rest = lines.pop() ?? "";
        for (const line of lines) {
            if (line.startsWith("data:")) data.push(line.slice(line.startsWith("data: ") ? 6 : 5));
            else if (line === "") {
                const text = data.join("\n");
                data = [];
                if (text) onEvent(text);
            }
        }
    }
}

/** 自动指数退避重连的 SSE 订阅 (401/403/404 视为致命错误并停止重连), 返回取消函数. */
export function followStream(
    url: () => string,
    onEvent: (data: string) => void,
    onOpen: () => void,
    opts: { before?: () => Promise<void>; onDrop?: (err: unknown, fatal: boolean) => void } = {},
): () => void {
    let stopped = false;
    let ac: AbortController | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    void (async () => {
        let attempt = 0;
        while (!stopped) {
            ac = new AbortController();
            let err: unknown;
            try {
                await opts.before?.();
                if (stopped) return;
                await streamEvents(url(), ac.signal, onEvent, () => {
                    attempt = 0;
                    onOpen();
                });
            } catch (e) {
                err = e;
            }
            if (stopped) return;
            const fatal = isFatal(err);
            opts.onDrop?.(err, fatal);
            if (fatal) return;
            attempt++;
            await new Promise<void>((resolve) => {
                timer = setTimeout(resolve, retryDelay(attempt));
            });
        }
    })();
    return () => {
        stopped = true;
        clearTimeout(timer);
        ac?.abort();
    };
}
