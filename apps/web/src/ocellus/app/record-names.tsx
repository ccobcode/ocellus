import { SessionName } from "@/agent";
import { useT } from "@/i18n";
import { resourceLabel } from "@/ocellus/app/pages/resources";
import { hostPort } from "@/ocellus/components/asset-kit";
import { type Survey, useResource, useSurveyDetail } from "@/ocellus/lib/client";

// 详情页里指向另一条记录的名称，读取到之前与记录已删除时显示编号；列表的名称由后端随行带出。

/** 测绘以目标主机命名。 */
export function SurveyName({ id }: { id: number }) {
    const s = useSurveyDetail(id).data?.survey;
    return <span title={`#${id}`}>{s ? (s.port ? hostPort(s.host, s.port) : s.host) : `#${id}`}</span>;
}

export function ResourceName({ id }: { id: number }) {
    const c = useResource(id).data;
    return <span title={`#${id}`}>{c ? resourceLabel(c) : `#${id}`}</span>;
}

/** 测绘的发起方：会话显示会话名，用户显示用户名。 */
export function SurveyCreator({ survey }: { survey: Survey }) {
    const t = useT();
    if (survey.created_by_kind === "session") return <SessionName id={Number(survey.created_by_id)} />;
    return <>{t("surveys.createdBy.user", { id: survey.created_by_id })}</>;
}
