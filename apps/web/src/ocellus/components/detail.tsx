import {
    BackButton,
    chromeSurface,
    cn,
    HeaderAction,
    ListEmpty,
    pageScroll,
    Tabs,
    TabsContent,
    TabsList,
    TabsTrigger,
} from "@ocellus/design";
import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { isNotFound } from "@/lib/use-fetch";
import { useT } from "@/i18n";
import { Link } from "@/navigation";
import { backPillLabel, MobileNavButton, OwnTab, RetitleTab } from "@/ocellus/components/page-header";

/** 详情分块定义; count 为 0 时省略. */
export interface DetailSection {
    key: string;
    label: string;
    count?: number;
    body: React.ReactNode;
}

const fitLists = "[&_[data-list-line]]:w-fit [&_[data-list-line]]:max-w-full";

export function DetailSections({ sections, label }: { sections: DetailSection[]; label: string }) {
    const shown = sections.filter((s) => s.count !== 0);
    const [key, setKey] = React.useState<string>();
    const current = shown.find((s) => s.key === key) ?? shown[0];
    if (!current) return null;
    return (
        <section data-detail-sections="" className="mt-6 min-w-0">
            <Tabs value={current.key} onValueChange={setKey}>
                <TabsList ariaLabel={label}>
                    {shown.map((s) => (
                        <TabsTrigger key={s.key} value={s.key} count={s.count}>
                            {s.label}
                        </TabsTrigger>
                    ))}
                </TabsList>
                {shown.map((s) => (
                    <TabsContent key={s.key} value={s.key} className={cn("mt-4 flex flex-col gap-3", fitLists)}>
                        {s.body}
                    </TabsContent>
                ))}
            </Tabs>
        </section>
    );
}

export function Fact({ label, title, children }: { label: string; title?: string; children: React.ReactNode }) {
    return (
        <div className="flex min-w-0 items-baseline gap-1.5" title={title}>
            <dt className="shrink-0">{label}</dt>
            <dd className="min-w-0 truncate text-foreground tabular-nums">{children}</dd>
        </div>
    );
}

export function FactLink({ href, children }: { href: string; children: React.ReactNode }) {
    return (
        <Link
            href={href}
            className="focus-ring rounded-xs text-foreground underline decoration-border-strong underline-offset-3 hover:decoration-current"
        >
            {children}
        </Link>
    );
}

export function Prose({ text }: { text: string }) {
    return <p className="text-sm leading-relaxed whitespace-pre-wrap text-foreground select-text">{text}</p>;
}

export function DetailMark({ icon: Icon, quiet = false }: { icon: LucideIcon; quiet?: boolean }) {
    return (
        <span
            className={cn(
                "flex size-11 items-center justify-center rounded-md border border-border-strong bg-background",
                quiet ? "text-subtle-foreground" : "text-foreground",
            )}
        >
            <Icon className="size-5" strokeWidth={1.5} aria-hidden />
        </span>
    );
}

export function DetailHeader({
    back,
    backLabel,
    title,
    mark,
    actions,
}: {
    back: string;
    backLabel: string;
    title?: React.ReactNode;
    mark?: React.ReactNode;
    actions?: React.ReactNode;
}) {
    const t = useT();
    const ownTab = React.useContext(OwnTab);
    const retitle = React.useContext(RetitleTab);
    const text = typeof title === "string" ? title : "";
    React.useEffect(() => {
        if (text) retitle?.(text);
    }, [retitle, text]);
    return (
        <header
            data-page-header=""
            className="sticky top-0 z-10 flex shrink-0 flex-wrap items-center gap-x-4 gap-y-3 border-b border-border-subtle bg-background px-5 py-3.5"
        >
            {/* 独立标签无返回按钮, 宽屏隐藏该格使记号与正文左对齐 */}
            <div className={cn("flex shrink-0 items-center gap-2 empty:hidden", ownTab && "md:hidden")}>
                <MobileNavButton />
                {ownTab ? null : (
                    <BackButton fallback={back} label={backPillLabel(t, back, backLabel)} className={chromeSurface} />
                )}
            </div>
            <div className="flex min-w-0 flex-1 items-center gap-3.5 @max-[48rem]:order-last @max-[48rem]:basis-full">
                {mark ? <div className="flex shrink-0">{mark}</div> : null}
                <h1
                    title={typeof title === "string" ? title : undefined}
                    className="min-w-0 flex-1 truncate text-md font-medium text-foreground select-text"
                >
                    {title}
                </h1>
            </div>
            <div className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-2">{actions}</div>
        </header>
    );
}

export function DetailFacts({ children }: { children: React.ReactNode }) {
    return (
        <dl
            data-detail-facts=""
            className="flex flex-wrap gap-x-8 gap-y-3 text-xs text-muted-foreground [&>div]:max-w-full [&>div]:flex-col [&>div]:items-start [&>div]:gap-1"
        >
            {children}
        </dl>
    );
}

export function DetailPaper({ children }: { children: React.ReactNode }) {
    return (
        <article data-detail-paper="" className={cn("@container mt-6 flex min-w-0 flex-col gap-8 pb-12", fitLists)}>
            {children}
        </article>
    );
}

export function DetailUnavailable({
    failure,
    error,
    onRetry,
    noun,
    id,
    list,
}: {
    failure: Error | null;
    error: string | null;
    onRetry: () => void;
    noun: string;
    id: number;
    list: { href: string; label: string; icon: LucideIcon };
}) {
    return (
        <div className={cn(pageScroll, "@container")}>
            {isNotFound(failure) ? (
                <ListEmpty
                    kind="missing"
                    noun={noun}
                    id={`#${id}`}
                    action={
                        <HeaderAction icon={list.icon} primary href={list.href}>
                            {list.label}
                        </HeaderAction>
                    }
                />
            ) : (
                <ListEmpty kind="error" message={error ?? ""} onRetry={onRetry} />
            )}
        </div>
    );
}
