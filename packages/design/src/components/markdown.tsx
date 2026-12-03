import * as React from "react";
import ReactMarkdown, { type Components, type Options } from "react-markdown";
import { splitFrontmatter } from "../frontmatter.js";
import { type MarkdownSource, rehypePluginsFor, remarkPluginsFor } from "../markdown-pipeline.js";
import { useDesignT } from "../provider.js";
import { cn } from "../utils.js";
import { CodeBlock } from "./code-block.js";
import { Frontmatter } from "./frontmatter.js";
import { useContentUrls, WebLink } from "./web-link.js";

export type MdSize = "base" | "sm" | "xs";

export function codeOf(children: React.ReactNode) {
    const el = children as React.ReactElement<{ className?: string; children?: React.ReactNode }>;
    return {
        lang: /language-([\w+#.-]+)/.exec(el?.props?.className ?? "")?.[1],
        value: String(el?.props?.children ?? "").replace(/\n$/, ""),
    };
}

function MdTable({ children, ...props }: React.ComponentProps<"table">) {
    const t = useDesignT();
    return (
        // 可横向滚动区域可获焦, 保证键盘用户能滚动宽表
        <section className="md-table overflow-x-auto" aria-label={props["aria-label"] || t("markdown.table")}>
            <table {...props}>{children}</table>
        </section>
    );
}

const BASE: Components = {
    a: ({ href, children }) => <WebLink href={href}>{children}</WebLink>,
    pre: ({ children }) => {
        const { lang, value } = codeOf(children);
        return <CodeBlock value={value} lang={lang} />;
    },
    table: ({ node: _node, ...props }) => <MdTable {...props} />,
};

export function MarkdownBody({
    text,
    source = "message",
    size,
    variant,
    components,
    remarkPlugins = [],
    rehypePlugins = [],
    className,
}: {
    text: string;
    source?: MarkdownSource;
    size?: MdSize;
    variant?: "user";
    components?: Components;
    remarkPlugins?: Options["remarkPlugins"];
    rehypePlugins?: Options["rehypePlugins"];
    className?: string;
}) {
    const urls = useContentUrls();
    const { meta, body } = splitFrontmatter(text);
    return (
        <div className={cn("md", className)} data-md-size={size} data-md-variant={variant}>
            {meta !== null && <Frontmatter meta={meta} className="my-2" />}
            <ReactMarkdown
                remarkPlugins={[...remarkPluginsFor(source), ...(remarkPlugins ?? [])]}
                rehypePlugins={[...rehypePluginsFor(source, urls), ...(rehypePlugins ?? [])]}
                urlTransform={urls}
                components={{ ...BASE, ...components }}
            >
                {body}
            </ReactMarkdown>
        </div>
    );
}

export function Markdown({ value, className }: { value: string; className?: string }) {
    const t = useDesignT();
    const components = React.useMemo<Components>(
        () => ({
            img: ({ node: _node, src, alt, ...rest }) =>
                src ? (
                    <img {...rest} src={src} alt={alt ?? ""} />
                ) : (
                    <span className="text-muted-foreground">
                        {t("markdown.image", { alt: alt || t("markdown.untitled") })}
                    </span>
                ),
        }),
        [t],
    );
    return <MarkdownBody text={value} source="document" size="sm" className={className} components={components} />;
}
