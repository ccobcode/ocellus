import { ansiTokens, CodeBlock, codeOf, MarkdownBody, type MdSize, WebLink } from "@ocellus/design";
import { type ComponentProps, Fragment, memo, type ReactNode, useCallback, useMemo } from "react";
import { useCommandNames } from "@/agent/lib/command-names";
import { isPluginKind, renderMentionKinds } from "@/agent/lib/mentions";
import { usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { mentionParts, remarkMentions } from "@/agent/lib/remark-mentions";
import { useT } from "@/i18n";
import { FeedWorkspace } from "./attachments";
import { EVENTS_LANG, EventList, parseEvents } from "./event-list";
import { CommandTag, FileTag, SessionTag, WorkspaceTag } from "./mention-tags";
import { PluginMentionTag } from "./plugin-mention-tag";
import { RefWord, useRefMatchers } from "./ref-text";

type MarkdownProps = ComponentProps<typeof MarkdownBody>;
type Components = NonNullable<MarkdownProps["components"]>;

function ImageLink({ src, alt }: { src?: unknown; alt?: string }) {
    const t = useT();
    return <WebLink href={typeof src === "string" && src ? src : undefined}>{alt || t("chat.image")}</WebLink>;
}

/** 将 remarkMentions 产出的 data-* 属性映射为引用或指令标签. */
function mentionTag(attrs: Record<string, unknown>): ReactNode | null {
    const file = attrs["data-file"];
    if (typeof file === "string") return <FileTag path={file} />;
    const session = attrs["data-session"];
    if (typeof session === "string") return <SessionTag id={Number(session)} />;
    const workspace = attrs["data-workspace"];
    if (typeof workspace === "string") return <WorkspaceTag id={Number(workspace)} />;
    const refKind = attrs["data-ref-kind"];
    const refKey = attrs["data-ref-key"];
    if (typeof refKind === "string" && typeof refKey === "string" && isPluginKind(refKind)) {
        const raw = attrs["data-ref-raw"];
        return <RefWord kind={refKind} word={refKey} fallback={typeof raw === "string" ? raw : refKey} />;
    }
    const entryKind = attrs["data-entry-kind"];
    const entryKey = attrs["data-entry-key"];
    if (typeof entryKind === "string" && typeof entryKey === "string" && isPluginKind(entryKind)) {
        return <PluginMentionTag kind={entryKind} entryKey={entryKey} />;
    }
    const name = attrs["data-command"];
    return typeof name === "string" ? <CommandTag name={name} /> : null;
}

const NO_COMMANDS: ReadonlySet<string> = new Set();
const dataAttrs = (properties: unknown) =>
    Object.fromEntries(
        Object.entries((properties ?? {}) as Record<string, unknown>).map(([key, value]) => [
            key.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`),
            value,
        ]),
    );

function useEventText() {
    const kinds = usePluginMentionKinds();
    const aliases = useMemo(() => renderMentionKinds(kinds.map((kind) => kind.kind)), [kinds]);
    const refs = useRefMatchers();
    return useCallback(
        (raw: string) =>
            ansiTokens(raw).map(({ content, style }, at) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 同一段文字拆出来的片段, 次序即身份
                <span key={at} style={style}>
                    {mentionParts(content, { commands: NO_COMMANDS, aliases, refs }).map((part, i) =>
                        part.type === "text" ? (
                            part.value
                        ) : (
                            // biome-ignore lint/suspicious/noArrayIndexKey: 同一段文字拆出来的片段, 次序即身份
                            <Fragment key={i}>
                                {mentionTag(dataAttrs(part.data?.hProperties)) ?? part.children?.[0]?.value}
                            </Fragment>
                        ),
                    )}
                </span>
            )),
        [aliases, refs],
    );
}

const renderEventMarkdown = (body: string) => <ChatMarkdown text={body} size="xs" commands={false} />;

function EventsBlock({ value, bare = false }: { value: string; bare?: boolean }) {
    const lines = useMemo(() => parseEvents(value), [value]);
    const text = useEventText();
    if (!lines) return <CodeBlock value={value} lang={EVENTS_LANG} bare={bare} />;
    return <EventList lines={lines} text={text} markdown={renderEventMarkdown} />;
}

const components: Components = {
    // .not-md 隔离标签样式, 避免继承正文排版规则
    span: ({ node: _node, ...props }) => {
        const tag = mentionTag(props as Record<string, unknown>);
        return tag ? <span className="not-md">{tag}</span> : <span {...props} />;
    },
    img: ({ src, alt }) => <ImageLink src={src} alt={alt} />,
    pre: ({ children }) => {
        const { lang, value } = codeOf(children);
        if (lang === EVENTS_LANG) return <EventsBlock value={value} />;
        return <CodeBlock value={value} lang={lang} />;
    },
};

const userComponents: Components = {
    ...components,
    pre: ({ children }) => {
        const { lang, value } = codeOf(children);
        if (lang === EVENTS_LANG) return <EventsBlock value={value} bare />;
        return <CodeBlock value={value} lang={lang} bare />;
    },
};

interface HastNode {
    type: string;
    tagName?: string;
    value?: string;
    properties?: Record<string, unknown>;
    children?: HastNode[];
}

const CARET_CLASS = [
    "ml-0.5",
    "inline-block",
    "h-4",
    "w-[7px]",
    "translate-y-[3px]",
    "animate-pulse",
    "rounded-2xs",
    "bg-live",
];

/** 在最末非 pre 元素末尾注入流式输出光标. */
function rehypeCaret() {
    return (tree: HastNode) => {
        let node = tree;
        for (;;) {
            const kids = (node.children ?? []).filter((c) => !(c.type === "text" && !c.value?.trim()));
            const last = kids.at(-1);
            if (last?.type !== "element" || last.tagName === "pre") break;
            node = last;
        }
        node.children = [
            ...(node.children ?? []),
            {
                type: "element",
                tagName: "span",
                properties: { className: CARET_CLASS, ariaHidden: "true" },
                children: [],
            },
        ];
    };
}
const CARET = [rehypeCaret];

/** 聊天消息 Markdown: 渲染引用与 /指令标签, 支持流式光标与 events 结构化块. */
export const ChatMarkdown = memo(function ChatMarkdown({
    text,
    variant,
    caret = false,
    refWords = false,
    commands: withCommands = true,
    size,
}: {
    text: string;
    variant?: "user";
    caret?: boolean;
    refWords?: boolean;
    commands?: boolean;
    size?: MdSize;
}) {
    const commandNames = useCommandNames();
    const commands = withCommands ? commandNames : NO_COMMANDS;
    const kinds = usePluginMentionKinds();
    const aliases = useMemo(() => renderMentionKinds(kinds.map((kind) => kind.kind)), [kinds]);
    const refs = useRefMatchers();
    const mentions = useMemo<MarkdownProps["remarkPlugins"]>(
        () => [[remarkMentions, { commands, aliases, refs, words: refWords }]],
        [commands, aliases, refs, refWords],
    );
    return (
        <MarkdownBody
            text={text}
            source="message"
            size={size}
            variant={variant}
            components={variant === "user" ? userComponents : components}
            remarkPlugins={mentions}
            rehypePlugins={caret ? CARET : undefined}
        />
    );
});

/** 按指定 workspaceID 解析引用与裸词标签的正文 Markdown (供详情页与插件 SPI 复用). */
export function ArticleMarkdown({
    text,
    workspaceID,
    size = "base",
}: {
    text: string;
    workspaceID: number;
    size?: MdSize;
}) {
    return (
        <FeedWorkspace.Provider value={workspaceID}>
            <ChatMarkdown text={text} refWords size={size} />
        </FeedWorkspace.Provider>
    );
}
