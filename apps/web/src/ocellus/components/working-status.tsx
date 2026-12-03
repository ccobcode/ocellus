import { ClosedEye, LiveEye } from "@ocellus/design";
import * as React from "react";
import { useSessions } from "@/agent/lib/client";
import { useT } from "@/i18n";
import { useOrganizationActivity } from "@/ocellus/lib/client";

export interface OrganizationWork {
    working: boolean;
    lastActivity?: string;
}

/** 汇总各组织工作状态 (存在运行中顶层会话或运行中测绘/探针作业视为工作中) 与最近活动时间. */
export function useOrganizationWork() {
    const running = useSessions({ top_level: true, status: ["running"], limit: 500 });
    const activity = useOrganizationActivity();
    const byOrganization = React.useMemo(() => {
        const map = new Map<number, OrganizationWork>();
        for (const a of activity.data ?? [])
            map.set(a.organization_id, { working: a.running_jobs > 0, lastActivity: a.last_activity_at });
        for (const s of running.data?.items ?? [])
            map.set(s.workspace_id, { ...map.get(s.workspace_id), working: true });
        return map;
    }, [running.data, activity.data]);
    const reloadRunning = running.reload;
    const reloadActivity = activity.reload;
    const reload = React.useCallback(() => {
        reloadRunning();
        reloadActivity();
    }, [reloadRunning, reloadActivity]);
    return { byOrganization, loading: running.loading || activity.loading, reload };
}

export function WorkingStatus({ working }: { working: boolean }) {
    const t = useT();
    return working ? (
        <span data-working-status="working" className="inline-flex items-center gap-1.5 text-xs text-foreground">
            <LiveEye size={14} />
            {t("organizations.status.working")}
        </span>
    ) : (
        <span data-working-status="idle" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <ClosedEye className="size-3.5" />
            {t("organizations.status.idle")}
        </span>
    );
}
