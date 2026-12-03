import { workspaceHref } from "@/lib/console";
import { useRouter } from "@/navigation";
import * as React from "react";
import { refHref } from "@/agent/harness/workspace/ref-deep-link";
import { type TKey, useT } from "@/i18n";
import { useFindings } from "@/agent/lib/findings";
import { useOverview } from "@/agent/lib/overview";
import { usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { useAutomatorList } from "@/agent/lib/team";
import {
    deliverNotice,
    readMarker,
    useNotifyPrefs,
    writeMarker,
    advance,
    baseline,
    type Coalescer,
    coalescer,
    type Notice,
    type NotifyItem,
    type NotifyKind,
    type Places,
    summarize,
    useWorkspaces,
} from "@/window";
import { touches, useFact } from "@/lib/changes";

const COALESCE_MS = 4000;
/** 会话刚停止后仍继续拉取发现的宽限期 (发现在执行交卷时登记, 此时会话常已停止). */
const ACTIVE_GRACE_MS = 5 * 60 * 1000;

/** 订阅新发现并在前台弹轻提示或后台发系统通知; 首次拉取仅对齐本机水位不提醒. */
export function Notifier({ enabled }: { enabled: boolean }) {
    const t = useT();
    const router = useRouter();
    const prefs = useNotifyPrefs();
    const on = (kind: NotifyKind) => enabled && prefs[kind];

    const workspaces = useWorkspaces();
    const automators = useAutomatorList();
    const plugin = automators.data?.find((a) => a.plugin)?.plugin;
    const kinds = usePluginMentionKinds();

    const overview = useOverview();
    useFact("session", (f) => touches(f, "row", "round") && overview.reload(), on("finding"));
    const lastRunning = React.useRef(new Map<number, number>());
    const activeKey = React.useMemo(() => {
        const now = Date.now();
        for (const id of overview.data?.workspace.running_ids ?? []) lastRunning.current.set(id, now);
        for (const [id, at] of lastRunning.current) if (now - at > ACTIVE_GRACE_MS) lastRunning.current.delete(id);
        return [...lastRunning.current.keys()].sort((a, b) => a - b).join(",");
    }, [overview.data]);
    const activeIDs = React.useMemo(() => (activeKey ? activeKey.split(",").map(Number) : []), [activeKey]);
    const findings = useFindings(on("finding") ? plugin : undefined, activeIDs);
    useFact(
        "plugin",
        (f) => f.plugin === plugin && findings.reload(),
        on("finding") && Boolean(plugin) && activeIDs.length > 0,
    );

    // 合并延迟期间上下文可能变化, 回调内读取最新 ref
    const latest = React.useRef({ t, router, prefs, plugin, kinds, names: workspaces.data });
    latest.current = { t, router, prefs, plugin, kinds, names: workspaces.data };

    const sink = React.useRef<Coalescer | null>(null);
    React.useEffect(() => {
        const places: Places = {
            itemHref: (_kind, item) => {
                const { plugin, kinds } = latest.current;
                const code = item.ref ?? "";
                const refKind = kinds.find(
                    (k) => k.plugin === plugin && k.pattern && new RegExp(k.pattern).test(code),
                )?.kind;
                return refKind
                    ? refHref(item.workspace ?? 0, refKind, code, item.title)
                    : workspaceHref(item.workspace ?? 0);
            },
            workspaceName: (id) => latest.current.names?.find((w) => w.id === id)?.name,
        };
        const open = (notice: Notice) => latest.current.router.push(notice.target);
        const c = coalescer(COALESCE_MS, (kind, items) => {
            const { t, prefs } = latest.current;
            if (!prefs[kind]) return;
            const tr = (key: string, vars?: Record<string, string | number>) => t(key as TKey, vars);
            const notice = summarize(kind, items, tr, places);
            deliverNotice(notice, () => open(notice), t("notify.open"));
        });
        sink.current = c;
        return () => {
            c.dispose();
            sink.current = null;
        };
    }, []);

    // 首次拉取对齐跨标签页共享水位, 后续仅上报新增项
    const ready = React.useRef(new Set<NotifyKind>());
    const observe = React.useCallback((kind: NotifyKind, items: NotifyItem[]) => {
        const stored = readMarker(kind);
        if (!ready.current.has(kind)) {
            ready.current.add(kind);
            writeMarker(kind, baseline(stored, items, Date.now()));
            return;
        }
        const { fresh, next } = advance(stored ?? baseline(null, items, Date.now()), items);
        writeMarker(kind, next);
        if (fresh.length > 0) sink.current?.push(kind, fresh);
    }, []);

    // 挂载即对齐 finding 水位, 避免后续分批拉取的工作空间历史发现被误报为新增
    React.useEffect(() => {
        if (enabled) observe("finding", []);
    }, [enabled, observe]);
    React.useEffect(() => {
        if (!enabled || !findings.data) return;
        observe(
            "finding",
            findings.data.map((f) => ({
                id: `${f.workspace_id}/${f.id}`,
                title: f.title,
                at: f.created_at,
                workspace: f.workspace_id,
                ref: f.code,
            })),
        );
    }, [enabled, findings.data, observe]);

    return null;
}
