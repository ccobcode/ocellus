import { CornerLeftUp, FolderOpen, House } from "lucide-react";
import * as React from "react";
import { listItem } from "@ocellus/design";
import { MenuEmpty } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { FormDialog } from "@ocellus/design";
import { InputGroup, InputGroupButton, InputGroupInput } from "@ocellus/design";
import { Skeleton } from "@ocellus/design";
import { SwitchField } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { useDebounced } from "@/lib/use-debounced";
import { type DirectoryListing, directoryReason, useDirectoryListing } from "./api";
import { cn } from "@ocellus/design";

const row = cn(listItem, "h-8 w-full shrink-0 text-left");
const HOME = "~/";
const sepOf = (text: string) => (text.includes("\\") && !text.includes("/") ? "\\" : "/");

function commonPrefix(names: string[]): string {
    if (names.length === 0) return "";
    let out = names[0];
    for (const name of names.slice(1)) {
        let i = 0;
        while (i < out.length && i < name.length && out[i].toLowerCase() === name[i].toLowerCase()) i++;
        out = out.slice(0, i);
    }
    return out;
}

export function DirectoryPicker({
    open,
    onOpenChange,
    start,
    onPick,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    start: string;
    onPick: (path: string) => void;
}) {
    const t = useT();
    const [text, setText] = React.useState(HOME);
    const [hidden, setHidden] = React.useState(false);
    const [active, setActive] = React.useState(-1);
    const input = React.useRef<HTMLInputElement>(null);
    const initial = React.useRef(HOME);
    React.useEffect(() => {
        if (!open) return;
        const typed = start.trim();
        initial.current = typed ? (/[\\/]$/.test(typed) ? typed : typed + sepOf(typed)) : HOME;
        setText(initial.current);
        setActive(-1);
    }, [open, start]);
    const asked = useDebounced(text, 120);
    const listing = useDirectoryListing(open ? asked : null, hidden);
    const [view, setView] = React.useState<DirectoryListing | null>(null);
    React.useEffect(() => {
        if (listing.data) setView(listing.data);
    }, [listing.data]);
    React.useEffect(() => {
        if (!open) setView(null);
    }, [open]);
    // 初始目录不可读时回退至用户主目录.
    React.useEffect(() => {
        if (listing.error && asked === initial.current && asked !== HOME) setText(HOME);
    }, [listing.error, asked]);
    const failed = listing.error && text === asked ? listing.error : null;
    const dirs = failed ? [] : (view?.dirs ?? []);
    React.useEffect(() => {
        setActive((i) => (i >= dirs.length ? -1 : i));
    }, [dirs.length]);

    const go = (path: string) => {
        setText(path + sepOf(path));
        setActive(-1);
        input.current?.focus();
    };
    const complete = () => {
        if (!view || dirs.length === 0) return;
        if (active >= 0) return go(dirs[active].path);
        if (dirs.length === 1) return go(dirs[0].path);
        const common = commonPrefix(dirs.map((d) => d.name));
        if (common.length > (view.prefix ?? "").length) setText(view.path + sepOf(view.path) + common);
    };
    const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
        if (e.nativeEvent.isComposing) return;
        const context = { suggestions: dirs.length > 0 };
        if (matchesShortcut(e, "completion.next", context) || matchesShortcut(e, "completion.previous", context)) {
            e.preventDefault();
            const step = matchesShortcut(e, "completion.next", context) ? 1 : -1;
            setActive((i) => (i < 0 ? (step > 0 ? 0 : dirs.length - 1) : (i + step + dirs.length) % dirs.length));
        } else if (matchesShortcut(e, "completion.complete", context)) {
            e.preventDefault();
            complete();
        } else if (matchesShortcut(e, "completion.accept", context) && active >= 0) {
            e.preventDefault();
            go(dirs[active].path);
        }
    };
    const prefix = view?.prefix ?? "";

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("workspace.dirPicker.title")}
            submitText={t("workspace.dirPicker.submit")}
            canSubmit={Boolean(view?.usable) && !failed && text === asked && !listing.loading}
            bodyClassName="basis-auto"
            onSubmit={async () => {
                if (view) onPick(view.target);
                return undefined;
            }}
        >
            <div className="flex h-[min(56dvh,400px)] min-h-0 flex-col gap-2">
                <InputGroup>
                    <InputGroupInput
                        ref={input}
                        autoFocus
                        value={text}
                        onChange={(e) => {
                            setText(e.target.value);
                            setActive(-1);
                        }}
                        onKeyDown={onKeyDown}
                        role="combobox"
                        aria-expanded
                        aria-controls="dir-picker-list"
                        aria-activedescendant={active >= 0 ? `dir-picker-${active}` : undefined}
                        aria-label={t("workspace.dirPicker.path")}
                        placeholder={t("workspace.dirPicker.placeholder")}
                        autoComplete="off"
                        spellCheck={false}
                        className="font-mono text-xs"
                    />
                    <InputGroupButton
                        aria-label={t("workspace.dirPicker.home")}
                        title={t("workspace.dirPicker.home")}
                        onClick={() => go("~")}
                        className="mr-1"
                    >
                        <House />
                    </InputGroupButton>
                </InputGroup>
                <p
                    className={cn(
                        "min-h-4 truncate text-xs select-text",
                        failed ? "text-destructive" : view?.usable ? "text-muted-foreground" : "text-warning",
                    )}
                    title={failed ?? view?.target}
                >
                    {failed ?? (view ? (view.usable ? view.target : directoryReason(view) || view.target) : "")}
                </p>
                <div
                    id="dir-picker-list"
                    role="listbox"
                    aria-label={t("workspace.dirPicker.title")}
                    className="-mx-2.5 flex min-h-0 flex-1 flex-col overflow-y-auto scroll-y"
                >
                    {failed ? null : !view ? (
                        <div className="flex flex-col gap-2 px-2.5 py-1.5" aria-busy="true">
                            <Skeleton className="h-5 w-2/3" />
                            <Skeleton className="h-5 w-1/2" />
                            <Skeleton className="h-5 w-3/5" />
                        </div>
                    ) : (
                        <>
                            {view.parent && !prefix ? (
                                <button type="button" className={row} onClick={() => go(view.parent)}>
                                    <CornerLeftUp className="size-4 shrink-0" aria-hidden />
                                    {t("workspace.dirPicker.up")}
                                </button>
                            ) : null}
                            {dirs.map((d, i) => (
                                <button
                                    key={d.path}
                                    id={`dir-picker-${i}`}
                                    type="button"
                                    role="option"
                                    aria-selected={i === active}
                                    className={cn(row, i === active && "bg-fill")}
                                    onClick={() => go(d.path)}
                                    ref={(el) => {
                                        if (el && i === active) el.scrollIntoView({ block: "nearest" });
                                    }}
                                >
                                    <FileIcon name={d.name} folder />
                                    <span className="min-w-0 truncate">
                                        {prefix && d.name.toLowerCase().startsWith(prefix.toLowerCase()) ? (
                                            <>
                                                <span className="font-medium text-foreground">
                                                    {d.name.slice(0, prefix.length)}
                                                </span>
                                                {d.name.slice(prefix.length)}
                                            </>
                                        ) : (
                                            d.name
                                        )}
                                    </span>
                                </button>
                            ))}
                            {dirs.length === 0 ? (
                                prefix ? (
                                    <MenuEmpty />
                                ) : (
                                    <MenuEmpty icon={FolderOpen}>{t("workspace.dirPicker.empty")}</MenuEmpty>
                                )
                            ) : null}
                        </>
                    )}
                </div>
                <SwitchField
                    label={t("workspace.dirPicker.hidden")}
                    checked={hidden}
                    onCheckedChange={setHidden}
                    className="shrink-0 pt-1"
                />
            </div>
        </FormDialog>
    );
}
