import { ChevronDownIcon } from "lucide-react";
import * as React from "react";
import { formatNumber } from "../i18n.js";
import { useDesignT } from "../provider.js";
import { Command, CommandInput, CommandItem, CommandList } from "../ui/command.js";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover.js";
import { selectTrigger } from "../ui/select.js";
import { cn } from "../utils.js";
import type { PillOption } from "./filter-bar.js";

/** 搜索下拉选项；notes 为附加淡色说明，mono 使名称等宽显示。 */
export interface SearchOption extends PillOption<string> {
    notes?: Array<string | false | null | undefined>;
    mono?: boolean;
}

export function OptionText({ option }: { option: SearchOption }) {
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

export function useSearchBox(onQueryChange?: (q: string) => void) {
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

/** 列表末尾的一行说明：出错，没有匹配，或远端总数多于列出的条数。 */
export function ListStatus({
    error,
    shown,
    total = 0,
    loading,
}: {
    error?: string | null;
    shown: number;
    total?: number;
    loading?: boolean;
}) {
    const t = useDesignT();
    if (error)
        return (
            <p role="alert" className="px-1.5 py-1.5 text-xs text-danger">
                {error}
            </p>
        );
    if (shown > 0 && total <= shown) return null;
    return (
        <p role="status" className="px-1.5 py-1.5 text-xs text-muted-foreground">
            {shown > 0
                ? t("filter.more", { shown, total: formatNumber(total) })
                : loading
                  ? t("filter.searching")
                  : t("filter.noMatch")}
        </p>
    );
}

interface SearchBaseProps {
    id?: string;
    /** 控件标签，用于 aria-label 与默认占位文案。 */
    label: string;
    placeholder?: string;
    options: SearchOption[];
    loading?: boolean;
    error?: string | null;
    disabled?: boolean;
    /** 传入时交由调用方远端检索，缺省在本地按 label 与 notes 过滤。 */
    onQueryChange?: (q: string) => void;
    /** 远端符合条件的总数；多于 options 时列表末尾说明还有多少。 */
    total?: number;
    className?: string;
}

export const matching = (options: SearchOption[], query: string, remote: boolean) => {
    const needle = query.trim().toLowerCase();
    if (remote || !needle) return options;
    return options.filter((o) =>
        [o.label, ...(o.notes ?? [])].some((s) => typeof s === "string" && s.toLowerCase().includes(needle)),
    );
};

/** 可搜索单选下拉框；leading 项固定置顶，选中项不在当前列表时回退 valueLabel / 缓存 / #value。 */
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
    total,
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
        <CommandItem
            key={o.key}
            value={`option:${o.key}`}
            checked={value === o.key}
            disabled={o.disabled}
            onSelect={() => pick(o)}
        >
            <OptionText option={o} />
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
                <ListStatus error={error} shown={shown.length} total={total} loading={loading} />
            </SearchContent>
        </Popover>
    );
}

/** 阻止 Enter 冒泡，避免在选项确认时误触外层表单提交。 */
export function SearchContent({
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
