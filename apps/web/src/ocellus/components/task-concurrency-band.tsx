import { Band, Button, Input } from "@ocellus/design";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { setWorkspaceConcurrency, useWorkspaceConcurrency } from "@/ocellus/lib/client";

/** 组织工作空间的任务派发并发上限 (0 表示不限, 仅对后续派发生效). */
export function TaskConcurrencyBand({ workspaceID }: { workspaceID: number }) {
    const t = useT();
    const res = useWorkspaceConcurrency(workspaceID);
    const [draft, setDraft] = React.useState<number | null>(null);
    const [saving, setSaving] = React.useState(false);

    const current = res.data?.max_task_concurrency ?? 12;
    // biome-ignore lint/correctness/useExhaustiveDependencies: 服务端值变了才丢草稿
    React.useEffect(() => setDraft(null), [current]);

    if (!res.data && res.loading) return null;
    if (!res.data) return null;

    const shown = draft ?? current;
    const dirty = draft !== null && draft !== current;

    const save = async () => {
        if (saving) return;
        setSaving(true);
        const out = await setWorkspaceConcurrency(workspaceID, shown);
        setSaving(false);
        if (!out.ok) {
            toast.error(out.message);
            return;
        }
        setDraft(null);
        toast.success(t("organization.concurrency.saved"));
    };

    return (
        <Band title={t("organization.concurrency.title")}>
            <div className="flex flex-wrap items-center gap-3">
                <Input
                    type="number"
                    min={0}
                    step={1}
                    value={shown}
                    onChange={(e) => setDraft(Math.max(0, Math.floor(Number(e.target.value) || 0)))}
                    className="w-24 font-mono"
                    aria-label={t("organization.concurrency.title")}
                />
                <span className="text-xs text-muted-foreground">
                    {shown > 0 ? t("organization.concurrency.hint") : t("organization.concurrency.unlimited")}
                </span>
                <Button type="button" size="sm" disabled={!dirty || saving} busy={saving} onClick={() => void save()}>
                    {t("organization.concurrency.save")}
                </Button>
            </div>
        </Band>
    );
}
