import { defaultFilter } from "cmdk";
import { Laptop, type LucideIcon, Moon, Search, Sun } from "lucide-react";
import * as React from "react";
import { Kbd, ListLineFacts, StatusGlyph, setThemePref, THEME_PICKER_SHOWN } from "@ocellus/design";
import { Command, CommandEmpty, CommandGroup, CommandItem, CommandList } from "@ocellus/design";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useDebounced } from "@/lib/use-debounced";
import { cn } from "@ocellus/design";
import { type ShortcutContext, type ShortcutId, useKeyLabel, useShortcut } from "@/keyboard";
import { openHref, pick } from "@/window/lib/quick-open";
import { useWorkspaceSearch, useWorkspaces } from "@/window/lib/workspace-list";
import { useRouter } from "@/navigation";
import { type NavItem, navText, settingsItem, settingsSections } from "@/window/sidebar/sidebar-items";
import { WorkspaceMark } from "@/window/workspace-mark";

const OPEN_EVENT = "ocellus:command-palette";

export function openCommandPalette() {
    window.dispatchEvent(new Event(OPEN_EVENT));
}

const DEBOUNCE = 180;
const WORKSPACE_LIMIT = 4;

export interface PaletteRow {
    value: string;
    workspaceID?: number;
    icon: LucideIcon | React.ReactElement;
    title: string;
    hint?: (string | undefined)[];
    mono?: boolean;
    snippet?: string;
    href?: string;
    run?: () => void;
    danger?: boolean;
    keywords?: string[];
}

/** 命令面板分组; order 决定排列顺序 (工作空间 10, 指令 500+, 会话 900). */
export interface PaletteGroup {
    heading: string;
    source?: string;
    rows: PaletteRow[];
    order: number;
}

export interface PaletteContext {
    mode: string;
    query: string;
    typed: boolean;
    workspaceID: number;
    origin: ShortcutContext | null;
    workspaces: Organization[];
    where: (workspaceID: number) => string;
}

/** 面板数据源; use 作为 React hook 调用 (面板打开期间来源列表固定). */
export interface PaletteSource {
    /** 生效模式列表 ("all" 为 ⌘K 主面板, 其余由 definePaletteMode 注册). */
    modes: readonly string[];
    use: (ctx: PaletteContext) => { groups: PaletteGroup[]; busy?: boolean };
}

export interface PaletteMode {
    shortcut: ShortcutId;
    placeholder: (t: T, keys: string) => string;
}

const sources = new Map<string, PaletteSource>();
const modes = new Map<string, PaletteMode>();

export function definePaletteSource(id: string, source: PaletteSource) {
    sources.set(id, source);
}

export function definePaletteMode(id: string, mode: PaletteMode) {
    modes.set(id, mode);
}

function ModeShortcut({
    id,
    mode,
    toggle,
}: {
    id: string;
    mode: PaletteMode;
    toggle: (id: string, origin: ShortcutContext) => void;
}) {
    useShortcut(mode.shortcut, (_event, context) => toggle(id, context));
    return null;
}

export interface PalettePage {
    id: string;
    title: string;
    url: string;
    icon: LucideIcon;
}

export function CommandPalette({
    open,
    onOpenChange,
    pages,
    workspaceID = 0,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    pages: PalettePage[];
    workspaceID?: number;
}) {
    const t = useT();
    const [state, setState] = React.useState<{ mode: string; origin: ShortcutContext | null }>({
        mode: "all",
        origin: null,
    });
    const toggle = (next: string, origin: ShortcutContext | null) => {
        if (open && state.mode === next) return onOpenChange(false);
        setState({ mode: next, origin });
        onOpenChange(true);
    };
    useShortcut("palette.toggle", () => toggle("all", null));
    React.useEffect(() => {
        const onOpen = () => {
            setState({ mode: "all", origin: null });
            onOpenChange(true);
        };
        window.addEventListener(OPEN_EVENT, onOpen);
        return () => window.removeEventListener(OPEN_EVENT, onOpen);
    }, [onOpenChange]);

    return (
        <>
            {[...modes].map(([id, mode]) => (
                <ModeShortcut key={id} id={id} mode={mode} toggle={toggle} />
            ))}
            <Dialog open={open} onOpenChange={onOpenChange}>
                <DialogContent
                    data-command-palette
                    showCloseButton={false}
                    className="top-[16vh] max-w-[min(680px,calc(100%-2rem))] translate-y-0 rounded-2xl data-[state=open]:slide-in-from-bottom-0"
                >
                    <DialogTitle className="sr-only">{t("palette.title")}</DialogTitle>
                    <DialogDescription className="sr-only">{t("palette.description")}</DialogDescription>
                    <PaletteBody
                        key={state.mode}
                        mode={state.mode}
                        origin={state.origin}
                        pages={pages}
                        workspaceID={state.origin ? state.origin.workspaceID : workspaceID}
                        close={() => onOpenChange(false)}
                    />
                </DialogContent>
            </Dialog>
        </>
    );
}

