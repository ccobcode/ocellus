import { Search, X } from "lucide-react";
import { cn } from "@ocellus/design";
import { t } from "./i18n";

/** 页头里搜索框的宽度 (目标, 黑板, Graph), 同宿主台账的搜索 (FilterBar). */
export const SEARCH_WIDTH = "w-80 max-w-full max-md:w-full";

/** Graph, 目标与黑板共用搜索框 (高 32px, 空时显示 / 提示, 有值时显示清空键, children 渲染下拉结果). */
export function SearchField({
    value,
    onChange,
    inputRef,
    onKeyDown,
    onFocus,
    onBlur,
    label,
    placeholder,
    className,
    children,
}) {
    const clear = () => {
        onChange("");
        inputRef?.current?.focus();
    };
    return (
        <search className={cn("relative min-w-0", className)} onBlur={onBlur}>
            <Search
                aria-hidden
                className="pointer-events-none absolute left-[9px] top-[9px] size-3.5 text-muted-foreground"
            />
            <input
                ref={inputRef}
                type="text"
                value={value}
                aria-label={label}
                placeholder={placeholder ?? t("search.placeholder")}
                autoComplete="off"
                spellCheck={false}
                onFocus={onFocus}
                onChange={(event) => onChange(event.target.value)}
                onKeyDown={onKeyDown}
                className="h-8 w-full rounded-md border border-border bg-background px-[30px] text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-input"
            />
            {value ? (
                <button
                    type="button"
                    aria-label={t("search.clear")}
                    onClick={clear}
                    className="absolute right-[5px] top-1.5 flex size-5 items-center justify-center rounded-sm text-muted-foreground hover:bg-fill hover:text-foreground"
                >
                    <X aria-hidden className="size-3.5" />
                </button>
            ) : (
                <kbd
                    aria-hidden
                    className="pointer-events-none absolute right-[7px] top-[7px] h-[18px] min-w-[18px] rounded-sm px-1 text-center font-mono text-2xs leading-[18px] text-muted-foreground ring-1 ring-inset ring-border"
                >
                    /
                </kbd>
            )}
            {children}
        </search>
    );
}
