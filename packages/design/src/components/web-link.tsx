import * as React from "react";
import { defaultUrlTransform } from "react-markdown";

export const OpenLinkContext = React.createContext<((href: string) => boolean) | null>(null);
export const LinkBaseContext = React.createContext<((path: string, key: string) => string | undefined) | null>(null);

export function useContentUrls(): (url: string, key: string) => string {
    const base = React.useContext(LinkBaseContext);
    return React.useCallback(
        (url: string, key: string) => {
            const safe = defaultUrlTransform(url);
            if (!safe || safe.startsWith("#") || safe.startsWith("//") || /^[a-z][a-z\d+.-]*:/i.test(safe)) return safe;
            return base?.(safe, key) ?? "";
        },
        [base],
    );
}

export function WebLink({
    href,
    className,
    children,
}: {
    href?: string;
    className?: string;
    children: React.ReactNode;
}) {
    const open = React.useContext(OpenLinkContext);
    if (!href) return <span>{children}</span>;
    return (
        <a
            href={href}
            target="_blank"
            rel="noreferrer noopener"
            className={className}
            onClick={(e) => {
                if (!open || e.button !== 0) return;
                if (open(href)) e.preventDefault();
            }}
        >
            {children}
        </a>
    );
}
