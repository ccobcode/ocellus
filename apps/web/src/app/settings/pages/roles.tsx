import { BarChart3, BookOpen, BrainCircuit, ScrollText, Wrench } from "lucide-react";
import { Link, useSearchParams } from "@/navigation";

import * as React from "react";
import { Fold, itemHover, pane, paneHead, paneList } from "@ocellus/design";
import { EmptyRow, EmptyState, ListEmpty } from "@ocellus/design";
import { Markdown } from "@ocellus/design";
import { FilterBar } from "@ocellus/design";
import { LedgerLayout } from "@ocellus/design";
import { PaneSkeleton } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { EnabledBadge, SourceTag } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { TablePagination } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { useRoles, useSkills } from "@/agent/lib/client";
import type { AgentRole, AgentSkill } from "@/agent/lib/types";
import { useLocalList } from "@ocellus/design";
import { useDeveloper } from "@/window/lib/user";
import { cn } from "@ocellus/design";
import { PaneFacts } from "../pane-facts";

type Filter = "all" | "builtin" | "plugin";

const pluginOf = (name: string) => (name.includes(":") ? name.slice(0, name.indexOf(":")) : "");

function formatLimit(t: T, ms: number): string {
    if (ms >= 3_600_000 && ms % 3_600_000 === 0) return t("settings.roles.hours", { count: ms / 3_600_000 });
    if (ms >= 60_000 && ms % 60_000 === 0) return t("settings.roles.minutes", { count: ms / 60_000 });
    return t("settings.roles.seconds", { count: Math.round(ms / 1000) });
}

