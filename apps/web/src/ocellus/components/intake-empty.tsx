import { Button, EmptyState, ListEmpty } from "@ocellus/design";
import { CircleCheck, FilePlus2 } from "lucide-react";
import { useT } from "@/i18n";

/**
 * 录入台账的空状态. 默认筛选 "待处理" 下全部录入都已处理是正常的清空, 写成 "没有待处理的录入"
 * 并给出查看全部, 不当作 "筛选无结果"; 用户自己改过筛选或搜索时才是筛选无结果.
 */
export function IntakeEmpty({
    total,
    open,
    query,
    filterLabel,
    noun,
    hint,
    onShowAll,
}: {
    /** 不分状态的录入总数 (按当前搜索统计). */
    total: number;
    /** 当前是默认的 "待处理" 筛选. */
    open: boolean;
    query: string;
    filterLabel: string;
    noun: string;
    hint: string;
    /** 切到 "全部" 并清空搜索. */
    onShowAll: () => void;
}) {
    const t = useT();
    if (total === 0 && !query.trim()) return <ListEmpty kind="never" icon={FilePlus2} noun={noun} hint={hint} />;
    if (open && !query.trim())
        return (
            <EmptyState icon={CircleCheck} title={t("intake.settled", { noun })}>
                <Button variant="secondary" size="sm" onClick={onShowAll}>
                    {t("intake.showAll")}
                </Button>
            </EmptyState>
        );
    return <ListEmpty kind="filtered" query={query.trim() || filterLabel} onClear={onShowAll} />;
}
