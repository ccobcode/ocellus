import { menuContent, menuItem } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";
import { commandIcon } from "./command-icons";

/** 斜杠指令定义: send 作为消息发送, action 触发前端动作. */
export interface SlashCommand {
    name: string;
    hint: string;
    args?: string;
    kind: "send" | "action";
    source: "builtin" | "skill";
    idleOnly?: boolean;
}

export function slashQuery(draft: string, caret: number): { token: string; query: string } | null {
    const m = /^\/(\S*)/.exec(draft);
    if (!m || caret > m[0].length) return null;
    return { token: m[0], query: m[1].toLowerCase() };
}

export function filterCommands(all: SlashCommand[], query: string): SlashCommand[] {
    const starts = all.filter((c) => c.name.toLowerCase().startsWith(query));
    const contains = all.filter((c) => !c.name.toLowerCase().startsWith(query) && c.name.toLowerCase().includes(query));
    return [...starts, ...contains];
}

export function SlashMenu({
    items,
    active,
    running,
    onPick,
    onHover,
}: {
    items: SlashCommand[];
    active: number;
    running: boolean;
    onPick: (c: SlashCommand) => void;
    onHover: (i: number) => void;
}) {
    const t = useT();
    if (items.length === 0) return null;
    return (
        <div
            role="listbox"
            aria-label={t("slash.label")}
            data-state="open"
            className={cn(menuContent, "absolute right-0 bottom-full left-0 mb-2 max-h-72 overflow-y-auto")}
        >
            {items.map((c, i) => {
                const disabled = c.idleOnly && running;
                const Icon = commandIcon(c.name);
                return (
                    <div
                        key={`${c.source}:${c.name}`}
                        role="option"
                        aria-selected={i === active}
                        aria-disabled={disabled}
                        tabIndex={-1}
                        className={cn(menuItem, "cursor-default", i === active && "bg-fill text-foreground")}
                        onMouseEnter={() => onHover(i)}
                        onMouseDown={(e) => {
                            e.preventDefault(); // 不让输入框失焦
                            onPick(c);
                        }}
                    >
                        <Icon aria-hidden className="size-3.5 shrink-0 text-subtle-foreground" />
                        <span className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
                            <span className="inline-flex w-max items-baseline gap-2">
                                <span className="font-mono text-sm" title={`/${c.name}`}>
                                    /{c.name}
                                </span>
                                {c.args ? (
                                    <span className="font-mono text-xs text-subtle-foreground">{c.args}</span>
                                ) : null}
                                {disabled ? (
                                    <span className="text-xs text-subtle-foreground">{t("slash.busy")}</span>
                                ) : null}
                                <span className="text-xs text-muted-foreground">{c.hint}</span>
                            </span>
                        </span>
                        <span className="shrink-0 text-right text-2xs text-subtle-foreground">
                            {c.source === "skill" ? "Skill" : "Command"}
                        </span>
                    </div>
                );
            })}
        </div>
    );
}
