export type DesignLocale = "en" | "zh-CN";

export type DesignVars = Record<string, string | number>;
export type DesignT = { bivarianceHack(key: string, vars?: DesignVars): string }["bivarianceHack"];

const EN: Record<string, string> = {
    "app.brand": "Ocellus",
    "common.back": "Back",
    "common.back.label": "Go back",
    "common.cancel": "Cancel",
    "common.close": "Close",
    "common.fresh": "New",
    "common.labelSeparator": ": ",
    "common.listSeparator": ", ",
    "common.loading": "Loading",
    "common.more": "More",
    "common.refresh": "Refresh",
    "common.retry": "Retry",
    "confirm.delete": "Delete",
    "confirm.retry": "Retry {action}",
    "copy.done": "Copied",
    "copy.failed": "Copy failed",
    "copy.label": "Copy",
    "code.copy": "Copy code",
    "code.expandRest": "Show {count} more lines",
    "code.truncated": "Truncated at {lines} lines",
    "dialog.hint": "{key} to submit",
    "filter.all": "All",
    "filter.allOf": "All {label}",
    "filter.clear": "Clear search",
    "filter.noMatch": "No matches",
    "filter.pick": "Select {label}",
    "filter.searchOf": "Search {label}",
    "filter.searching": "Searching",
    "filter.toggle": "Filters",
    "fold.collapse": "Collapse",
    "fold.expand": "Expand ({count} lines)",
    "form.save": "Save",
    "list.error.inline": "Failed to load: {message}",
    "list.error.title": "Failed to load",
    "list.filtered.clear": "Clear filters",
    "list.filtered.query": 'No results for "{query}"',
    "list.filtered.title": "No matching items",
    "list.missing": "{noun} not found",
    "list.never": "No {noun} yet",
    "markdown.image": "[Image: {alt}]",
    "markdown.table": "Table",
    "markdown.untitled": "untitled",
    "notify.close": "Dismiss notification",
    "pagination.label": "Pagination",
    "pagination.next": "Next page",
    "pagination.pageSize": "Rows per page",
    "pagination.perPage": "{count} / page",
    "pagination.prev": "Previous page",
    "pagination.range": "({from}-{to})",
    "pagination.total": "{total} total",
    "settings.notifications": "Notifications",
    "severity.critical": "Critical",
    "severity.high": "High",
    "severity.info": "Info",
    "severity.low": "Low",
    "severity.medium": "Medium",
    "severity.title": "Severity: {level}",
    "source.builtin": "Built-in",
    "source.external": "External",
    "source.plugin": "Plugin",
    "source.user": "Custom",
    "status.disabled": "Disabled",
    "status.enabled": "Enabled",
    "status.word.done": "Done",
    "status.word.fail": "Failed",
    "status.word.idle": "Idle",
    "status.word.pause": "Paused",
    "status.word.run": "Running",
    "status.word.stop": "Stopped",
    "status.word.todo": "Pending",
    "time.ago.days": "{count}d ago",
    "time.ago.hours": "{count}h ago",
    "time.ago.minutes": "{count}m ago",
    "time.ago.months": "{count}mo ago",
    "time.ago.seconds": "{count}s ago",
    "time.ago.years": "{count}y ago",
    "time.justNow": "just now",
    "time.short.days": "{count}d",
    "time.short.hours": "{count}h",
    "time.short.milliseconds": "{count}ms",
    "time.short.minutes": "{count}m",
    "time.short.months": "{count}mo",
    "time.short.now": "now",
    "time.short.seconds": "{count}s",
    "time.short.years": "{count}y",
};

