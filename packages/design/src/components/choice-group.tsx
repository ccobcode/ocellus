import { Check, type LucideIcon } from "lucide-react";
import { Checkbox as CheckboxPrimitive, RadioGroup as RadioGroupPrimitive } from "radix-ui";
import * as React from "react";
import { cn } from "../utils.js";
import { choiceCard } from "./bits.js";

export interface ChoiceOption<T extends string> {
    value: T;
    label: React.ReactNode;
    description?: React.ReactNode;
    icon?: LucideIcon;
    /** 磁贴顶部预览区. */
    preview?: React.ReactNode;
    note?: string;
    /** list 模式增加顶距分组, tiles 模式独占整行. */
    separated?: boolean;
    /** 选中时在按钮外展开的附加交互区. */
    detail?: React.ReactNode;
}

type Layout = "list" | "tiles";

const COLUMNS = {
    2: "grid-cols-1 sm:grid-cols-2",
    3: "grid-cols-1 sm:grid-cols-3",
    4: "grid-cols-2 sm:grid-cols-4",
} as const;

const groupClass = (layout: Layout, columns: keyof typeof COLUMNS, className?: string) =>
    cn(layout === "tiles" ? cn("grid min-w-0 gap-2", COLUMNS[columns]) : "flex min-w-0 flex-col gap-1.5", className);

function Card<T extends string>({
    option,
    on,
    layout,
    previews,
    children,
}: {
    option: ChoiceOption<T>;
    on: boolean;
    layout: Layout;
    previews: boolean;
    children: React.ReactNode;
}) {
    return (
        <div
            data-choice={option.value}
            className={cn(
                "flex min-w-0 flex-col",
                previews ? "rounded-xl" : "rounded-lg",
                choiceCard(on),
                option.separated && (layout === "tiles" ? "col-span-full" : "mt-2.5"),
            )}
        >
            {children}
            {on && option.detail ? (
                <div className={layout === "list" ? "px-3 pb-3 pl-9.5" : "px-3 pb-3"}>{option.detail}</div>
            ) : null}
        </div>
    );
}

interface FaceIDs {
    label: string;
    note: string;
    description: string;
}

/** 读屏仅以 label 与 note 命名按钮, description 经 aria-describedby 关联. */
function useFaceIDs<T extends string>(option: ChoiceOption<T>) {
    const id = React.useId();
    const ids: FaceIDs = { label: `${id}-label`, note: `${id}-note`, description: `${id}-description` };
    return {
        ids,
        aria: {
            "aria-labelledby": option.note ? `${ids.label} ${ids.note}` : ids.label,
            "aria-describedby": option.description ? ids.description : undefined,
        },
    };
}

function CardFace<T extends string>({
    option,
    layout,
    indicator,
    ids,
}: {
    option: ChoiceOption<T>;
    layout: Layout;
    indicator: React.ReactNode;
    ids: FaceIDs;
}) {
    const Icon = option.icon;
    const head = (
        <span className={cn("flex min-w-0 gap-2", layout === "list" ? "items-baseline" : "items-center")}>
            {Icon ? (
                <Icon
                    aria-hidden
                    className="size-4 shrink-0 self-center text-muted-foreground group-data-[state=checked]/choice:text-brand-text"
                />
            ) : null}
            <span
                id={ids.label}
                className={cn(
                    "min-w-0 flex-1 text-sm font-medium text-foreground",
                    layout === "list" ? "text-pretty break-words" : "truncate",
                )}
            >
                {option.label}
            </span>
            {option.note ? (
                <span id={ids.note} className="shrink-0 text-xs text-subtle-foreground">
                    {option.note}
                </span>
            ) : null}
            {layout === "tiles" ? (
                <Check
                    aria-hidden
                    strokeWidth={2.5}
                    className="size-3.5 shrink-0 text-brand-text opacity-0 group-data-[state=checked]/choice:opacity-100"
                />
            ) : null}
        </span>
    );
    const description = option.description ? (
        <span id={ids.description} className="text-xs leading-relaxed text-muted-foreground">
            {option.description}
        </span>
    ) : null;
    if (layout === "list") {
        return (
            <>
                {indicator}
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    {head}
                    {description}
                </span>
            </>
        );
    }
    return (
        <>
            {option.preview ? <span className="block w-full">{option.preview}</span> : null}
            <span className={cn("flex w-full min-w-0 flex-col gap-1", option.preview && "px-1")}>
                {head}
                {description}
            </span>
        </>
    );
}

const itemClass = (layout: Layout, previews: boolean, compact: boolean) =>
    cn(
        "group/choice flex w-full min-w-0 flex-1 cursor-pointer text-left outline-none focus-ring disabled:cursor-not-allowed disabled:opacity-50",
        layout === "list"
            ? "items-start gap-2.5 rounded-lg px-3 py-2.5"
            : previews
              ? "flex-col gap-2 rounded-xl p-1.5 pb-2"
              : cn("flex-col items-stretch gap-1 rounded-lg", compact ? "px-3 py-2" : "p-3"),
    );

