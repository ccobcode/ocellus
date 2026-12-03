import { Check, ChevronDownIcon } from "lucide-react";
import * as React from "react";
import { useDesignT } from "../provider.js";
import { Command, CommandInput, CommandItem, CommandList } from "../ui/command.js";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover.js";
import { selectTrigger } from "../ui/select.js";
import { cn } from "../utils.js";
import type { PillOption } from "./filter-bar.js";

/** 搜索下拉选项; notes 为附加淡色说明, mono 使名称等宽显示. */
export interface SearchOption extends PillOption<string> {
    notes?: Array<string | false | null | undefined>;
    mono?: boolean;
}

function OptionText({ option }: { option: SearchOption }) {
    return (
        <span data-option-label="" className="flex min-w-0 flex-1 items-center gap-2">
            <span className={cn("min-w-0 truncate", option.mono && "font-mono")}>{option.label}</span>
            {(option.notes ?? [])
                .filter((note): note is string => Boolean(note))
                .map((note) => (
                    <span key={note} className="min-w-0 shrink truncate text-xs text-muted-foreground">
                        {note}
                    </span>
                ))}
        </span>
    );
}

function useSearchBox(onQueryChange?: (q: string) => void) {
    const [open, setOpen] = React.useState(false);
    const [query, setQuery] = React.useState("");
    const changeQuery = (q: string) => {
        setQuery(q);
        onQueryChange?.(q);
    };
    const changeOpen = (next: boolean) => {
        setOpen(next);
        if (next && query) changeQuery("");
    };
    return { open, setOpen, query, changeQuery, changeOpen };
}

function ListStatus({ error, empty, loading }: { error?: string | null; empty: boolean; loading?: boolean }) {
    const t = useDesignT();
    if (error)
        return (
            <p role="alert" className="px-2 py-1.5 text-xs text-danger">
                {error}
            </p>
        );
    if (!empty) return null;
    return (
        <p role="status" className="px-2 py-1.5 text-xs text-muted-foreground">
            {loading ? t("filter.searching") : t("filter.noMatch")}
        </p>
    );
}

interface SearchBaseProps {
    id?: string;
    /** 控件标签, 用于 aria-label 与默认占位文案. */
    label: string;
    placeholder?: string;
    options: SearchOption[];
    loading?: boolean;
    error?: string | null;
    disabled?: boolean;
    /** 传入时交由调用方远端检索, 缺省在本地按 label 与 notes 过滤. */
    onQueryChange?: (q: string) => void;
    className?: string;
}

const matching = (options: SearchOption[], query: string, remote: boolean) => {
    const needle = query.trim().toLowerCase();
    if (remote || !needle) return options;
    return options.filter((o) =>
        [o.label, ...(o.notes ?? [])].some((s) => typeof s === "string" && s.toLowerCase().includes(needle)),
    );
};

/** 可搜索单选下拉框; leading 项固定置顶, 选中项不在当前列表时回退 valueLabel / 缓存 / #value. */
export function SearchSelect({
    id,
    label,
    placeholder,
    value,
    valueLabel,
    options,
    leading = [],
    loading,
    error,
    disabled,
    onQueryChange,
    onChange,
    className,
}: SearchBaseProps & {
    value: string;
    valueLabel?: string;
    leading?: SearchOption[];
    onChange: (value: string, option: SearchOption) => void;
}) {
    const t = useDesignT();
    const box = useSearchBox(onQueryChange);
    const [picked, setPicked] = React.useState<SearchOption | null>(null);
    const shown = matching(options, box.query, Boolean(onQueryChange));
    const current =
        [...leading, ...options].find((o) => o.key === value) ??
        (valueLabel !== undefined ? { key: value, label: valueLabel } : picked?.key === value ? picked : null);
    const pick = (o: SearchOption) => {
        setPicked(o);
        onChange(o.key, o);
        box.setOpen(false);
    };
    const item = (o: SearchOption) => (
        <CommandItem key={o.key} value={`option:${o.key}`} disabled={o.disabled} onSelect={() => pick(o)}>
            <OptionText option={o} />
            {value === o.key && <Check className="size-3 text-brand-text" />}
        </CommandItem>
    );
    return (
        <Popover open={box.open} onOpenChange={box.changeOpen}>
            <PopoverTrigger asChild>
                <button
                    id={id}
                    type="button"
                    role="combobox"
                    aria-expanded={box.open}
                    aria-label={label}
                    data-search-select=""
                    data-placeholder={!current && !value ? "" : undefined}
                    disabled={disabled}
                    className={cn(selectTrigger, className)}
                >
                    {current ? (
                        <OptionText option={current} />
                    ) : (
                        <span>{value ? `#${value}` : (placeholder ?? t("filter.pick", { label }))}</span>
                    )}
                    <ChevronDownIcon className="size-4 shrink-0 opacity-50" />
                </button>
            </PopoverTrigger>
            <SearchContent label={label} query={box.query} onQueryChange={box.changeQuery}>
                {leading.map(item)}
                {shown.map(item)}
                <ListStatus error={error} empty={shown.length === 0} loading={loading} />
            </SearchContent>
        </Popover>
    );
}

