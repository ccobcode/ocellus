import { DesignProvider, Toaster, translateDesign, useDark } from "@ocellus/design";
import * as React from "react";
import { contribute } from "@/app/contributions";
import { dictionaryOf } from "@/app/messages";
import { Providers } from "@/app/providers";
import { FileIcon } from "@/components/file-icon";
import { I18nProvider, type Locale, type TKey, useLocale, useT } from "@/i18n";
import { exactLocale, LOCALE_COOKIE, resolveLocale } from "@/i18n/locale";
import { useHighlight } from "@/lib/use-highlight";
import { Link, NavigationRouter, useRouter } from "@/navigation";
import { ConsoleErrorBoundary } from "@/window/console-error";
import "@/window/lib/theme";
import "@/window/lib/typography";

let contributed = false;
function ensureContributed() {
    if (contributed) return;
    contributed = true;
    contribute();
}

const LANG_EXT: Record<string, string> = {
    bash: "sh",
    shell: "sh",
    zsh: "sh",
    console: "sh",
    javascript: "js",
    typescript: "ts",
    python: "py",
    rust: "rs",
    ruby: "rb",
    markdown: "md",
    yml: "yaml",
};

function DesignBridge({ children }: { children: React.ReactNode }) {
    const locale = useLocale();
    const consoleT = useT();
    const router = useRouter();
    const dark = useDark();

    // 设计系统的返回键按层级上钻 (navigation.up)
    const designRouter = React.useMemo(
        () => ({
            push: (href: string) => router.push(href),
            back: (fallback: string) => router.up(fallback),
        }),
        [router],
    );

    const designT = React.useCallback(
        (key: string, vars?: Record<string, string | number>) => {
            const text = consoleT(key as TKey, vars);
            return text === key ? translateDesign(locale, key, vars) : text;
        },
        [locale, consoleT],
    );

    const renderCodeIcon = React.useCallback(
        (lang: string | undefined, className: string) => (
            <FileIcon name={`code.${LANG_EXT[lang ?? ""] ?? lang ?? "txt"}`} className={className} />
        ),
        [],
    );

    return (
        <DesignProvider
            locale={locale}
            t={designT}
            Link={Link}
            router={designRouter}
            useCodeHighlight={useHighlight}
            renderCodeIcon={renderCodeIcon}
        >
            {children}
            <Toaster dark={dark} />
        </DesignProvider>
    );
}

function readInitialLocale(): { chosen: Locale | null; locale: Locale } {
    const cookie = document.cookie
        .split(";")
        .map((v) => v.trim())
        .find((v) => v.startsWith(`${LOCALE_COOKIE}=`))
        ?.slice(LOCALE_COOKIE.length + 1);
    const chosen = exactLocale(cookie);
    const locale = resolveLocale(chosen, navigator.languages);
    document.documentElement.lang = locale;
    return { chosen, locale };
}

/** 控制台根组件: 装配路由, 双语词表, 设计系统, QueryClient, SSE 变更流与错误边界, 并在首次渲染前登记界面贡献. */
export function ConsoleRoot({
    messages,
    children,
}: {
    messages: Record<Locale, Readonly<Record<string, string>>>;
    children: React.ReactNode;
}) {
    ensureContributed();
    const [{ chosen, locale, dictionary }] = React.useState(() => {
        const initial = readInitialLocale();
        return { ...initial, dictionary: dictionaryOf(initial.locale, messages[initial.locale]) };
    });
    return (
        <NavigationRouter>
            <I18nProvider locale={locale} chosen={chosen} messages={dictionary}>
                <DesignBridge>
                    <Providers>
                        <ConsoleErrorBoundary>{children}</ConsoleErrorBoundary>
                    </Providers>
                </DesignBridge>
            </I18nProvider>
        </NavigationRouter>
    );
}
