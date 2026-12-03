// 黑板节点统一状态表 (en / zh-CN 与色调, 对齐宿主: live 陶土, warning 琥珀, danger 红, success 绿, muted 灰, ink 中性).
import { EN, localeOf } from "./i18n.js";

export const STATUS = {
    // 目标
    open: { zh: "进行中", en: "In progress", tone: "ink" },
    met: { zh: "达成", en: "Met", tone: "success" },
    abandoned: { zh: "放弃", en: "Abandoned", tone: "muted" },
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
};

/** 节点类型专属色调覆写 (假设证伪用 danger, 发现误报用 muted). */
const KIND_TONE = { hypothesis: { invalid: "danger" }, finding: { false_positive: "muted" } };

export function statusText(state, locale) {
    const status = STATUS[state];
    if (!status) return state ?? "";
    return localeOf(locale) === EN ? status.en : status.zh;
}

export const statusTone = (state, kind) => KIND_TONE[kind]?.[state] ?? STATUS[state]?.tone ?? "ink";
