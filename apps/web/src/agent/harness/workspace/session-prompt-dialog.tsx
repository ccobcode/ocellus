import {
    AlertCircle,
    BarChart3,
    CheckCircle2,
    ChevronDown,
    ChevronRight,
    Cpu,
    Eye,
    FileCode2,
    Info,
    Layers,
    PencilLine,
    ScrollText,
    Search,
    Sparkles,
    Star,
    Wrench,
} from "lucide-react";
import * as React from "react";
import { CategoryTag, StatusBadge } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { CopyButton } from "@ocellus/design";
import { EmptyRow, EmptyState, ListEmpty } from "@ocellus/design";
import { HighlightedPre } from "@/components/highlighted";
import { ListLineFacts } from "@ocellus/design";
import { Segmented, type SegmentedOption, Tabs, TabsContent, TabsList, TabsTrigger } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { useSessionContext, useSessionMeta } from "@/agent/lib/client";
import { BASE_ROLE, formatTokens, roleLabel, sessionLabel, sessionName, sessionStatus } from "@/agent/lib/meta";
import type { AgentSession, SessionContext } from "@/agent/lib/types";
import { cn } from "@ocellus/design";
import { ChatMarkdown } from "./chat-markdown";
import { useT } from "@/i18n";

interface SessionMetaDialogProps {
    session: AgentSession | null;
    open: boolean;
    onClose: () => void;
}