/** 可搜索多选下拉框; 选中项不在当前列表时回退缓存 / valueLabels / #key. */
export function SearchMultiSelect({
    id,
    label,
    placeholder,
    value,
    valueLabels,
    options,
    loading,
    error,
    disabled,
    onQueryChange,
    onChange,
    className,
}: SearchBaseProps & {
    value: string[];
    valueLabels?: Record<string, string>;
    onChange: (value: string[]) => void;
}) {
    const t = useDesignT();
    const box = useSearchBox(onQueryChange);
    const [seen, setSeen] = React.useState<Record<string, SearchOption>>({});
    const shown = matching(options, box.query, Boolean(onQueryChange));
    const chosen = new Set(value);
    const labelOf = (key: string): SearchOption =>
        options.find((o) => o.key === key) ??
        seen[key] ??
        (valueLabels?.[key] !== undefined ? { key, label: valueLabels[key] } : { key, label: `#${key}` });
    const toggle = (o: SearchOption) => {
        setSeen((prev) => ({ ...prev, [o.key]: o }));
        onChange(chosen.has(o.key) ? value.filter((k) => k !== o.key) : [...value, o.key]);
    };
    return (
        <Popover open={box.open} onOpenChange={box.changeOpen}>
            <PopoverTrigger asChild>
                <button
                    id={id}
                    type="button"
                    role="combobox"
                    aria-expanded={box.open}
                    aria-label={label}
                    data-search-select="multiple"
                    data-placeholder={value.length === 0 ? "" : undefined}
                    disabled={disabled}
                    className={cn(selectTrigger, className)}
                >
                    {value.length === 0 ? (
                        <span>{placeholder ?? t("filter.pick", { label })}</span>
                    ) : (
                        <span className="flex min-w-0 items-center gap-1 overflow-hidden">
                            {value.map((key) => {
                                const o = labelOf(key);
                                return (
                                    <span
                                        key={key}
                                        className={cn(
                                            "min-w-0 shrink-0 truncate rounded-sm bg-muted px-1.5 text-xs leading-5 text-foreground",
                                            o.mono && "font-mono",
                                        )}
                                    >
                                        {o.label}
                                    </span>
                                );
                            })}
                        </span>
                    )}
                    <ChevronDownIcon className="size-4 shrink-0 opacity-50" />
                </button>
            </PopoverTrigger>
            <SearchContent label={label} query={box.query} onQueryChange={box.changeQuery}>
                {shown.map((o) => (
                    <CommandItem key={o.key} value={`option:${o.key}`} disabled={o.disabled} onSelect={() => toggle(o)}>
                        <Check className={cn("size-3 text-brand-text", !chosen.has(o.key) && "opacity-0")} />
                        <OptionText option={o} />
                    </CommandItem>
                ))}
                <ListStatus error={error} empty={shown.length === 0} loading={loading} />
            </SearchContent>
        </Popover>
    );
}

/** 阻止 Enter 冒泡, 避免在选项确认时误触外层表单提交. */
function SearchContent({
    label,
    query,
    onQueryChange,
    children,
}: {
    label: string;
    query: string;
    onQueryChange: (q: string) => void;
    children: React.ReactNode;
}) {
    const t = useDesignT();
    return (
        <PopoverContent
            align="start"
            className="w-(--radix-popover-trigger-width) min-w-64 p-0"
            onKeyDown={(e) => {
                if (e.key === "Enter") e.stopPropagation();
            }}
        >
            <Command label={label} shouldFilter={false}>
                <CommandInput
                    placeholder={t("filter.searchOf", { label })}
                    value={query}
                    onValueChange={onQueryChange}
                />
                <CommandList>{children}</CommandList>
            </Command>
        </PopoverContent>
    );
}
