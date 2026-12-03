import { Pencil, Trash2 } from "lucide-react";
import * as React from "react";
import { WorkspaceFormDialog } from "@/agent/workspace/workspace-form";
import { Band } from "@ocellus/design";
import { ListLine, ListLineRow } from "@ocellus/design";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";

export function WorkspaceSettings({
    detail,
    onChanged,
    onDelete,
    deleteLabel,
    className,
}: {
    detail: Organization;
    onChanged: () => void;
    onDelete?: () => void;
    deleteLabel?: string;
    className?: string;
}) {
    const t = useT();
    const [showEdit, setShowEdit] = React.useState(false);

    return (
        <Band title={t("workspace.settings.title")} className={className}>
            <ListLine aria-label={t("workspace.settings.title")}>
                <ListLineRow
                    onClick={() => setShowEdit(true)}
                    chevron
                    lead={<Pencil aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />}
                    title={t("workspace.settings.edit")}
                />
                {onDelete ? (
                    <ListLineRow
                        onClick={onDelete}
                        chevron
                        lead={<Trash2 aria-hidden className="size-3.5 shrink-0 text-danger" />}
                        title={<span className="text-danger">{deleteLabel ?? t("session.action.delete")}</span>}
                    />
                ) : null}
            </ListLine>

            <WorkspaceFormDialog open={showEdit} onOpenChange={setShowEdit} workspace={detail} onSaved={onChanged} />
        </Band>
    );
}
