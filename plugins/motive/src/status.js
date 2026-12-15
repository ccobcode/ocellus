// 黑板节点统一状态表 (en / zh-CN 与色调, 对齐宿主: live 陶土, warning 琥珀, danger 红, success 绿, muted 灰, ink 中性).
import { EN, localeOf } from "./i18n.js";

export const STATUS = {
    // 目标
    open: { zh: "进行中", en: "In progress", tone: "ink" },
    met: { zh: "已达成", en: "Met", tone: "success" },
    abandoned: { zh: "已放弃", en: "Abandoned", tone: "muted" },
    // 任务与派发
    in_progress: { zh: "进行中", en: "In progress", tone: "live" },
    running: { zh: "进行中", en: "In progress", tone: "live" },
    paused: { zh: "已暂停", en: "Paused", tone: "muted" },
    unsynced: { zh: "待宿主建立", en: "Waiting for the host", tone: "ink" },
    ready: { zh: "待执行", en: "Ready", tone: "ink" },
    completed: { zh: "完成", en: "Done", tone: "success" },
    succeeded: { zh: "完成", en: "Done", tone: "success" },
    failed: { zh: "失败", en: "Failed", tone: "danger" },
    // 知识库, 资源与假设
    valid: { zh: "有效", en: "Valid", tone: "ink" },
    invalid: { zh: "无效", en: "Invalid", tone: "muted" },
    superseded: { zh: "已取代", en: "Superseded", tone: "muted" },
    undetermined: { zh: "无法确定", en: "Undetermined", tone: "ink" },
    // 目标审查的建议
    continue: { zh: "建议继续", en: "Continue advised", tone: "ink" },
    abandon: { zh: "建议放弃", en: "Abandon advised", tone: "warning" },
    uncertain: { zh: "无法判断", en: "Cannot tell", tone: "muted" },
    // 主机与资产 (归属组织)
    active: { zh: "在册", en: "Active", tone: "ink" },
    // 漏洞 (对齐 Ocellus 漏洞生命周期)
    draft: { zh: "草稿", en: "Draft", tone: "warning" },
    confirmed: { zh: "已确认", en: "Confirmed", tone: "danger" },
    dispatched: { zh: "已派发", en: "Dispatched", tone: "ink" },
    retesting: { zh: "复测中", en: "Retesting", tone: "live" },
    fixed: { zh: "已修复", en: "Fixed", tone: "success" },
    accepted: { zh: "已接受", en: "Accepted", tone: "muted" },
    false_positive: { zh: "误报", en: "False positive", tone: "muted" },
};

/** 节点类型专属色调覆写 (假设证伪用 danger). */
const KIND_TONE = { hypothesis: { invalid: "danger" } };

export function statusText(state, locale) {
    const status = STATUS[state];
    if (!status) return state ?? "";
    return localeOf(locale) === EN ? status.en : status.zh;
}

export const statusTone = (state, kind) => KIND_TONE[kind]?.[state] ?? STATUS[state]?.tone ?? "ink";
