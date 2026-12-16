import * as React from "react";
import type { DesignLocale, DesignT } from "./i18n.js";
import { watchTruncatedTitles } from "./truncated-title.js";

export interface DesignLinkProps extends Omit<React.AnchorHTMLAttributes<HTMLAnchorElement>, "href"> {
    href: string;
    children?: React.ReactNode;
}

export type DesignLinkComponent = React.ComponentType<DesignLinkProps>;

export interface DesignRouter {
    push: (href: string) => void;
    /** 有应用内历史时后退一步, 否则跳转 fallback. */
    back: (fallback: string) => void;
}

export interface CodeHighlightToken {
    content: string;
    className?: string;
    color?: string;
    fontStyle?: number;
}

export interface DesignProviderProps {
    locale: DesignLocale;
    /** 宿主翻译函数, 缺失键回退至 translateDesign. */
    t: DesignT;
    Link: DesignLinkComponent;
    router: DesignRouter;
    /** 无条件调用的代码高亮 Hook. */
    useCodeHighlight: (code: string, lang?: string) => CodeHighlightToken[][] | null;
    renderCodeIcon: (lang: string | undefined, className: string) => React.ReactNode;
    children: React.ReactNode;
}

export interface DesignConfig extends Omit<DesignProviderProps, "children"> {
    brandIconSrc: string;
    submitShortcutLabel: string;
    onDialogKeyDown: React.KeyboardEventHandler<HTMLDivElement>;
}

const submitOnModEnter: React.KeyboardEventHandler<HTMLDivElement> = (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
        const form = e.currentTarget.querySelector("form");
        if (form) {
            e.preventDefault();
            form.requestSubmit();
        }
    }
};

const submitShortcutLabel =
    typeof navigator !== "undefined" && /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent)
        ? "⌘↵"
        : "Ctrl+Enter";

const DesignContext = React.createContext<DesignConfig | null>(null);

export function DesignProvider({ children, ...props }: DesignProviderProps) {
    const { locale, t, Link, router, useCodeHighlight, renderCodeIcon } = props;

    // 截断的文字悬停看全文 (见 truncated-title).
    React.useEffect(() => watchTruncatedTitles(document), []);

    const value = React.useMemo<DesignConfig>(
        () => ({
            locale,
            t,
            Link,
            router,
            useCodeHighlight,
            renderCodeIcon,
            brandIconSrc: "/brand/ocellus-icon-light.svg",
            submitShortcutLabel,
            onDialogKeyDown: submitOnModEnter,
        }),
        [locale, t, Link, router, useCodeHighlight, renderCodeIcon],
    );

    return <DesignContext.Provider value={value}>{children}</DesignContext.Provider>;
}

export function useDesign(): DesignConfig {
    const config = React.useContext(DesignContext);
    if (!config) throw new Error("design components must be rendered inside DesignProvider");
    return config;
}

export function useDesignT(): DesignT {
    return useDesign().t;
}

export function DesignLink(props: DesignLinkProps) {
    const { Link } = useDesign();
    return <Link {...props} />;
}
