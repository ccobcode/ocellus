import { workspaceHref } from "@/lib/console";
import { Link } from "@/navigation";
import * as React from "react";
import { fileName } from "@/agent/lib/mentions";
import { useSessionName } from "@/agent/lib/names";
import { useRefEntry } from "@/agent/lib/refs";
import { cn } from "@ocellus/design";
import { FeedOpenSession } from "./attachments";
import { useOpenFile } from "@/editor";
import { useT } from "@/i18n";
import { commandChipIconClass, commandIcon } from "./command-icons";

/** 输入框与时间线共用的内联标签样式。 */
const chip = "mx-px inline-flex max-w-[16em] items-baseline gap-px rounded-[4px] px-1 align-baseline";
export const refChipClass = `${chip} bg-fill text-foreground`;
export const missingRefChipClass = `${chip} text-subtle-foreground`;
export const commandChipClass = `${chip} bg-fill font-mono text-[0.92em] text-foreground`;
export const chipLinkClass = "cursor-pointer outline-none transition-colors hover:bg-fill-strong focus-ring";
/** 供时间线与编辑区 DOM 复用的 "@" 前缀与标签文本样式。 */
export const refChipAtClass = "text-subtle-foreground";
export const refChipLabelClass = "min-w-0 truncate";

export function CommandTag({ name }: { name: string }) {
    const Icon = commandIcon(name);
    return (
        <span className={commandChipClass}>
            <Icon aria-hidden className={commandChipIconClass} />
            <span className="min-w-0 truncate">/{name}</span>
        </span>
    );
}

/** 会话引用标签 "@{session:ID}"，在时间线上下文内可点击跳转。 */
export function SessionTag({ id }: { id: number }) {
    const t = useT();
    const name = useSessionName(id);
    const numbered = t("session.untitled", { id });
    const openSession = React.useContext(FeedOpenSession);
    const body = (
        <>
            <span aria-hidden className={refChipAtClass}>
                @
            </span>
            <span className={refChipLabelClass}>{name}</span>
        </>
    );
    if (!openSession) {
        return (
            <span title={numbered} className={refChipClass}>
                {body}
            </span>
        );
    }
    return (
        <button
            type="button"
            title={`${t("session.open")}\n${numbered}`}
            onClick={() => openSession(id)}
            className={cn(refChipClass, chipLinkClass)}
        >
            {body}
        </button>
    );
}

const linkChipClass = cn(refChipClass, chipLinkClass);

function NamedTag({ label, href, missing }: { label: string; href: string | null; missing: string | null }) {
    const body = (
        <>
            <span aria-hidden className={refChipAtClass}>
                @
            </span>
            <span className={refChipLabelClass}>{label}</span>
        </>
    );
    if (missing || !href) {
        return (
            <span title={missing ?? undefined} className={missing ? missingRefChipClass : refChipClass}>
                {body}
            </span>
        );
    }
    return (
        <Link href={href} className={linkChipClass}>
            {body}
        </Link>
    );
}

export function WorkspaceTag({ id }: { id: number }) {
    const t = useT();
    const { entry, missing } = useRefEntry(0, "workspace", String(id));
    return (
        <NamedTag
            label={entry?.label ?? t("workspace.untitled", { id })}
            href={entry ? workspaceHref(id) : null}
            missing={missing ? t("workspace.missing", { id }) : null}
        />
    );
}

/** 文件引用标签 "@{file:path}"，工作空间内点击在右侧文件区打开。 */
export function FileTag({ path }: { path: string }) {
    const openFile = useOpenFile();
    const body = (
        <>
            <span aria-hidden className={refChipAtClass}>
                @
            </span>
            <span className={refChipLabelClass}>{fileName(path)}</span>
        </>
    );
    if (!openFile)
        return (
            <span title={path} className={refChipClass}>
                {body}
            </span>
        );
    return (
        <button type="button" title={path} onClick={() => openFile(path)} className={cn(refChipClass, chipLinkClass)}>
            {body}
        </button>
    );
}