export default function RolesPage() {
    const t = useT();
    const roles = useRoles();
    const skills = useSkills();
    const developer = useDeveloper();
    const [filter, setFilter] = React.useState<Filter>("all");
    const [query, setQuery] = React.useState("");
    const [selected, setSelected] = React.useState<string | null>(useSearchParams().get("name"));
    const list = roles.data ?? [];
    const plugins = list.filter((r) => pluginOf(r.name));
    const q = query.trim().toLowerCase();
    const shown = list.filter(
        (r) =>
            (filter === "all" || (filter === "plugin") === Boolean(pluginOf(r.name))) &&
            (!q || r.name.toLowerCase().includes(q) || r.description.toLowerCase().includes(q)),
    );
    const current = list.find((r) => r.name === selected) ?? shown[0] ?? null;
    const paged = useLocalList(shown, `${filter}:${q}`);
    const { pageSize, setPage } = paged;
    // 深链 (?name=) 选中项跨页时对齐页码
    // biome-ignore lint/correctness/useExhaustiveDependencies: 只在选中项或数据变化时对齐
    React.useEffect(() => {
        const i = shown.findIndex((r) => r.name === selected);
        if (i >= 0) setPage(Math.floor(i / pageSize) + 1);
    }, [selected, roles.data]);

    return (
        <LedgerLayout
            title="Role"
            search={
                <FilterBar
                    placeholder={t("settings.roles.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                />
            }
            refresh={roles}
            tabs={
                <Segmented
                    value={filter}
                    onChange={setFilter}
                    ariaLabel={t("settings.roles.source")}
                    options={[
                        { value: "all", label: t("settings.roles.all"), count: list.length || undefined },
                        {
                            value: "builtin",
                            label: t("settings.roles.builtin"),
                            count: list.length - plugins.length || undefined,
                        },
                        { value: "plugin", label: t("settings.roles.plugin"), count: plugins.length || undefined },
                    ]}
                />
            }
        >
            {roles.error && list.length === 0 ? (
                <ListEmpty kind="error" message={roles.error} onRetry={roles.reload} />
            ) : roles.loading && list.length === 0 ? (
                <PaneSkeleton />
            ) : (
                <div className="flex min-h-0 flex-1 @max-3xl:flex-col">
                    <section
                        aria-label={t("settings.roles.listLabel")}
                        className={developer ? paneList : cn(pane, "min-w-0 flex-1")}
                    >
                        <div className={paneHead}>
                            <span>Role</span>
                        </div>
                        {shown.length === 0 ? (
                            list.length ? (
                                <ListEmpty
                                    kind="filtered"
                                    size="sm"
                                    onClear={() => {
                                        setQuery("");
                                        setFilter("all");
                                    }}
                                />
                            ) : (
                                <ListEmpty
                                    kind="never"
                                    size="sm"
                                    icon={BrainCircuit}
                                    noun={t("settings.roles.nouns")}
                                />
                            )
                        ) : (
                            <>
                                <ul className="min-h-0 flex-1 overflow-y-auto">
                                    {paged.items.map((r) => (
                                        <RoleItem
                                            key={r.name}
                                            role={r}
                                            selected={developer && r.name === current?.name}
                                            onSelect={developer ? () => setSelected(r.name) : undefined}
                                        />
                                    ))}
                                </ul>
                                <TablePagination
                                    compact
                                    page={paged.page}
                                    pageSize={paged.pageSize}
                                    total={paged.total}
                                    onPageChange={paged.setPage}
                                    className="h-10 px-3"
                                />
                            </>
                        )}
                    </section>
                    {developer ? (
                        <section aria-label={t("settings.roles.detailLabel")} className={cn(pane, "min-w-0 flex-1")}>
                            {current ? (
                                <RoleDetail key={current.name} role={current} skills={skills.data ?? []} />
                            ) : (
                                <EmptyState
                                    size="sm"
                                    icon={BrainCircuit}
                                    title={t("settings.roles.detailLabel")}
                                    hint={t("settings.roles.pick")}
                                />
                            )}
                        </section>
                    ) : null}
                </div>
            )}
        </LedgerLayout>
    );
}

function RoleItem({ role: r, selected, onSelect }: { role: AgentRole; selected: boolean; onSelect?: () => void }) {
    const body = (
        <>
            <span className="flex min-w-0 items-center gap-2">
                <span className="min-w-0 truncate font-mono text-xs font-medium text-foreground">{r.name}</span>
                <RoleSource name={r.name} className="ml-auto" />
            </span>
            <span className="truncate text-xs text-muted-foreground">{r.description || "—"}</span>
        </>
    );
    if (!onSelect) {
        return <li className="flex flex-col gap-0.5 border-b border-border px-3 py-2.5">{body}</li>;
    }
    return (
        <li>
            <button
                type="button"
                aria-current={selected ? "true" : undefined}
                onClick={onSelect}
                className={cn(
                    "flex w-full flex-col gap-0.5 border-b border-border px-3 py-2.5 text-left outline-none transition-colors focus-ring focus-visible:ring-inset",
                    selected ? "bg-fill-strong" : itemHover,
                )}
            >
                {body}
            </button>
        </li>
    );
}

function RoleSource({ name, className }: { name: string; className?: string }) {
    const plugin = pluginOf(name);
    return <SourceTag source={plugin ? "plugin" : "builtin"} name={plugin} className={className} />;
}

function Heading({ children }: { children: React.ReactNode }) {
    return <h4 className="mb-2 text-xs font-medium text-subtle-foreground">{children}</h4>;
}

function RoleDetail({ role: r, skills }: { role: AgentRole; skills: AgentSkill[] }) {
    const t = useT();
    const visible = r.skills.map((name) => skills.find((s) => s.name === name) ?? { name, description: "" });
    const prompt = r.prompt.trim();
    return (
        <>
            <div className="flex shrink-0 flex-col gap-3 border-b border-border px-4 py-3">
                <div className="flex min-w-0 items-center gap-2">
                    <h3 className="min-w-0 truncate font-mono text-sm font-medium select-text">{r.name}</h3>
                    <div className="ml-auto flex items-center gap-1">
                        <Button size="xs" variant="ghost" asChild title={t("settings.roles.statsTitle")}>
                            <Link href={`/usage?view=tools&role=${encodeURIComponent(r.name)}`}>
                                <BarChart3 className="size-3.5" />
                                {t("settings.roles.stats")}
                            </Link>
                        </Button>
                    </div>
                </div>
                <PaneFacts
                    facts={[
                        { label: t("settings.roles.source"), value: <RoleSource name={r.name} /> },
                        {
                            label: t("settings.roles.turns"),
                            value: r.max_turns === -1 ? t("settings.roles.unlimited") : r.max_turns,
                        },
                        { label: t("settings.roles.roundLimit"), value: formatLimit(t, r.round_timeout_ms) },
                        { label: t("settings.roles.model"), value: r.model || t("settings.roles.modelDefault") },
                        r.thinking && {
                            label: t("settings.roles.thinking"),
                            value: (
                                <EnabledBadge
                                    size="sm"
                                    on={r.thinking === "enabled"}
                                    labels={[t("settings.roles.on"), t("settings.roles.off")]}
                                />
                            ),
                        },
                        r.effort && { label: t("settings.roles.effort"), value: r.effort },
                    ]}
                />
                {r.description ? <p className="text-xs text-muted-foreground select-text">{r.description}</p> : null}
            </div>

            <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pt-3 pb-6">
                <section>
                    <Heading>{t("settings.roles.prompt")}</Heading>
                    {prompt ? (
                        <Fold lines={prompt.split("\n").length} fade="from-card">
                            <div className="text-sm">
                                <Markdown value={prompt} />
                            </div>
                        </Fold>
                    ) : (
                        <EmptyRow icon={ScrollText}>{t("settings.roles.noPrompt")}</EmptyRow>
                    )}
                </section>

                <section>
                    <Heading>{t("settings.roles.tools", { count: r.tools.length })}</Heading>
                    {r.tools.length === 0 ? (
                        <EmptyRow icon={Wrench}>{t("settings.roles.noTools")}</EmptyRow>
                    ) : (
                        <div className="flex flex-wrap gap-1.5 select-text">
                            {r.tools.map((tool) => (
                                <code key={tool} className="rounded-xs bg-muted px-1.5 py-0.5 font-mono text-xs">
                                    {tool}
                                </code>
                            ))}
                        </div>
                    )}
                </section>

                <section>
                    <Heading>Skill {visible.length}</Heading>
                    {visible.length === 0 ? (
                        <EmptyRow icon={BookOpen}>{t("settings.roles.noSkills")}</EmptyRow>
                    ) : (
                        <ul className="-mx-1.5 flex flex-col">
                            {visible.map((s) => (
                                <li key={s.name}>
                                    <Link
                                        href={`/settings/skills?name=${encodeURIComponent(s.name)}`}
                                        className="focus-ring flex min-w-0 items-baseline gap-2 rounded-md px-1.5 py-1 transition-colors hover:bg-fill active:bg-fill-strong"
                                    >
                                        <code className="max-w-full shrink-0 truncate font-mono text-xs">{s.name}</code>
                                        <span className="min-w-0 truncate text-xs text-subtle-foreground">
                                            {s.description}
                                        </span>
                                    </Link>
                                </li>
                            ))}
                        </ul>
                    )}
                </section>
            </div>
        </>
    );
}
