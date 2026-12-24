import { ConfirmDialog } from "@ocellus/design";
import * as React from "react";
import { useT } from "@/i18n";
import { leaving } from "@/navigation";

/** 站内跳转会丢掉未保存的改动时先问一次；取消就留在原页，改动还在。 */
export function LeaveDialog() {
    const t = useT();
    const [go, setGo] = React.useState<(() => void) | null>(null);
    React.useEffect(() => leaving.subscribe((next) => setGo(() => next)), []);
    return (
        <ConfirmDialog
            open={go !== null}
            title={t("leave.title")}
            confirmText={t("leave.confirm")}
            onConfirm={async () => {
                go?.();
                return undefined;
            }}
            onOpenChange={(open) => !open && setGo(null)}
        >
            {t("leave.body")}
        </ConfirmDialog>
    );
}
