import { toast } from "sonner";
import type { T } from "@/i18n";
import type { Outcome } from "@/lib/use-list";

type Write = () => Promise<Outcome<unknown>>;

/** 直接执行可逆写操作并在成功提示中附带撤销动作; 失败时弹出错误提示. */
export function saveWithUndo(t: T, save: Write, undo: Write, done: string) {
    const failed = (res: Outcome<unknown>) => {
        if (!res.ok) toast.error(res.message);
        return !res.ok;
    };
    void save().then((res) => {
        if (failed(res)) return;
        toast.success(done, {
            action: { label: t("common.undo"), onClick: () => void undo().then(failed) },
        });
    });
}
