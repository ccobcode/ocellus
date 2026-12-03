import { Check, ChevronDownIcon, Search, X } from "lucide-react";
import * as React from "react";
import { useDesignT } from "../provider.js";
import { Command, CommandInput, CommandItem, CommandList } from "../ui/command.js";
import { control } from "../ui/input.js";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/popover.js";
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
        <div className="flex shrink-0 items-center">
            {placeholder && onSearch ? (
                <form
                    aria-label={placeholder}
                    onSubmit={(e) => {
                        e.preventDefault();
                        onSearch(text.trim());
                    }}
                    className={cn(
                        control,
                        "relative flex h-8 w-80 max-w-full min-w-0 items-center px-2.5 max-sm:w-full",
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
        <fieldset className="m-0 flex min-w-0 items-center gap-2 border-0 p-0 max-sm:overflow-x-auto">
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
            <SelectTrigger aria-label={label} className="w-44 max-sm:w-auto max-sm:min-w-0 max-sm:flex-1">
                <SelectValue />
            </SelectTrigger>
            <SelectContent>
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

/** 外键表筛选下拉: 提供 onQueryChange 时走远端检索, 否则本地过滤; leading 项固定置顶. */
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
    options: PillOption<string>[];
    leading?: PillOption<string>[];
    noAll?: boolean;
    loading?: boolean;
    onQueryChange?: (q: string) => void;
    onChange: (v: string) => void;
}) {
    const t = useDesignT();
    const [open, setOpen] = React.useState(false);
    const [query, setQuery] = React.useState("");
    const [picked, setPicked] = React.useState<PillOption<string> | null>(null);
    const needle = query.trim().toLowerCase();
    const shown = onQueryChange || !needle ? options : options.filter((o) => o.label.toLowerCase().includes(needle));
    const all = t("filter.allOf", { label });
    const current = value
        ? ([...leading, ...options].find((o) => o.key === value)?.label ??
          valueLabel ??
          (picked?.key === value ? picked.label : `#${value}`))
        : noAll
          ? ""
          : all;
    const changeQuery = (q: string) => {
        setQuery(q);
        onQueryChange?.(q);
    };
    const changeOpen = (next: boolean) => {
        setOpen(next);
        if (next && query) changeQuery("");
    };
    const pick = (o: PillOption<string> | null) => {
        setPicked(o);
        onChange(o?.key ?? "");
        setOpen(false);
    };
    const item = (o: PillOption<string>) => (
        <CommandItem key={o.key} value={`option:${o.key}`} disabled={o.disabled} onSelect={() => pick(o)}>
            <span className="min-w-0 flex-1 truncate">{o.label}</span>
            {o.count != null && (
                <span className="text-xs tabular-nums text-subtle-foreground">{o.count.toLocaleString("en-US")}</span>
            )}
            {value === o.key && <Check className="size-3 text-brand-text" />}
        </CommandItem>
    );
    return (
        <Popover open={open} onOpenChange={changeOpen}>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    role="combobox"
                    aria-expanded={open}
                    aria-label={label}
                    data-search-select="filter"
                    disabled={disabled}
                    className={cn(selectTrigger, "w-44 max-sm:w-auto max-sm:flex-1")}
                >
                    <span>{current}</span>
                    <ChevronDownIcon className="size-4 shrink-0 opacity-50" />
                </button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-64 p-0">
                <Command label={label} shouldFilter={false}>
                    <CommandInput
                        placeholder={t("filter.searchOf", { label })}
                        value={query}
                        onValueChange={changeQuery}
                    />
                    <CommandList>
                        {noAll ? null : (
                            <CommandItem value="option:" onSelect={() => pick(null)}>
                                <span className="min-w-0 flex-1 truncate">{all}</span>
                                {!value && <Check className="size-3 text-brand-text" />}
                            </CommandItem>
                        )}
                        {leading.map(item)}
                        {shown.map(item)}
                        {error ? (
                            <p role="alert" className="px-2 py-1.5 text-xs text-danger">
                                {error}
                            </p>
                        ) : shown.length === 0 ? (
                            <p role="status" className="px-2 py-1.5 text-xs text-muted-foreground">
                                {loading ? t("filter.searching") : t("filter.noMatch")}
                            </p>
                        ) : null}
                    </CommandList>
                </Command>
            </PopoverContent>
        </Popover>
    );
}
