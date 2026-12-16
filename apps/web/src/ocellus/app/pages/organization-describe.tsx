import { Button, cn, FormDialog, Textarea } from "@ocellus/design";
import { Loader2, RefreshCw } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { draftOrganizationDescription, saveOrganizationDescription } from "@/ocellus/lib/client";

/** AI 拟组织说明: 打开即拟一稿, 可修改或重新生成, 点保存才写入组织说明. 正文高度固定, 拟稿, 出错与就绪时弹窗不变形. */
export function OrganizationDescribeDialog({
    organization,
    onClose,
    onSaved,
}: {
    organization: Organization | null;
    onClose: () => void;
    onSaved?: () => void;
}) {
    const t = useT();
    const id = organization?.id ?? 0;
    const [text, setText] = React.useState("");
    const [drafting, setDrafting] = React.useState(false);
    const [error, setError] = React.useState("");
    // 只认最后一次拟稿的结果: 关闭弹窗或重新生成后, 先前在途的回复作废
    const latest = React.useRef(0);
    const area = React.useRef<HTMLTextAreaElement>(null);

    const draft = React.useCallback(async () => {
        if (!id) return;
        const run = ++latest.current;
        setDrafting(true);
        setError("");
        const res = await draftOrganizationDescription(id);
        if (run !== latest.current) return;
        setDrafting(false);
        if (res.ok) setText(res.data?.description ?? "");
        else setError(res.message);
    }, [id]);

    React.useEffect(() => {
        setText("");
        void draft();
        return () => {
            latest.current++;
        };
    }, [draft]);

    // 拟稿结束 (成稿或出错) 时把焦点交给文本框, 可以直接修改或手写
    React.useEffect(() => {
        if (!drafting) area.current?.focus();
    }, [drafting]);

    const submit = async () => {
        const res = await saveOrganizationDescription(id, text.trim());
        if (!res.ok) return res.message;
        onSaved?.();
    };

    return (
        <FormDialog
            open={organization !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t("organization.describe.title")}
            description={t("organization.describe.desc", { organization: organization?.name ?? "" })}
            submitText={t("organization.describe.save")}
            canSubmit={!drafting && text.trim() !== ""}
            resetKey={id}
            onSubmit={submit}
        >
            <Textarea
                ref={area}
                aria-label={t("organization.describe.title")}
                data-organization-describe-text=""
                className="h-36 resize-none"
                value={text}
                disabled={drafting}
                onChange={(e) => setText(e.target.value)}
            />
            <div className="flex h-7 min-w-0 items-center justify-between gap-3">
                <p
                    role={error ? "alert" : undefined}
                    title={error || undefined}
                    className={cn(
                        "flex min-w-0 items-center gap-1.5 truncate text-xs",
                        error ? "text-destructive" : "text-muted-foreground",
                    )}
                >
                    {drafting ? <Loader2 className="size-3 shrink-0 animate-spin" aria-hidden /> : null}
                    <span className="truncate">
                        {drafting ? t("organization.describe.drafting") : error || t("organization.describe.hint")}
                    </span>
                </p>
                <Button type="button" variant="ghost" size="xs" disabled={drafting} onClick={() => void draft()}>
                    <RefreshCw />
                    {t("organization.describe.again")}
                </Button>
            </div>
        </FormDialog>
    );
}