const ZH_CN: Record<string, string> = {
    "app.brand": "Ocellus",
    "common.back": "返回",
    "common.back.label": "返回上一页",
    "common.cancel": "取消",
    "common.close": "关闭",
    "common.fresh": "新到",
    "common.labelSeparator": "：",
    "common.listSeparator": "、",
    "common.more": "更多",
    "common.loading": "加载中",
    "common.refresh": "刷新",
    "common.retry": "重试",
    "confirm.delete": "删除",
    "confirm.retry": "重试 {action}",
    "copy.done": "已复制",
    "copy.failed": "无法复制",
    "copy.label": "复制",
    "code.copy": "复制代码",
    "code.expandRest": "展开其余 {count} 行",
    "code.truncated": "已截断，最多显示 {lines} 行",
    "dialog.hint": "{key} 提交",
    "filter.all": "全部",
    "filter.allOf": "全部 {label}",
    "filter.clear": "清除搜索",
    "filter.noMatch": "没有匹配项",
    "filter.pick": "选择 {label}",
    "filter.searchOf": "搜索 {label}",
    "filter.searching": "正在搜索",
    "filter.toggle": "筛选",
    "fold.collapse": "收起",
    "fold.expand": "展开（{count} 行）",
    "form.save": "保存",
    "list.error.inline": "加载失败：{message}",
    "list.error.title": "加载失败",
    "list.filtered.clear": "清除筛选",
    "list.filtered.query": '未找到与"{query}"匹配的项',
    "list.filtered.title": "没有匹配项",
    "list.missing": "{noun} 不存在",
    "list.never": "还没有 {noun}",
    "markdown.image": "[图片：{alt}]",
    "markdown.table": "表格",
    "markdown.untitled": "未命名",
    "notify.close": "关闭通知",
    "pagination.label": "分页",
    "pagination.next": "下一页",
    "pagination.pageSize": "每页条数",
    "pagination.perPage": "{count} 条/页",
    "pagination.prev": "上一页",
    "pagination.range": "({from}-{to})",
    "pagination.total": "共 {total} 条",
    "settings.notifications": "通知",
    "severity.critical": "严重",
    "severity.high": "高危",
    "severity.info": "信息",
    "severity.low": "低危",
    "severity.medium": "中危",
    "severity.title": "严重度：{level}",
    "source.builtin": "内置",
    "source.external": "外部",
    "source.plugin": "插件",
    "source.user": "自定义",
    "status.disabled": "已停用",
    "status.enabled": "已启用",
    "status.word.done": "完成",
    "status.word.fail": "失败",
    "status.word.idle": "空闲",
    "status.word.pause": "暂停",
    "status.word.run": "运行中",
    "status.word.stop": "已停止",
    "status.word.todo": "待开始",
    "time.ago.days": "{count} 天前",
    "time.ago.hours": "{count} 小时前",
    "time.ago.minutes": "{count} 分钟前",
    "time.ago.months": "{count} 个月前",
    "time.ago.seconds": "{count} 秒前",
    "time.ago.years": "{count} 年前",
    "time.justNow": "刚刚",
    "time.short.days": "{count} 天",
    "time.short.hours": "{count} 小时",
    "time.short.milliseconds": "{count} 毫秒",
    "time.short.minutes": "{count} 分钟",
    "time.short.months": "{count} 个月",
    "time.short.now": "刚刚",
    "time.short.seconds": "{count} 秒",
    "time.short.years": "{count} 年",
};

const DICTS: Record<DesignLocale, Record<string, string>> = {
    en: EN,
    "zh-CN": ZH_CN,
};

const FILL = /((?<=\p{Script=Han}) )?\{(\w+)\}( (?=\p{Script=Han}))?/gu;
const HAN_START = /^\p{Script=Han}/u;
const HAN_END = /\p{Script=Han}$/u;

/** 填 {name}：填进来的一侧也是汉字时，收掉它与汉字之间的空格（同控制台 i18n/translate.ts）。 */
export function formatDesignMessage(template: string, vars?: DesignVars): string {
    if (!vars) return template;
    return template.replace(FILL, (whole, before = "", name: string, after = "") => {
        if (vars[name] === undefined) return whole;
        const value = String(vars[name]);
        return (HAN_START.test(value) ? "" : before) + value + (HAN_END.test(value) ? "" : after);
    });
}

export function translateDesign(locale: DesignLocale, key: string, vars?: DesignVars): string {
    const dict = DICTS[locale] ?? EN;
    const raw = dict[key] ?? EN[key] ?? key;
    return formatDesignMessage(raw, vars);
}

export function sentence(text: string): string {
    return text ? text[0].toUpperCase() + text.slice(1) : text;
}

/** 空值占位：表格，事实与格式化函数的缺省值统一用它。 */
export const EMPTY_TEXT = "—";

const pad = (n: number) => String(n).padStart(2, "0");

