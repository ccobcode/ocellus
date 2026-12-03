import { sessionHref } from "@/lib/console";
import { FailureBanner, NoticeRow } from "@/agent/harness/workspace/failure-banner";
import { roleLabel } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { useWorkspaceDirectory } from "@/editor";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";

/** 工作空间运行态告警: 所选目录缺失提示与失败团队会话一键重试横幅. */
export function WorkspaceAlerts({
    detail,
    sessions,
    teamSessions = [],
    onChanged,
}: {
    detail: Organization;
    sessions: AgentSession[];
    teamSessions?: AgentSession[];
    onChanged: () => void;
}) {
    const t = useT();
    const bg = teamSessions.length > 0 ? teamSessions : sessions.filter((s) => s.team_id != null || s.automator_id);
    const failed = bg.filter((s) => s.retry_plan || s.errored_at || s.attention === "failed");
    const directory = useWorkspaceDirectory(detail.id).data;
    const missingDir = Boolean(directory?.chosen && !directory.exists);
    if (!missingDir && failed.length === 0) return null;

    return (
        <div className="flex min-w-0 flex-col gap-3">
            {missingDir && directory ? (
                <NoticeRow tone="warning">
                    <b className="font-semibold">{t("overview.dirMissing")}</b>{" "}
                    <span className="font-mono [overflow-wrap:anywhere]">{directory.path}</span>
                </NoticeRow>
            ) : null}
            {failed.map((s) => (
                <div key={s.id} className="empty:hidden">
                    <FailureBanner
                        session={s}
                        onRetried={onChanged}
                        label={
                            s.team_name
                                ? t("failure.teamMember", { team: s.team_name, role: roleLabel(s.role) })
                                : roleLabel(s.role)
                        }
                        href={sessionHref(s.id, detail.id)}
                    />
                </div>
            ))}
        </div>
    );
}
