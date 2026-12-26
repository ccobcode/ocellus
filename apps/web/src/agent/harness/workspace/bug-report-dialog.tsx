import { useRouter } from "@/navigation";
import * as React from "react";
import { sessionName } from "@/agent/lib/meta";
import { toast } from "sonner";
import { ChoiceGroup, Field, FormDialog, Input, Textarea } from "@ocellus/design";
import { reportBug } from "@/agent/lib/client";
import type { AgentBugReport, AgentSession } from "@/agent/lib/types";
import { type TKey, useT } from "@/i18n";

type Category = AgentBugReport["category"];

const CATEGORIES: { value: Category; label: TKey; hint: TKey }[] = [
    { value: "behavior", label: "bug.behavior", hint: "bug.behavior.hint" },
    { value: "product", label: "bug.product", hint: "bug.product.hint" },
];

const EMPTY = { category: "behavior" as Category, title: "", what_happened: "", repro: "" };

/** 会话问题反馈弹窗：仅提交成功清空草稿，切换会话时由调用方经 key 重置。 */
export function BugReportDialog({
    session,
    open,
    onOpenChange,
}: {
    session: AgentSession;
    open: boolean;
    onOpenChange: (open: boolean) => void;
}) {
    const t = useT();
    const router = useRouter();
    const [form, setForm] = React.useState(EMPTY);

    const submit = async () => {
        const res = await reportBug(session.id, form);
        if (!res.ok) return res.message;
        const report = res.data?.report;
        if (res.data && !res.data.created) {
            return t("bug.duplicate", { id: report ? ` #${report.id}` : "" });
        }
        setForm(EMPTY);
        toast.success(report ? t("bug.recordedNumbered", { id: report.id }) : t("bug.recorded"), {
            action: { label: t("bug.view"), onClick: () => router.push("/settings/bug-reports") },
        });
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("bug.title")}
            description={sessionName(t, session)}
            submitText={t("bug.submit")}
            canSubmit={Boolean(form.title.trim() && form.what_happened.trim())}
            onSubmit={submit}
        >
            <p className="text-xs text-muted-foreground">{t("bug.intro")}</p>
            <Field label={t("bug.category")}>
                <ChoiceGroup
                    layout="list"
                    value={form.category}
                    onChange={(category) => setForm({ ...form, category })}
                    ariaLabel={t("bug.category.aria")}
                    options={CATEGORIES.map((c) => ({ value: c.value, label: t(c.label), description: t(c.hint) }))}
                />
            </Field>
            <Field label={t("bug.summary")} htmlFor="bug-title" required>
                <Input
                    id="bug-title"
                    value={form.title}
                    maxLength={200}
                    autoFocus
                    onChange={(e) => setForm({ ...form, title: e.target.value })}
                    placeholder={t("bug.summary.placeholder")}
                />
            </Field>
            <Field label={t("bug.what")} htmlFor="bug-what" required>
                <Textarea
                    id="bug-what"
                    rows={4}
                    maxLength={4000}
                    value={form.what_happened}
                    onChange={(e) => setForm({ ...form, what_happened: e.target.value })}
                    placeholder={t("bug.what.placeholder")}
                />
            </Field>
            <Field label={t("bug.repro")} htmlFor="bug-repro">
                <Textarea
                    id="bug-repro"
                    rows={2}
                    maxLength={4000}
                    value={form.repro}
                    onChange={(e) => setForm({ ...form, repro: e.target.value })}
                    placeholder={t("bug.repro.placeholder")}
                />
            </Field>
        </FormDialog>
    );
}
