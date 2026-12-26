import { useRefEntries, useRefEntry } from "@/agent/lib/refs";
import { sessionName } from "@/agent/lib/meta";
import { useT } from "@/i18n";

/** 会话名：title 已知时直接使用，否则按编号批量解析；未命名或已彻底删除的会话显示编号。 */
export function useSessionName(id: number, title?: string): string {
    const t = useT();
    const { entry } = useRefEntry(0, title || id <= 0 ? "" : "session", String(id));
    return sessionName(t, { id, title: title || entry?.label || "" });
}

/** 组织名：name 已知时直接使用，否则按编号批量解析（组织目录只载入前 200 个）；已删除的组织显示编号。 */
export function useWorkspaceName(id: number, name?: string): string {
    const { entry } = useRefEntry(0, name || id <= 0 ? "" : "workspace", String(id));
    return name || entry?.label || `#${id}`;
}

/** 以名称引用一个会话，编号在悬浮中给出。 */
export function SessionName({ id, title }: { id: number; title?: string }) {
    const t = useT();
    const name = useSessionName(id, title);
    const numbered = t("session.untitled", { id });
    return (
        <span data-session-name={id} title={name === numbered ? name : `${name}\n${numbered}`}>
            {name}
        </span>
    );
}

/** 以名称引用一个组织。 */
export function WorkspaceName({ id, name }: { id: number; name?: string }) {
    const label = useWorkspaceName(id, name);
    return (
        <span data-workspace-name={id} title={label}>
            {label}
        </span>
    );
}

function useEntriesOf(kind: string, ids: readonly number[]) {
    const unique = [...new Set(ids)].filter((id) => id > 0);
    const entries = useRefEntries(
        0,
        unique.map((id) => ({ kind, key: String(id) })),
    );
    return (id: number) => entries[unique.indexOf(id)]?.label ?? "";
}

/** 供只收字符串的位置按编号取会话名。 */
export function useSessionNameOf(ids: readonly number[]): (id: number) => string {
    const t = useT();
    const labelOf = useEntriesOf("session", ids);
    return (id) => sessionName(t, { id, title: labelOf(id) });
}

/** 供只收字符串的位置按编号取组织名；known 是已载入的组织目录，其中没有的才去解析。 */
export function useWorkspaceNameOf(
    ids: readonly number[],
    known: readonly { id: number; name: string }[] = [],
): (id: number) => string {
    const names = new Map(known.map((o) => [o.id, o.name]));
    const labelOf = useEntriesOf(
        "workspace",
        ids.filter((id) => !names.has(id)),
    );
    return (id) => names.get(id) || labelOf(id) || `#${id}`;
}