/** 卡片式单选组 (Radix RadioGroup), 支持 list 与 tiles 两种排布. */
export function ChoiceGroup<T extends string>({
    value,
    options,
    onChange,
    ariaLabel,
    layout = "list",
    columns = 2,
    disabled,
    className,
}: {
    value: T | "";
    options: ChoiceOption<T>[];
    onChange: (value: T) => void;
    ariaLabel: string;
    layout?: Layout;
    columns?: keyof typeof COLUMNS;
    disabled?: boolean;
    className?: string;
}) {
    const previews = options.some((o) => o.preview);
    const compact = !options.some((o) => o.description);
    return (
        <RadioGroupPrimitive.Root
            data-choice-group={layout}
            value={value}
            onValueChange={(v) => onChange(v as T)}
            aria-label={ariaLabel}
            disabled={disabled}
            className={groupClass(layout, columns, className)}
        >
            {options.map((o) => (
                <RadioCard
                    key={o.value}
                    option={o}
                    on={o.value === value}
                    layout={layout}
                    previews={previews}
                    compact={compact}
                />
            ))}
        </RadioGroupPrimitive.Root>
    );
}

function RadioCard<T extends string>({
    option,
    on,
    layout,
    previews,
    compact,
}: {
    option: ChoiceOption<T>;
    on: boolean;
    layout: Layout;
    previews: boolean;
    compact: boolean;
}) {
    const { ids, aria } = useFaceIDs(option);
    return (
        <Card option={option} on={on} layout={layout} previews={previews}>
            <RadioGroupPrimitive.Item value={option.value} className={itemClass(layout, previews, compact)} {...aria}>
                <CardFace
                    option={option}
                    layout={layout}
                    ids={ids}
                    indicator={
                        <span
                            aria-hidden
                            className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full ring-1 ring-border-strong ring-inset group-data-[state=checked]/choice:bg-brand group-data-[state=checked]/choice:ring-brand"
                        >
                            <RadioGroupPrimitive.Indicator className="size-1.5 rounded-full bg-background" />
                        </span>
                    }
                />
            </RadioGroupPrimitive.Item>
        </Card>
    );
}

/** 卡片式多选组 (Radix Checkbox), 支持 list 与 tiles 两种排布. */
export function CheckGroup<T extends string>({
    value,
    options,
    onChange,
    ariaLabel,
    layout = "list",
    columns = 2,
    disabled,
    className,
}: {
    value: readonly T[];
    options: ChoiceOption<T>[];
    onChange: (value: T[]) => void;
    ariaLabel: string;
    layout?: Layout;
    columns?: keyof typeof COLUMNS;
    disabled?: boolean;
    className?: string;
}) {
    const previews = options.some((o) => o.preview);
    const compact = !options.some((o) => o.description);
    return (
        // biome-ignore lint/a11y/useSemanticElements: 勾选框组的读屏名字在 group 上; fieldset 的 legend 会画出来
        <div
            role="group"
            aria-label={ariaLabel}
            data-check-group={layout}
            className={groupClass(layout, columns, className)}
        >
            {options.map((o) => (
                <CheckCard
                    key={o.value}
                    option={o}
                    on={value.includes(o.value)}
                    layout={layout}
                    previews={previews}
                    compact={compact}
                    disabled={disabled}
                    onCheckedChange={(next) =>
                        onChange(
                            next
                                ? options
                                      .filter((x) => x.value === o.value || value.includes(x.value))
                                      .map((x) => x.value)
                                : value.filter((v) => v !== o.value),
                        )
                    }
                />
            ))}
        </div>
    );
}

function CheckCard<T extends string>({
    option,
    on,
    layout,
    previews,
    compact,
    disabled,
    onCheckedChange,
}: {
    option: ChoiceOption<T>;
    on: boolean;
    layout: Layout;
    previews: boolean;
    compact: boolean;
    disabled?: boolean;
    onCheckedChange: (checked: boolean) => void;
}) {
    const { ids, aria } = useFaceIDs(option);
    return (
        <Card option={option} on={on} layout={layout} previews={previews}>
            <CheckboxPrimitive.Root
                checked={on}
                disabled={disabled}
                onCheckedChange={(next) => onCheckedChange(next === true)}
                className={itemClass(layout, previews, compact)}
                {...aria}
            >
                <CardFace
                    option={option}
                    layout={layout}
                    ids={ids}
                    indicator={
                        <span
                            aria-hidden
                            className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-sm ring-1 ring-border-strong ring-inset group-data-[state=checked]/choice:bg-brand group-data-[state=checked]/choice:ring-brand"
                        >
                            <Check
                                strokeWidth={3}
                                className="size-3 text-background opacity-0 group-data-[state=checked]/choice:opacity-100"
                            />
                        </span>
                    }
                />
            </CheckboxPrimitive.Root>
        </Card>
    );
}
