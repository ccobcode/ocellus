/** 地址栏解析: 区分 http(s) 网址与工作空间路径 (似主机名输入附带回退 URL). */

const SCHEME = /^[a-z][a-z\d+.-]*:\/\//i;

/** 规整用户输入为 http(s) URL (排除同源控制台地址), 无法识别返回 null. */
export function typedURL(raw: string, origin = ""): string | null {
    const text = raw.trim();
    if (!text || /\s/.test(text)) return null;
    let href = text;
    if (!/^https?:\/\//i.test(text)) {
        if (SCHEME.test(text)) return null;
        const authority = /^[^/?#]+/.exec(text)?.[0] ?? "";
        const match = /^([a-z0-9.-]+)(?::(\d{1,5}))?$/i.exec(authority);
        if (!match) return null;
        const host = match[1].toLowerCase();
        const ip = /^\d{1,3}(\.\d{1,3}){3}$/.test(host);
        const domain = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(host);
        const single = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(host);
        if (!ip && !domain && host !== "localhost" && !(single && match[2])) return null;
        href = `${domain ? "https" : "http"}://${text}`;
    }
    let url: URL;
    try {
        url = new URL(href);
    } catch {
        return null;
    }
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    if (origin && url.origin === origin) return null;
    return url.href;
}

/** 判断是否为宿主机绝对路径 (POSIX 或 Windows 盘符). */
export const isAbsolutePath = (path: string) => /^(?:[A-Za-z]:)?\//.test(path);

export function absoluteWorkspacePath(raw: string, root: string, home = ""): string {
    const path = workspacePath(raw);
    if (path === "~" || path.startsWith("~/")) return home ? workspacePath(home + path.slice(1)) : path;
    return isAbsolutePath(path) || !root ? path : workspacePath(`${root}/${path}`);
}

/** 规整用户输入路径 (去引号, 统一斜杠, 折叠 . 与 ..; 位于 root 下时转为相对路径). */
export function workspacePath(raw: string, root = ""): string {
    let text = raw
        .trim()
        .replace(/^(["'])(.*)\1$/, "$2")
        .replaceAll("\\", "/");
    const base = root.replaceAll("\\", "/").replace(/\/+$/, "");
    if (base && (text === base || text.startsWith(`${base}/`))) text = text.slice(base.length).replace(/^\/+/, "");
    const lead = /^(?:[A-Za-z]:)?\/|^~(?:\/|$)/.exec(text)?.[0] ?? "";
    const parts: string[] = [];
    let ups = 0;
    for (const part of text.slice(lead.length).split("/")) {
        if (!part || part === ".") continue;
        if (part !== "..") parts.push(part);
        else if (parts.length > 0) parts.pop();
        else if (!lead) ups++;
    }
    const body = [...Array<string>(ups).fill(".."), ...parts].join("/");
    return lead === "~" ? (body ? `~/${body}` : "~") : lead + body;
}

export const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

export function besidePath(file: string, rel: string): string {
    const lead = file.startsWith("/") ? "" : "/";
    const path = decodeURIComponent(new URL(rel, `file://${lead}${file}`).pathname);
    return lead ? path.slice(1) : path;
}

export function splitPath(path: string): { dir: string; name: string } {
    const cut = path.lastIndexOf("/");
    if (cut < 0) return { dir: "", name: path };
    const dir = path.slice(0, cut);
    return { dir: dir === "" || /^[A-Za-z]:$/.test(dir) ? `${dir}/` : dir, name: path.slice(cut + 1) };
}

export type Address =
    { kind: "web"; url: string } | { kind: "path"; path: string; url: string | null } | { kind: "invalid" };

export function readAddress(raw: string, root = "", origin = ""): Address | null {
    const text = raw.trim();
    if (!text) return null;
    if (SCHEME.test(text)) {
        const url = typedURL(text, origin);
        return url ? { kind: "web", url } : { kind: "invalid" };
    }
    return { kind: "path", path: workspacePath(text, root), url: typedURL(text, origin) };
}

export function completionOf(raw: string, root = ""): { dir: string; prefix: string } | null {
    const text = raw.trim();
    if (!text || SCHEME.test(text)) return null;
    const path = workspacePath(text, root);
    if (/[\\/]$/.test(text) || path === "") return { dir: path, prefix: "" };
    const { dir, name } = splitPath(path);
    return { dir, prefix: name };
}

/** 文件树拖入聊天区的自定义 MIME 类型 (每行一个文件绝对路径). */
export const PATH_DRAG = "application/x-ocellus-path";