export function formatTime(val?: string | null): string {
    if (!val) return EMPTY_TEXT;
    const d = new Date(val);
    if (Number.isNaN(d.getTime()) || d.getFullYear() < 1970) return EMPTY_TEXT;
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatClock(locale: DesignLocale, val?: string | null, seconds = false): string {
    const d = new Date(val ?? "");
    if (!val || Number.isNaN(d.getTime())) return EMPTY_TEXT;
    const today = d.toDateString() === new Date().toDateString();
    return d.toLocaleString(locale === "en" ? "en-US" : "zh-CN", {
        ...(today ? {} : { month: "short", day: "numeric" }),
        hour: "2-digit",
        minute: "2-digit",
        ...(seconds ? { second: "2-digit" } : {}),
        hourCycle: "h23",
    });
}

const tzFormat = new Intl.DateTimeFormat("en", { timeZoneName: "shortOffset" });

function tzOffset(d: Date = new Date()): string {
    return (
        tzFormat
            .formatToParts(d)
            .find((p) => p.type === "timeZoneName")
            ?.value.replace("GMT", "UTC") ?? ""
    );
}

export function formatTimeTZ(val?: string | null): string {
    const t = formatTime(val);
    return t === EMPTY_TEXT ? t : `${t} ${tzOffset(new Date(val as string))}`;
}

const relativeUnits = [
    [60, "seconds"],
    [60, "minutes"],
    [24, "hours"],
    [30, "days"],
    [12, "months"],
    [Number.POSITIVE_INFINITY, "years"],
] as const;

function relativeStep(val: string | null | undefined, now: number) {
    if (!val) return null;
    const at = new Date(val).getTime();
    if (Number.isNaN(at)) return null;
    let diff = Math.max(0, (now - at) / 1000);
    if (diff < 45) return "now" as const;
    for (const [step, unit] of relativeUnits) {
        if (diff < step) return { count: Math.floor(diff), unit };
        diff /= step;
    }
    return "now" as const;
}

export function formatRelative(t: DesignT, val: string | null | undefined, now: number = Date.now()): string {
    const step = relativeStep(val, now);
    if (!step) return EMPTY_TEXT;
    return step === "now" ? t("time.justNow") : t(`time.ago.${step.unit}`, { count: step.count });
}

export function formatAgo(t: DesignT, val: string | null | undefined, now: number = Date.now()): string {
    const step = relativeStep(val, now);
    if (!step) return EMPTY_TEXT;
    return step === "now" ? t("time.short.now") : t(`time.short.${step.unit}`, { count: step.count });
}

export function formatCompact(n?: number | null): string {
    if (n == null) return EMPTY_TEXT;
    if (Math.abs(n) < 10_000) return n.toLocaleString("en-US");
    return new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 }).format(n);
}

export function formatNumber(n?: number | null): string {
    return n == null ? EMPTY_TEXT : n.toLocaleString("en-US");
}

export function formatBytes(n: number): string {
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
    if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(n < 10 * 1024 * 1024 ? 1 : 0)} MB`;
    return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

export function formatDuration(
    t: DesignT,
    ms: number,
    precision: "milliseconds" | "seconds" | "minutes" = "seconds",
): string {
    if (!Number.isFinite(ms)) return EMPTY_TEXT;
    if (precision === "milliseconds" && ms < 60000) {
        const count = Math.max(
            0,
            ms < 1000 ? Math.round(ms) : ms < 10000 ? Math.round(ms / 100) / 10 : Math.floor(ms / 1000),
        );
        return t(ms < 1000 ? "time.short.milliseconds" : "time.short.seconds", { count });
    }
    const seconds = Math.max(0, Math.floor(ms / 1000));
    if (precision === "minutes" && seconds < 60) return t("time.short.seconds", { count: seconds });
    const units = [
        [86400, "days"],
        [3600, "hours"],
        [60, "minutes"],
        [1, "seconds"],
    ] as const;
    const index = Math.max(
        0,
        units.findIndex(([size]) => seconds >= size),
    );
    const selected = seconds ? units.slice(index, index + 2) : [units[3]];
    return selected
        .filter(([, unit]) => precision !== "minutes" || unit !== "seconds")
        .map(([size, unit], i) => {
            const count = Math.floor((i ? seconds % selected[0][0] : seconds) / size);
            return count || i === 0 ? t(`time.short.${unit}`, { count }) : "";
        })
        .filter(Boolean)
        .join(" ");
}

const SPAN_UNITS: Record<string, string> = { milliseconds: "ms", seconds: "s", minutes: "m", hours: "h", days: "d" };

export const formatSpan = (ms: number): string =>
    formatDuration((key, vars) => `${vars?.count}${SPAN_UNITS[key.slice(key.lastIndexOf(".") + 1)]}`, ms);

/** 比例写成百分比；非零却舍入成 0，或不满却舍入成 100 时写 "<1%" / ">99%"，免得与真正的 0% 和 100% 混淆。 */
export function formatPercent(ratio: number, digits = 0): string {
    const pct = ratio * 100;
    const step = 10 ** -digits;
    if (pct > 0 && pct < step) return `<${step.toFixed(digits)}%`;
    if (pct < 100 && pct > 100 - step) return `>${(100 - step).toFixed(digits)}%`;
    return `${pct.toFixed(digits)}%`;
}
