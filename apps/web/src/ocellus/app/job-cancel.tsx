import { ConfirmDialog } from "@ocellus/design";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { cancelProbe, cancelSurvey } from "@/ocellus/lib/client";

export interface JobToCancel {
    kind: "survey" | "probe";
    id: number;
    label: string;
}

/** 取消排队或运行中测绘/探针作业的确认对话框。 */
export function CancelJobDialog({ job, onClose }: { job: JobToCancel | null; onClose: () => void }) {
    const t = useT();
    const survey = job?.kind === "survey";
    return (
        <ConfirmDialog
            open={job !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t(survey ? "surveys.cancel.title" : "probes.cancel.title")}
            confirmText={t(survey ? "surveys.cancel.action" : "probes.cancel.action")}
            onConfirm={async () => {
                if (!job) return false;
                const res = await (job.kind === "survey" ? cancelSurvey(job.id) : cancelProbe(job.id));
                if (!res.ok) return res.message;
                toast.success(t(survey ? "surveys.cancel.done" : "probes.cancel.done", { target: job.label }));
                return undefined;
            }}
        >
            {job ? t(survey ? "surveys.cancel.desc" : "probes.cancel.desc", { target: job.label }) : null}
        </ConfirmDialog>
    );
}