export function SessionMetaDialog({ session, open, onClose }: SessionMetaDialogProps) {
    const t = useT();
    const [tab, setTab] = React.useState<"prompt" | "tools" | "context" | "stats" | "runtime">("prompt");
    const [promptMode, setPromptMode] = React.useState<"markdown" | "raw">("markdown");
    const [toolQuery, setToolQuery] = React.useState("");
    const [expandedTool, setExpandedTool] = React.useState<string | null>(null);

    React.useEffect(() => {
        if (open) {
            setTab("prompt");
        }
    }, [open]);

    const metaApi = useSessionMeta(open && session ? session.id : 0);
    const contextApi = useSessionContext(open && session && tab === "context" ? session.id : 0);

    const meta = metaApi.data;
    const promptText = meta?.system_prompt || "";
    const isLoading = open && metaApi.loading && !meta;

    if (!session) return null;

    const approxTokens = Math.round(promptText.length / 3.5);

    const tools = meta?.tools ?? [];
    const byTool = meta?.tool_calls ?? [];
    const totalCalls = byTool.reduce((n, s) => n + s.calls, 0);
    const okCalls = byTool.reduce((n, s) => n + s.ok, 0);
    const usage = meta?.usage;
    const runtime = meta?.runtime;
    const state = { ...session, status: runtime?.status ?? session.status };

    const filteredTools = tools.filter(
        (t) =>
            !toolQuery.trim() ||
            t.name.toLowerCase().includes(toolQuery.toLowerCase().trim()) ||
            (t.description || "").toLowerCase().includes(toolQuery.toLowerCase().trim()),
    );

    const maxToolCount = Math.max(...byTool.map((s) => s.calls), 1);
    const successRate = totalCalls > 0 ? Math.round((okCalls / totalCalls) * 100) : 100;
    const tabs: { value: typeof tab; label: string; icon: typeof ScrollText; count?: number }[] = [
        { value: "prompt", label: t("meta.prompt"), icon: ScrollText },
        { value: "tools", label: t("meta.toolsTab"), icon: Wrench, count: tools.length },
        { value: "context", label: t("meta.contextTab"), icon: Layers },
        { value: "stats", label: t("meta.statsTab"), icon: BarChart3, count: totalCalls },
        { value: "runtime", label: t("meta.runtimeTab"), icon: Cpu },
    ];
    const promptModes: SegmentedOption<typeof promptMode>[] = [
        { value: "markdown", label: "Markdown", icon: Eye },
        { value: "raw", label: "Raw", icon: FileCode2 },
    ];

    return (
        <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
            <DialogContent size="lg" tall>
                <Tabs
                    value={tab}
                    onValueChange={(next) => setTab(next as typeof tab)}
                    className="flex min-h-0 flex-1 flex-col"
                >
                    <DialogHeader>
                        {/* 行高按提示词标签页的工具条 (min-h-8) 定死, 切换标签页时标签行不跳 */}
                        <div className="flex min-h-8 flex-wrap items-center justify-between gap-2 pr-6">
                            <div className="flex min-w-0 items-center gap-2">
                                <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-brand/10 text-brand">
                                    <Info className="size-4" />
                                </span>
                                <DialogTitle className="truncate text-sm" title={sessionName(t, session)}>
                                    {sessionName(t, session)}
                                </DialogTitle>
                            </div>

                            {tab === "prompt" && promptText ? (
                                <div className="flex items-center gap-2">
                                    <span className="flex gap-2 tabular-nums text-2xs text-muted-foreground">
                                        <span>{t("meta.promptTokens", { tokens: formatTokens(approxTokens) })}</span>
                                        <span>{t("meta.promptChars", { chars: promptText.length })}</span>
                                    </span>
                                    <CopyButton value={promptText} label={t("meta.copyPrompt")} />
                                    <Segmented
                                        value={promptMode}
                                        options={promptModes}
                                        onChange={setPromptMode}
                                        ariaLabel={t("meta.prompt")}
                                    />
                                </div>
                            ) : null}
                        </div>

                        <TabsList ariaLabel={t("meta.heading")} className="mt-3 -mb-3">
                            {tabs.map(({ value, label, icon: Icon, count }) => (
                                <TabsTrigger key={value} value={value} count={count}>
                                    <Icon className="size-3.5 shrink-0" />
                                    {label}
                                </TabsTrigger>
                            ))}
                        </TabsList>
                    </DialogHeader>

                    <DialogBody className="min-h-0 flex-1 overflow-y-auto p-4 scroll-y">
                        <TabsContent value={tab}>
                            {metaApi.error ? (
                                <p className="py-12 text-center text-xs text-danger">
                                    {t("meta.loadFailed", { error: String(metaApi.error) })}
                                </p>
                            ) : isLoading ? (
                                <div className="flex h-64 flex-col items-center justify-center gap-2 text-xs text-muted-foreground">
                                    <Sparkles className="size-5 animate-pulse text-brand" />
                                    <span>{t("meta.loading")}</span>
                                </div>
                            ) : tab === "prompt" ? (
                                !promptText ? (
                                    <EmptyState size="sm" icon={ScrollText} title={t("meta.noPrompt")} />
                                ) : promptMode === "markdown" ? (
                                    /* 保留系统提示词段落内的单个换行 */
                                    <div className="prose prose-sm dark:prose-invert max-w-none text-xs leading-relaxed select-text [&_p]:whitespace-pre-wrap">
                                        <ChatMarkdown text={promptText} />
                                    </div>
                                ) : (
                                    <pre className="overflow-x-auto rounded-xl border border-border-subtle bg-fill-subtle p-4 font-mono text-xs leading-relaxed text-foreground select-text whitespace-pre-wrap break-words">
                                        {promptText}
                                    </pre>
                                )
                            ) : tab === "tools" ? (
                                <div className="flex flex-col gap-3">
                                    <div className="relative">
                                        <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                                        <Input
                                            placeholder={t("meta.searchTools")}
                                            value={toolQuery}
                                            onChange={(e) => setToolQuery(e.target.value)}
                                            className="h-8 pl-8 text-xs"
                                        />
                                    </div>

                                    {tools.length === 0 ? (
                                        <EmptyState size="sm" icon={Wrench} title={t("meta.noTools")} />
                                    ) : filteredTools.length === 0 ? (
                                        <ListEmpty kind="filtered" size="sm" onClear={() => setToolQuery("")} />
                                    ) : (
                                        <div className="flex flex-col gap-2.5">
                                            {filteredTools.map((tool) => {
                                                const isExpanded = expandedTool === tool.name;
                                                return (
                                                    <div
                                                        key={tool.name}
                                                        className="flex flex-col rounded-xl border border-border-subtle bg-fill-subtle p-3 transition-colors hover:bg-fill-subtle"
                                                    >
                                                        <div className="flex items-center justify-between gap-2">
                                                            <div className="flex items-baseline gap-2">
                                                                <span className="font-mono text-xs font-medium text-foreground select-text">
                                                                    {tool.name}
                                                                </span>
                                                                <CategoryTag icon={tool.read_only ? Eye : PencilLine}>
                                                                    {tool.read_only
                                                                        ? t("meta.readOnly")
                                                                        : t("meta.writable")}
                                                                </CategoryTag>
                                                            </div>

                                                            <button
                                                                type="button"
                                                                aria-expanded={isExpanded}
                                                                onClick={() =>
                                                                    setExpandedTool(isExpanded ? null : tool.name)
                                                                }
                                                                className="flex items-center gap-1 font-mono text-2xs text-muted-foreground hover:text-foreground"
                                                            >
                                                                <span>Schema</span>
                                                                {isExpanded ? (
                                                                    <ChevronDown className="size-3" />
                                                                ) : (
                                                                    <ChevronRight className="size-3" />
                                                                )}
                                                            </button>
                                                        </div>

                                                        <p className="mt-1 text-xs leading-relaxed text-muted-foreground select-text">
                                                            {tool.description || t("meta.noDescription")}
                                                        </p>

                                                        {isExpanded && tool.schema != null ? (
                                                            <HighlightedPre
                                                                value={JSON.stringify(tool.schema, null, 2)}
                                                                lang="json"
                                                                className="mt-2 overflow-x-auto rounded-lg border border-border-subtle bg-background/80 p-2.5 font-mono text-code text-foreground select-text"
                                                            />
                                                        ) : null}
                                                    </div>
                                                );
                                            })}
                                        </div>
                                    )}
                                </div>
                            ) : tab === "context" ? (
                                contextApi.error ? (
                                    <p className="py-12 text-center text-xs text-danger">
                                        {t("meta.loadFailed", { error: String(contextApi.error) })}
                                    </p>
                                ) : (
                                    <ContextSources context={contextApi.data} />
                                )
                            ) : tab === "stats" ? (
                                <div className="flex flex-col gap-4">
                                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-xs text-muted-foreground">
                                                {t("meta.totalCalls")}
                                            </span>
                                            <span className="tabular-nums text-lg font-medium text-foreground">
                                                {totalCalls}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-xs text-muted-foreground flex items-center gap-1">
                                                <CheckCircle2 className="size-3 text-success" /> {t("meta.succeeded")}
                                            </span>
                                            <span className="tabular-nums text-lg font-medium text-success">
                                                {okCalls}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-xs text-muted-foreground flex items-center gap-1">
                                                <AlertCircle className="size-3 text-danger" /> {t("meta.failed")}
                                            </span>
                                            <span className="tabular-nums text-lg font-medium text-danger">
                                                {totalCalls - okCalls}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-xs text-muted-foreground">
                                                {t("meta.successRate")}
                                            </span>
                                            <span className="tabular-nums text-lg font-medium text-foreground">
                                                {successRate}%
                                            </span>
                                        </div>
                                    </div>

                                    <div className="flex flex-col gap-2 rounded-xl border border-border-subtle bg-fill-subtle p-3.5">
                                        <span className="text-xs font-medium text-foreground">
                                            {t("meta.byTool", { count: byTool.length })}
                                        </span>

                                        {byTool.length === 0 ? (
                                            <EmptyRow icon={Wrench}>
                                                {t("list.never", { noun: t("meta.callNouns") })}
                                            </EmptyRow>
                                        ) : (
                                            <div className="flex flex-col gap-2.5 pt-1">
                                                {byTool.map((s) => {
                                                    const pct = Math.round((s.calls / maxToolCount) * 100);
                                                    const failed = s.calls - s.ok;
                                                    return (
                                                        <div key={s.name} className="flex flex-col gap-1">
                                                            <div className="flex items-center justify-between gap-2 text-xs font-mono">
                                                                <span className="font-medium text-foreground">
                                                                    {s.name}
                                                                </span>
                                                                <ListLineFacts
                                                                    inline
                                                                    className="shrink-0 font-sans"
                                                                    facts={[
                                                                        failed > 0
                                                                            ? {
                                                                                  text: t("meta.errors", {
                                                                                      count: failed,
                                                                                  }),
                                                                                  className: "text-danger",
                                                                              }
                                                                            : "",
                                                                        t("meta.calls", { count: s.calls }),
                                                                    ]}
                                                                />
                                                            </div>
                                                            <div className="h-2 w-full overflow-hidden rounded-full bg-fill">
                                                                <div
                                                                    className={cn(
                                                                        "h-full rounded-full transition-all duration-500",
                                                                        failed > 0 ? "bg-warning-solid" : "bg-brand/80",
                                                                    )}
                                                                    style={{ width: `${pct}%` }}
                                                                />
                                                            </div>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        )}
                                    </div>
                                </div>
                            ) : (
                                <div className="flex flex-col gap-3.5 text-xs">
                                    <div className="grid gap-3 sm:grid-cols-2">
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-muted-foreground">{t("meta.model")}</span>
                                            <span className="font-mono text-sm font-medium text-foreground">
                                                {usage?.model || EMPTY_TEXT}
                                                {runtime?.follows_default ? (
                                                    <CategoryTag icon={Star} className="ml-1.5 font-sans">
                                                        {t("meta.defaultModel")}
                                                    </CategoryTag>
                                                ) : null}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-muted-foreground">{t("meta.context")}</span>
                                            <span className="font-mono text-sm font-medium text-foreground">
                                                {usage?.context_tokens
                                                    ? `${formatTokens(usage.context_tokens)} tokens`
                                                    : EMPTY_TEXT}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-muted-foreground">{t("meta.input")}</span>
                                            <span className="font-mono text-sm font-medium text-foreground">
                                                {usage?.input_tokens ? formatTokens(usage.input_tokens) : EMPTY_TEXT}
                                            </span>
                                        </div>
                                        <div className="flex flex-col gap-1 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                            <span className="text-muted-foreground">{t("meta.output")}</span>
                                            <span className="font-mono text-sm font-medium text-foreground">
                                                {usage?.output_tokens ? formatTokens(usage.output_tokens) : EMPTY_TEXT}
                                            </span>
                                        </div>
                                    </div>

                                    <div className="flex flex-col gap-1.5 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                        <span className="font-medium text-muted-foreground">{t("meta.identity")}</span>
                                        <div className="flex min-w-0 items-center gap-2 pt-1 tabular-nums">
                                            <StatusBadge
                                                status={sessionStatus(state)}
                                                label={t("meta.status", { status: sessionLabel(t, state) })}
                                            />
                                            <ListLineFacts
                                                facts={[
                                                    t("meta.sessionId", { id: session.id }),
                                                    session.role === BASE_ROLE ? "Agent" : roleLabel(session.role),
                                                    usage?.requests
                                                        ? t("meta.requests", { count: usage.requests })
                                                        : "",
                                                ]}
                                            />
                                        </div>
                                    </div>

                                    <div className="flex flex-col gap-1.5 rounded-xl border border-border-subtle bg-fill-subtle p-3">
                                        <span className="font-medium text-muted-foreground">
                                            {t("meta.environment")}
                                        </span>
                                        <span className="break-all pt-1 font-mono text-xs text-foreground select-text">
                                            {runtime?.workdir || EMPTY_TEXT}
                                        </span>
                                        <p className="text-xs leading-relaxed text-muted-foreground select-text">
                                            {runtime?.environment || EMPTY_TEXT}
                                        </p>
                                    </div>
                                </div>
                            )}
                        </TabsContent>
                    </DialogBody>
                </Tabs>

                <DialogFooter>
                    <Button type="button" variant="outline" onClick={onClose}>
                        {t("common.close")}
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}

/** 按来源展示上下文账本状态与上次压缩后的片段记录. */
function ContextSources({ context }: { context: SessionContext | null }) {
    const t = useT();
    const [expanded, setExpanded] = React.useState<string | null>(null);
    if (!context) {
        return (
            <div className="flex h-64 flex-col items-center justify-center gap-2 text-xs text-muted-foreground">
                <Sparkles className="size-5 animate-pulse text-brand" />
                <span>{t("meta.loading")}</span>
            </div>
        );
    }
    if (context.sources.length === 0) return <EmptyState size="sm" icon={Layers} title={t("meta.noContext")} />;
    return (
        <div className="flex flex-col gap-2.5">
            {context.sources.map((src) => {
                const isExpanded = expanded === src.source;
                const lastOp = src.fragments.findLast((f) => f.op)?.op;
                return (
                    <div
                        key={src.source}
                        className="flex flex-col rounded-xl border border-border-subtle bg-fill-subtle p-3"
                    >
                        <button
                            type="button"
                            aria-expanded={isExpanded}
                            onClick={() => setExpanded(isExpanded ? null : src.source)}
                            className="flex items-center justify-between gap-2 text-left"
                        >
                            <span className="flex min-w-0 items-baseline gap-2">
                                <span className="truncate font-mono text-xs font-medium text-foreground">
                                    {src.source}
                                </span>
                                {lastOp ? (
                                    <span className="shrink-0 font-mono text-2xs text-subtle-foreground">{lastOp}</span>
                                ) : null}
                            </span>
                            <span className="flex shrink-0 items-center gap-1 text-2xs text-muted-foreground">
                                {t("meta.fragments", { count: src.fragments.length })}
                                {isExpanded ? <ChevronDown className="size-3" /> : <ChevronRight className="size-3" />}
                            </span>
                        </button>
                        {isExpanded ? (
                            <div className="mt-2 flex flex-col gap-2.5">
                                {src.state !== undefined ? (
                                    <div className="flex flex-col gap-1">
                                        <span className="text-2xs text-muted-foreground">{t("meta.ledgerState")}</span>
                                        <HighlightedPre
                                            value={JSON.stringify(src.state, null, 2)}
                                            lang="json"
                                            className="overflow-x-auto rounded-lg border border-border-subtle bg-background/80 p-2.5 font-mono text-code text-foreground select-text"
                                        />
                                    </div>
                                ) : null}
                                {src.fragments.map((f, i) => (
                                    <div
                                        // biome-ignore lint/suspicious/noArrayIndexKey: 同一来源的第几笔, 次序即身份
                                        key={i}
                                        className="flex flex-col gap-1 border-t border-border-subtle pt-2"
                                    >
                                        <span className="flex flex-wrap items-center gap-2 font-mono text-2xs text-muted-foreground">
                                            <span className="tabular-nums">#{f.seq}</span>
                                            {f.op ? <span>{f.op}</span> : null}
                                            {f.type === "ledger" ? (
                                                <span>{t("meta.ledgerOnly")}</span>
                                            ) : f.type === "tool_result" ? (
                                                <span>{t("meta.onToolResult")}</span>
                                            ) : null}
                                            {f.withheld ? (
                                                <StatusBadge
                                                    size="sm"
                                                    status="stop"
                                                    label={t("meta.withheld")}
                                                    className="font-sans"
                                                />
                                            ) : null}
                                        </span>
                                        {f.texts.map((text, j) => (
                                            <HighlightedPre
                                                // biome-ignore lint/suspicious/noArrayIndexKey: 一笔里的第几段, 次序即身份
                                                key={j}
                                                value={text}
                                                lang="xml"
                                                className="overflow-x-auto rounded-lg border border-border-subtle bg-background/80 p-2.5 font-mono text-code whitespace-pre-wrap break-words text-foreground select-text"
                                            />
                                        ))}
                                    </div>
                                ))}
                            </div>
                        ) : null}
                    </div>
                );
            })}
        </div>
    );
}