function useSource(source: PaletteSource, ctx: PaletteContext) {
    return source.use(ctx);
}

function PaletteBody({
    mode,
    origin,
    pages,
    workspaceID,
    close,
}: {
    mode: string;
    origin: ShortcutContext | null;
    pages: PalettePage[];
    workspaceID: number;
    close: () => void;
}) {
    const router = useRouter();
    const t = useT();
    const keys = useKeyLabel(modes.get(mode)?.shortcut ?? "palette.toggle", { all: true });
    const all = mode === "all";
    const [text, setText] = React.useState("");
    const query = useDebounced(text.trim(), DEBOUNCE);
    const [typed, setTyped] = React.useState(false);

    const list = useWorkspaces().data ?? [];
    const found = useWorkspaceSearch(all ? query : "");
    const names = new Map(list.map((w) => [w.id, w.name]));
    const ctx: PaletteContext = {
        mode,
        query,
        typed,
        workspaceID,
        origin,
        workspaces: list,
        where: (id) => (id === workspaceID ? "" : (names.get(id) ?? "")),
    };
    // 面板打开期间来源列表固定, 保证 hook 调用顺序稳定.
    const [active] = React.useState(() => [...sources.values()].filter((s) => s.modes.includes(mode)));
    // biome-ignore lint/correctness/useHookAtTopLevel: 来源的名单在这次打开期间不变 (见上), 每次渲染按同样的次序调同样的 hook
    const results = active.map((source) => useSource(source, ctx));
    const busy = (query !== "" || !all) && results.some((r) => r.busy);

    const workspaceRow = (w: Organization): PaletteRow => ({
        value: `workspace:${w.id}`,
        workspaceID: w.id,
        icon: <WorkspaceMark name={w.name} />,
        title: w.name,
        hint: [w.description],
        href: openHref("workspace", w.id, w.id),
    });

    const page = (item: NavItem, keywords?: string[]): PaletteRow => ({
        value: `page:${item.id}`,
        icon: item.icon,
        title: navText(item, t),
        hint: [item.url],
        mono: true,
        href: item.url,
        keywords,
    });
    const commandGroups: PaletteGroup[] = [
        {
            heading: t("palette.group.pages"),
            order: 500,
            rows: pages.map((p): PaletteRow => ({
                value: `page:${p.id}`,
                icon: p.icon,
                title: p.title,
                hint: [p.url],
                mono: true,
                href: p.url,
            })),
        },
        {
            heading: t("palette.group.settings"),
            order: 510,
            rows: settingsSections.flatMap((g) => g.items).map((item) => page(item, [navText(settingsItem, t)])),
        },
        {
            heading: t("palette.group.appearance"),
            order: 520,
            rows: THEME_PICKER_SHOWN
                ? [
                      {
                          value: "theme:light",
                          icon: Sun,
                          title: t("palette.theme.light"),
                          run: () => setThemePref("light"),
                      },
                      { value: "theme:ink", icon: Moon, title: t("palette.theme.ink"), run: () => setThemePref("ink") },
                      {
                          value: "theme:system",
                          icon: Laptop,
                          title: t("palette.theme.system"),
                          run: () => setThemePref("system"),
                      },
                  ]
                : [],
        },
    ].map((g) => ({
        ...g,
        rows: g.rows.filter(
            (r) => !query || defaultFilter([r.title, ...(r.hint ?? [])].join(" "), query, r.keywords) > 0,
        ),
    }));

    const own: PaletteGroup[] = all
        ? [
              {
                  heading: t("palette.group.workspaces"),
                  order: 10,
                  rows: pick(found.map(workspaceRow), query, workspaceID, WORKSPACE_LIMIT),
              },
              ...commandGroups,
          ]
        : [];
    const groups = [...own, ...results.flatMap((r) => r.groups)]
        .filter((g) => g.rows.length > 0)
        .sort((a, b) => a.order - b.order);

    const [picked, setPicked] = React.useState({ query: "", value: "" });
    const shown = groups.some((g) => g.rows.some((r) => r.value === picked.value));
    const value = picked.query === query && shown ? picked.value : (groups[0]?.rows[0]?.value ?? "");

    const go = (row: PaletteRow) => {
        close();
        if (row.href) router.push(row.href);
        else row.run?.();
    };
    const modeDef = modes.get(mode);

    return (
        <Command
            shouldFilter={false}
            value={value}
            onValueChange={(v) => setPicked({ query, value: v })}
            className="bg-transparent"
        >
            <div className="flex h-14 items-center gap-3 border-b border-border-subtle px-4">
                <Search aria-hidden className="size-5 shrink-0 text-muted-foreground" />
                <input
                    value={text}
                    onChange={(e) => {
                        setText(e.target.value);
                        setTyped(true);
                    }}
                    placeholder={modeDef ? modeDef.placeholder(t, keys) : t("palette.placeholder", { keys })}
                    aria-label={t("common.search")}
                    className="h-full min-w-0 flex-1 bg-transparent text-md text-foreground outline-none placeholder:text-subtle-foreground"
                />
                {busy ? <StatusGlyph status="run" /> : null}
            </div>
            <CommandList className="h-[min(460px,60vh)] max-h-none flex-none scroll-py-1.5 p-1.5">
                {busy ? null : <CommandEmpty />}
                {groups.map((g) => (
                    <CommandGroup
                        key={`${g.heading}\n${g.source ?? ""}`}
                        heading={
                            g.source ? (
                                <span className="flex items-baseline gap-2">
                                    {g.heading}
                                    <span className="font-mono">{g.source}</span>
                                </span>
                            ) : (
                                g.heading
                            )
                        }
                    >
                        {g.rows.map((r) => (
                            <PaletteRowItem key={r.value} row={r} query={query} onSelect={() => go(r)} />
                        ))}
                    </CommandGroup>
                ))}
            </CommandList>
            <div className="flex items-center gap-3 border-t border-border-subtle px-4 py-2 text-xs text-subtle-foreground">
                <span className="flex items-center gap-1">
                    <Kbd>↑</Kbd>
                    <Kbd>↓</Kbd> {t("palette.hint.select")}
                </span>
                <span className="flex items-center gap-1">
                    <Kbd>↵</Kbd> {t("palette.hint.open")}
                </span>
                <span className="ml-auto flex items-center gap-1">
                    <Kbd>esc</Kbd> {t("palette.hint.close")}
                </span>
            </div>
        </Command>
    );
}

