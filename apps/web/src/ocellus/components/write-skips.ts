import { toast } from "sonner";
import type { useT } from "@/i18n";
import { skipReason, type WriteSkip } from "@/ocellus/lib/client";

/** 提示写入时被组织闸门略过的引用与原因. */
export function warnSkipped(t: ReturnType<typeof useT>, skipped: readonly WriteSkip[] | null | undefined) {
    if (!skipped?.length) return;
    toast.warning(t("write.skipped", { count: skipped.length }), {
        description: skipped.map((s) => `${s.ref}: ${skipReason(s)}`).join("\n"),
    });
}
