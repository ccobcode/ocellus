import { Check, ChevronDownIcon, Search, X } from "lucide-react";
import * as React from "react";
import { useDesignT } from "../provider.js";
import { CommandItem } from "../ui/command.js";
import { control } from "../ui/input.js";
import { Popover, PopoverTrigger } from "../ui/popover.js";
import {
    SELECT_EMPTY_VALUE,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    selectTrigger,
} from "../ui/select.js";
import { cn } from "../utils.js";
import { chipButton, chipOn } from "./bits.js";
import { ListStatus, matching, OptionText, type SearchOption, SearchContent, useSearchBox } from "./search-select.js";

export function FilterBar({
    placeholder,
    value = "",
    onSearch,
    draft,
    onDraftChange,
    mono,
    trailing,
}: {
    placeholder?: string;
    value?: string;
    onSearch?: (q: string) => void;
    draft?: string;
    onDraftChange?: (q: string) => void;
    mono?: boolean;
    trailing?: React.ReactNode;
}) {
    const t = useDesignT();
    const [inner, setInner] = React.useState(value);
    const text = draft ?? inner;
    const setText = onDraftChange ?? setInner;

    React.useEffect(() => {
        setInner(value);
    }, [value]);

    return (
        <div className="flex shrink-0 items-center max-md:w-full">
            {placeholder && onSearch ? (
                <form
                    aria-label={placeholder}
                    onSubmit={(e) => {
                        e.preventDefault();
                        onSearch(text.trim());
                    }}
                    className={cn(
                        control,
                        "relative flex h-8 w-80 max-w-full min-w-0 items-center px-2.5 max-md:w-full",
                    )}
                >
                    <Search className="size-3.5 shrink-0 text-subtle-foreground mr-2" aria-hidden />
                    <input
                        aria-label={placeholder}
                        value={text}
                        onChange={(e) => setText(e.target.value)}
                        placeholder={placeholder}
                        className={cn(
                            "h-full min-w-0 flex-1 bg-transparent text-sm outline-none placeholder:text-subtle-foreground",
                            mono && "font-mono text-xs",
                        )}
                    />
                    {text && (
                        <button
                            type="button"
                            aria-label={t("filter.clear")}
                            onClick={() => {
                                setText("");
                                onSearch("");
                            }}
                            className="flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-sm text-subtle-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
                        >
                            <X className="size-3.5" />
                        </button>
                    )}
                    {trailing}
                </form>
            ) : null}
        </div>
    );
}

export interface PillOption<T extends string> {
    key: T;
    label: string;
    count?: number;
    disabled?: boolean;
}

export function FilterPills<T extends string>({
    label,
    value,
    options,
    onChange,
    allCount,
    noAll,
    mono,
}: {
    label: string;
    value: T | "";
    options: PillOption<T>[];
    onChange: (v: T | "") => void;
    allCount?: number;
    noAll?: boolean;
    mono?: boolean;
}) {
    const t = useDesignT();
    const all: PillOption<T | ""> = { key: "", label: t("filter.all"), count: allCount };
    return (
        <fieldset
            data-filter-active={value ? "" : undefined}
            className="m-0 flex min-w-0 items-center gap-2 border-0 p-0 max-sm:overflow-x-auto"
        >
            <legend className="sr-only">{label}</legend>
            <span className="min-w-8 shrink-0 whitespace-nowrap text-xs text-subtle-foreground" aria-hidden>
                {label}
            </span>
            <div className="flex min-w-0 items-center gap-1.5 max-sm:flex-nowrap sm:flex-wrap">
                {(noAll ? options : [all, ...options]).map((o) => {
                    const active = value === o.key;
                    return (
                        <button
                            key={o.key || "all"}
                            type="button"
                            aria-pressed={active}
                            disabled={o.disabled}
                            onClick={() => onChange(o.key as T | "")}
                            className={cn(
                                chipButton,
                                "shrink-0 whitespace-nowrap",
                                active && chipOn,
                                mono && "font-mono font-normal",
                            )}
                        >
                            {o.label}
                            {o.count != null && (
                                <span className="text-xs font-normal tabular-nums opacity-75">
                                    {o.count.toLocaleString("en-US")}
                                </span>
                            )}
                        </button>
                    );
                })}
            </div>
        </fieldset>
    );
}