function PaletteRowItem({ row, query, onSelect }: { row: PaletteRow; query: string; onSelect: () => void }) {
    const Icon = row.icon;
    const iconClass = cn("mt-0.5 size-4 shrink-0", row.danger ? "text-danger" : "text-muted-foreground");
    return (
        <CommandItem
            value={row.value}
            onSelect={onSelect}
            className="items-start gap-3 rounded-lg px-3 py-2 data-[selected=true]:bg-fill"
        >
            {React.isValidElement(Icon) ? (
                <span className={cn(iconClass, "flex")}>{Icon}</span>
            ) : (
                <Icon aria-hidden className={iconClass} />
            )}
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex min-w-0 items-baseline gap-2">
                    <span
                        className={cn(
                            "min-w-0 flex-1 truncate text-sm",
                            row.danger ? "text-danger" : "text-foreground",
                        )}
                    >
                        <Marked text={row.title} query={query} />
                    </span>
                    <ListLineFacts
                        inline
                        facts={[...new Set(row.hint)]}
                        className={cn("max-w-[45%] shrink-0 text-subtle-foreground", row.mono && "font-mono")}
                    />
                </span>
                {row.snippet ? (
                    <span className="line-clamp-2 text-xs text-muted-foreground">
                        <Marked text={row.snippet} query={query} />
                    </span>
                ) : null}
            </span>
        </CommandItem>
    );
}

function Marked({ text, query }: { text: string; query: string }) {
    const needle = query.toLowerCase();
    if (!needle) return <>{text}</>;
    const lower = text.toLowerCase();
    const parts: React.ReactNode[] = [];
    let from = 0;
    for (let at = lower.indexOf(needle); at >= 0; at = lower.indexOf(needle, from)) {
        if (at > from) parts.push(text.slice(from, at));
        parts.push(
            <mark key={at} className="bg-transparent font-semibold text-foreground">
                {text.slice(at, at + needle.length)}
            </mark>,
        );
        from = at + needle.length;
    }
    parts.push(text.slice(from));
    return <>{parts}</>;
}
