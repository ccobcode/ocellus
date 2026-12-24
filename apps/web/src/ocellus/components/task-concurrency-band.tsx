import { InputGroup, InputGroupAddon, InputGroupInput } from "@ocellus/design";
import { useT } from "@/i18n";
import { setWorkspaceConcurrency, useWorkspaceConcurrency } from "@/ocellus/lib/client";
import { SettingForm, SettingRow, useSettingDraft } from "@/window";

/** 未设置时的上限，与 Motive 的 maxTaskConcurrency 一致。 */
const DEFAULT_LIMIT = 12;

/** 组织工作空间的任务派发并发上限（0 表示不限，仅对后续派发生效）。 */
export function TaskConcurrencyForm({ workspaceID }: { workspaceID: number }) {
    const t = useT();
    const res = useWorkspaceConcurrency(workspaceID);
    const { form, dirty, edit, discard } = useSettingDraft({
        limit: String(res.data?.max_task_concurrency ?? DEFAULT_LIMIT),
    });
    if (!res.data) return null;
    return (
        <SettingForm
            className="border-border-subtle first:border-t-0"
            dirty={dirty}
            canSave={form.limit !== ""}
            onDiscard={discard}
            onSave={async () => {
                const out = await setWorkspaceConcurrency(workspaceID, Number(form.limit));
                return out.ok ? undefined : out.message;
            }}
        >
            <SettingRow
                label={t("organization.concurrency.title")}
                hint={t("organization.concurrency.hint", { count: DEFAULT_LIMIT })}
            >
                <InputGroup data-task-concurrency="">
                    <InputGroupInput
                        inputMode="numeric"
                        value={form.limit}
                        // 去掉前导零：007 与 7 是同一个上限
                        onChange={(e) =>
                            edit({
                                limit: e.target.value
                                    .replace(/\D/g, "")
                                    .replace(/^0+(?=\d)/, "")
                                    .slice(0, 4),
                            })
                        }
                        aria-label={t("organization.concurrency.title")}
                        className="tabular-nums"
                    />
                    <InputGroupAddon>
                        {t(form.limit === "0" ? "organization.concurrency.unlimited" : "organization.concurrency.unit")}
                    </InputGroupAddon>
                </InputGroup>
            </SettingRow>
        </SettingForm>
    );
}
