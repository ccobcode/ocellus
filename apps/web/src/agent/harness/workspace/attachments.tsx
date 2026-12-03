import { Loader2, X } from "lucide-react";
import * as React from "react";
import { FileIcon } from "@/components/file-icon";
import { useWorkspaceFileURL, useOpenFile, baseName } from "@/editor";
import { workspacePath } from "@/agent/lib/messages";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";

const tile = "relative size-14 shrink-0 overflow-hidden rounded-lg border border-border bg-sidebar";
const chip = "flex h-7 max-w-56 min-w-0 items-center gap-1.5 rounded-lg border border-border bg-sidebar px-2.5 text-xs";

export interface ComposerFile {
    key: string;
    name: string;
    path?: string;
    preview?: string;
    error?: string;
}

export function ComposerFiles({
    items,
    onRemove,
    disabled,
}: {
    items: ComposerFile[];
    onRemove: (key: string) => void;
    disabled?: boolean;
}) {
    const t = useT();
    if (items.length === 0) return null;
    return (
        <div className="flex flex-wrap items-end gap-1.5 px-2.5 pt-2.5">
            {items.map((a) => {
                const remove = (
                    <button
                        type="button"
                        disabled={disabled}
                        aria-label={t("attachments.remove", { name: a.name })}
                        onClick={() => onRemove(a.key)}
                        className="flex size-4 shrink-0 items-center justify-center rounded-full text-subtle-foreground hover:text-foreground"
                    >
                        <X className="size-3" />
                    </button>
                );
                const busy = !a.path && !a.error;
                if (a.preview)
                    return (
                        <div key={a.key} title={a.error ?? a.name} className={cn(tile, a.error && "border-danger")}>
                            <img src={a.preview} alt={a.name} className="size-full object-cover" />
                            {busy ? (
                                <span className="absolute inset-0 flex items-center justify-center bg-background/60">
                                    <Loader2 className="size-4 animate-spin" />
                                </span>
                            ) : null}
                            <span className="absolute top-0.5 right-0.5 rounded-full bg-background/80">{remove}</span>
                        </div>
                    );
                return (
                    <span
                        key={a.key}
                        title={a.error ?? a.name}
                        className={cn(chip, a.error && "border-danger text-danger")}
                    >
                        {busy ? <Loader2 className="size-3.5 shrink-0 animate-spin" /> : <FileIcon name={a.name} />}
                        <span className="min-w-0 truncate">{a.name}</span>
                        {remove}
                    </span>
                );
            })}
        </div>
    );
}

export interface SentAttachment {
    path: string;
    media: boolean;
}

const isImagePath = (p: string) => /\.(png|jpe?g|gif|webp)$/i.test(p);

export const FeedWorkspace = React.createContext(0);

/** 点击会话引用 @{session:ID} 的跳转回调; 工作空间外为 null. */
export const FeedOpenSession = React.createContext<((id: number) => void) | null>(null);

function Thumb({ workspaceID, path, onOpen }: { workspaceID: number; path: string; onOpen?: (path: string) => void }) {
    const src = useWorkspaceFileURL(workspaceID, path);
    return (
        <button
            type="button"
            title={workspacePath(path)}
            onClick={() => onOpen?.(path)}
            className={cn(tile, "size-20")}
        >
            {src ? <img src={src} alt={baseName(path)} className="size-full object-cover" /> : null}
        </button>
    );
}

export function SentAttachments({ items, className }: { items: SentAttachment[]; className?: string }) {
    const workspaceID = React.useContext(FeedWorkspace);
    const onOpenFile = useOpenFile();
    if (items.length === 0 || !workspaceID) return null;
    return (
        <div className={cn("flex flex-wrap gap-1.5", className)}>
            {items.map((a) =>
                isImagePath(a.path) ? (
                    <Thumb key={a.path} workspaceID={workspaceID} path={a.path} onOpen={onOpenFile} />
                ) : (
                    <button
                        key={a.path}
                        type="button"
                        title={workspacePath(a.path)}
                        onClick={() => onOpenFile?.(a.path)}
                        className={cn(chip, "hover:bg-accent")}
                    >
                        <FileIcon name={baseName(a.path)} />
                        <span className="min-w-0 truncate">{baseName(a.path)}</span>
                    </button>
                ),
            )}
        </div>
    );
}
