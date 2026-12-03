import { ExternalLink, RotateCw } from "lucide-react";
import * as React from "react";
import { Button } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { typedURL } from "./address";
import { workspaceFileOf } from "./api";
import { useT } from "@/i18n";

/** 规范化内置浏览器可打开的 http(s) URL (排除同源控制台以维持 iframe 沙箱隔离). */
export function webURL(raw: string): string | null {
    const text = raw.trim();
    if (!text) return null;
    let url: URL;
    try {
        url = new URL(/^[a-z][a-z\d+.-]*:/i.test(text) ? text : `https://${text}`);
    } catch {
        return null;
    }
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    if (url.origin === window.location.origin) return null;
    return url.href;
}

export const webTitle = (url: string) => {
    try {
        return new URL(url).host;
    } catch {
        return url;
    }
};

export function openContentLink(open: (tab: { kind: "web"; url: string } | { kind: "file"; path: string }) => void) {
    return (href: string) => {
        const file = workspaceFileOf(href);
        if (file) {
            open({ kind: "file", path: file.path });
            return true;
        }
        const url = webURL(href);
        if (!url) return false;
        open({ kind: "web", url });
        return true;
    };
}

export function AddressBar({
    value,
    onChange,
    onSubmit,
    invalid = false,
    hint,
    inputRef,
    ...rest
}: {
    value: string;
    onChange: (value: string) => void;
    onSubmit: () => void;
    invalid?: boolean;
    hint?: string;
    inputRef?: React.Ref<HTMLInputElement>;
} & Omit<React.ComponentProps<"input">, "value" | "onChange" | "onSubmit" | "ref" | "className">) {
    const t = useT();
    return (
        <form
            className="min-w-0 flex-1"
            onSubmit={(e) => {
                e.preventDefault();
                onSubmit();
            }}
        >
            <input
                aria-label={t("browser.address")}
                {...rest}
                ref={inputRef}
                value={value}
                onChange={(e) => onChange(e.target.value)}
                aria-invalid={invalid}
                title={invalid ? hint : undefined}
                spellCheck={false}
                autoComplete="off"
                className={cn(
                    "h-7 w-full rounded-md bg-fill px-2.5 font-mono text-xs text-foreground outline-none focus-ring placeholder:font-sans placeholder:text-subtle-foreground",
                    invalid && "text-danger",
                )}
            />
        </form>
    );
}

export function BrowserTab({ url, onTitle }: { url: string; onTitle?: (title: string) => void }) {
    const t = useT();
    // 通过递增 reload 键重挂载 iframe 实现跨源刷新.
    const [address, setAddress] = React.useState(url);
    const [src, setSrc] = React.useState(url);
    const [reload, setReload] = React.useState(0);
    const [invalid, setInvalid] = React.useState(false);

    const go = () => {
        const next = typedURL(address, window.location.origin);
        setInvalid(!next);
        if (!next) return;
        setAddress(next);
        setSrc(next);
        setReload((n) => n + 1);
        onTitle?.(webTitle(next));
    };

    return (
        <div className="flex min-h-0 flex-1 flex-col">
            <div className="flex h-10 shrink-0 items-center gap-1 px-2">
                <Button
                    size="icon-xs"
                    variant="ghost"
                    muted
                    title={t("browser.reload")}
                    aria-label={t("browser.reload")}
                    onClick={() => setReload((n) => n + 1)}
                >
                    <RotateCw className="size-3.5" />
                </Button>
                <AddressBar
                    value={address}
                    onChange={(next) => {
                        setAddress(next);
                        setInvalid(false);
                    }}
                    onSubmit={go}
                    invalid={invalid}
                    hint={t("browser.invalid")}
                />
                <Button size="icon-xs" variant="ghost" muted asChild title={t("browser.openWindow")}>
                    <a href={src} target="_blank" rel="noreferrer noopener" aria-label={t("browser.openWindow")}>
                        <ExternalLink className="size-3.5" />
                    </a>
                </Button>
            </div>
            <iframe
                key={reload}
                src={src}
                title={webTitle(src)}
                sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"
                referrerPolicy="no-referrer"
                className="min-h-0 w-full flex-1 border-0 bg-white"
            />
            <p className="shrink-0 border-t border-border-subtle px-3 py-1 text-2xs text-subtle-foreground">
                {t("browser.note")}
            </p>
        </div>
    );
}