export function FilterSelect<T extends string>({
    label,
    value,
    options,
    onChange,
}: {
    label: string;
    value: T | "";
    options: PillOption<T>[];
    onChange: (v: T | "") => void;
}) {
    const t = useDesignT();
    return (
        <Select
            value={value || SELECT_EMPTY_VALUE}
            onValueChange={(selected) => onChange(selected === SELECT_EMPTY_VALUE ? "" : (selected as T))}
        >
            <SelectTrigger
                aria-label={label}
                data-filter-active={value ? "" : undefined}
                className="w-44 max-md:w-full"
            >
                <SelectValue />
            </SelectTrigger>
            {/* 与 FilterSearchSelect 同宽: 弹层不窄于 16rem, 长名与计数不被触发器宽度截断 */}
            <SelectContent className="min-w-64">
                <SelectItem value={SELECT_EMPTY_VALUE}>{t("filter.allOf", { label })}</SelectItem>
                {options.map((o) => (
                    <SelectItem key={o.key} value={o.key}>
                        {o.count != null ? `${o.label} ${o.count.toLocaleString("en-US")}` : o.label}
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );
}

/** 外键表筛选下拉: 提供 onQueryChange 时走远端检索, 否则本地过滤; leading 项固定置顶. 与 SearchSelect 共用选项渲染与检索框. */
export function FilterSearchSelect({
    label,
    value,
    valueLabel,
    options,
    leading = [],
    noAll,
    loading,
    error,
    disabled,
    onQueryChange,
    onChange,
}: {
    label: string;
    value: string;
    valueLabel?: string;
    error?: string | null;
    disabled?: boolean;
    options: SearchOption[];
    leading?: SearchOption[];
    noAll?: boolean;
    loading?: boolean;
    onQueryChange?: (q: string) => void;
    onChange: (v: string) => void;
}) {
    const t = useDesignT();
    const box = useSearchBox(onQueryChange);
    const [picked, setPicked] = React.useState<SearchOption | null>(null);
    const shown = matching(options, box.query, Boolean(onQueryChange));
    const all = t("filter.allOf", { label });
    const current: SearchOption | null = value
        ? ([...leading, ...options].find((o) => o.key === value) ??
          (valueLabel !== undefined
              ? { key: value, label: valueLabel }
              : picked?.key === value
                ? picked
                : { key: value, label: `#${value}` }))
        : null;
    const pick = (o: SearchOption | null) => {
        setPicked(o);
        onChange(o?.key ?? "");
        box.setOpen(false);
    };
    const item = (o: SearchOption) => (
        <CommandItem key={o.key} value={`option:${o.key}`} disabled={o.disabled} onSelect={() => pick(o)}>
            <OptionText option={o} />
            {o.count != null && (
                <span className="text-xs tabular-nums text-subtle-foreground">{o.count.toLocaleString("en-US")}</span>
            )}
            {value === o.key && <Check className="size-3 text-brand-text" />}
        </CommandItem>
    );
    return (
        <Popover open={box.open} onOpenChange={box.changeOpen}>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    role="combobox"
                    aria-expanded={box.open}
                    aria-label={label}
                    data-search-select="filter"
                    data-filter-active={value ? "" : undefined}
                    disabled={disabled}
                    className={cn(selectTrigger, "w-44 max-md:w-full")}
                >
                    {current ? <OptionText option={current} /> : <span>{noAll ? "" : all}</span>}
                    <ChevronDownIcon className="size-4 shrink-0 opacity-50" />
                </button>
            </PopoverTrigger>
            <SearchContent label={label} query={box.query} onQueryChange={box.changeQuery}>
                {noAll ? null : (
                    <CommandItem value="option:" onSelect={() => pick(null)}>
                        <span className="min-w-0 flex-1 truncate">{all}</span>
                        {!value && <Check className="size-3 text-brand-text" />}
                    </CommandItem>
                )}
                {leading.map(item)}
                {shown.map(item)}
                <ListStatus error={error} empty={shown.length === 0} loading={loading} />
            </SearchContent>
        </Popover>
    );
}
