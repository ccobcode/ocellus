import { ArrowDown, ArrowUp, Check, Copy, Folder, FolderPlus, Star, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { BAND_ROW, Band, CategoryTag } from "@ocellus/design";
import { SkeletonLines } from "@ocellus/design";
import { ListEmpty } from "@ocellus/design";
import { ListLine, ListLineAction, ListLineRow } from "@ocellus/design";
import { CopiedStatus, useCopied } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { chooseWorkspaceDirs, DirectoryPicker, useWorkspaceDirectory } from "@/editor";
import { useT } from "@/i18n";

/** 工作空间目录管理段: 首项为默认工作目录, 支持排序, 复制与增删. */
export function DirectoryBand({ workspaceID }: { workspaceID: number }) {
    const t = useT();
    const dir = useWorkspaceDirectory(workspaceID);
    const [picking, setPicking] = React.useState(false);
    const [saving, setSaving] = React.useState(false);
    const paths = dir.data?.paths ?? [];
    const save = async (next: string[]) => {
        setSaving(true);
        const why = await chooseWorkspaceDirs(workspaceID, next);
        setSaving(false);
        if (why) toast.error(t("workspace.dir.saveFailed"), { description: why });
    };
    const move = (i: number, by: number) => {
        const next = paths.slice();
        [next[i], next[i + by]] = [next[i + by], next[i]];
        void save(next);
    };
    const { copied, copy: copyPath } = useCopied();
    return (
        <div className={BAND_ROW}>
            <CopiedStatus copied={copied !== null} />
            <Band
                title={t("workspace.dir.title")}
                actions={
                    dir.data ? (
                        <Button
                            type="button"
                            variant="outline"
                            size="xs"
                            disabled={saving}
                            onClick={() => setPicking(true)}
                        >
                            <FolderPlus className="size-3.5" />
                            {t("workspace.dir.add")}
                        </Button>
                    ) : null
                }
                className="@5xl:col-span-9"
            >
                {dir.error && !dir.data ? (
                    <ListEmpty kind="error" size="sm" message={dir.error} onRetry={dir.reload} />
                ) : !dir.data ? (
                    <SkeletonLines lines={2} />
                ) : (
                    <div className="flex flex-col gap-2">
                        <ListLine>
                            {paths.map((path, i) => (
                                <ListLineRow
                                    key={path}
                                    disabled={saving}
                                    onClick={() => void copyPath(path)}
                                    hint={t("workspace.dir.copy")}
                                    lead={<Folder aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />}
                                    title={
                                        <code className="block break-all font-mono text-sm font-normal select-text">
                                            {path}
                                        </code>
                                    }
                                    meta={
                                        i === 0 ? (
                                            <CategoryTag icon={Star}>{t("workspace.templates.default")}</CategoryTag>
                                        ) : undefined
                                    }
                                    actions={
                                        <>
                                            <ListLineAction
                                                icon={copied === path ? Check : Copy}
                                                label={t("workspace.dir.copy")}
                                                onClick={() => void copyPath(path)}
                                            />
                                            {i > 0 ? (
                                                <ListLineAction
                                                    icon={ArrowUp}
                                                    label={t("workspace.dir.up")}
                                                    disabled={saving}
                                                    onClick={() => move(i, -1)}
                                                />
                                            ) : null}
                                            {i < paths.length - 1 ? (
                                                <ListLineAction
                                                    icon={ArrowDown}
                                                    label={t("workspace.dir.down")}
                                                    disabled={saving}
                                                    onClick={() => move(i, 1)}
                                                />
                                            ) : null}
                                            {paths.length > 1 ? (
                                                <ListLineAction
                                                    icon={X}
                                                    label={t("workspace.dir.remove")}
                                                    danger
                                                    disabled={saving}
                                                    onClick={() => void save(paths.filter((p) => p !== path))}
                                                />
                                            ) : null}
                                        </>
                                    }
                                />
                            ))}
                        </ListLine>
                        <div className="flex flex-col gap-0.5 text-xs text-muted-foreground">
                            <p>{dir.data.chosen ? t("workspace.dir.chosen") : t("workspace.dir.runtime")}</p>
                            <p>{t("workspace.dir.order")}</p>
                        </div>
                        {dir.data.chosen && !dir.data.exists ? (
                            <p className="text-xs text-warning">{t("workspace.dir.missing")}</p>
                        ) : null}
                    </div>
                )}
            </Band>
            <DirectoryPicker
                open={picking}
                onOpenChange={setPicking}
                start={paths[0] ?? ""}
                onPick={(path) => {
                    setPicking(false);
                    void save([...paths, path]);
                }}
            />
        </div>
    );
}
