import { Play, Puzzle, RotateCw, Trash2, Upload } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { installPlugin, type PluginState, pluginAction, uninstallPlugin, usePlugins } from "@/agent/lib/client";
import { SourceTag, type Status, StatusBadge } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { ListEmpty } from "@ocellus/design";
import { ListLine, ListLineAction, ListLineDetails, ListLineRow } from "@ocellus/design";
import { HeaderAction } from "@ocellus/design";
import { CardRowsSkeleton } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { type MessageKey, useT } from "@/i18n";
import { SettingsActions } from "../settings-layout";

/** 异常状态插件不自动重启, 需手动重载. */
const STATE: Record<PluginState, { label: MessageKey; status: Status }> = {
    running: { label: "settings.plugins.state.running", status: "done" },
    disabled: { label: "settings.plugins.disabled", status: "stop" },
    failed: { label: "settings.plugins.state.failed", status: "fail" },
    exited: { label: "settings.plugins.state.exited", status: "fail" },
    stuck: { label: "settings.plugins.state.stuck", status: "pause" },
};

export default function PluginsPage() {
    const t = useT();
    const plugins = usePlugins();
    const [disabling, setDisabling] = React.useState<string | null>(null);
    const [uninstalling, setUninstalling] = React.useState<string | null>(null);
    const [installing, setInstalling] = React.useState(false);
    const fileRef = React.useRef<HTMLInputElement>(null);
    const list = plugins.data ?? [];

    const onFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0];
        e.target.value = ""; // 允许再次选同一个文件
        if (!file) return;
        setInstalling(true);
        const res = await installPlugin(file);
        setInstalling(false);
        if (!res.ok) return toast.error(res.message);
        plugins.reload();
    };

    const act = async (id: string, action: "enable" | "reload") => {
        const res = await pluginAction(id, action);
        if (!res.ok) return toast.error(res.message);
        // 重载无列表状态变化, 额外提示完成
        if (action === "reload") toast.success(t("settings.plugins.reloaded"));
        plugins.reload();
    };

    return (
        <section>
            <SettingsActions
                refresh={plugins}
                create={
                    <HeaderAction
                        icon={Upload}
                        primary
                        busy={installing}
                        title={t("settings.plugins.note")}
                        onClick={() => fileRef.current?.click()}
                    >
                        {t("settings.plugins.install")}
                    </HeaderAction>
                }
            />
            <input ref={fileRef} type="file" accept=".js" className="hidden" onChange={onFile} />
            {plugins.error && list.length === 0 ? (
                <ListEmpty kind="error" message={plugins.error} onRetry={plugins.reload} />
            ) : plugins.loading && list.length === 0 ? (
                <CardRowsSkeleton rows={2} />
            ) : list.length === 0 ? (
                <ListEmpty kind="never" icon={Puzzle} noun={t("settings.plugins.nouns")} />
            ) : (
                <ListLine topBorder>
                    {list.map((p) => {
                        const disabled = p.state === "disabled";
                        const state = STATE[p.state] ?? STATE.failed;
                        return (
                            <ListLineRow
                                key={p.id}
                                hideActionsWhenOpen
                                title={
                                    <span className="flex flex-wrap items-baseline gap-2">
                                        <span className="font-mono select-text">{p.id}</span>
                                        {p.version ? (
                                            <span className="text-xs font-normal text-subtle-foreground">
                                                v{p.version}
                                            </span>
                                        ) : null}
                                        {p.removable ? null : <SourceTag source="builtin" />}
                                    </span>
                                }
                                sub={
                                    p.error ? (
                                        <span className="truncate font-mono text-xs text-danger select-text">
                                            {p.error}
                                        </span>
                                    ) : p.description ? (
                                        <span
                                            className="line-clamp-2 text-xs text-muted-foreground"
                                            title={p.description}
                                        >
                                            {p.description}
                                        </span>
                                    ) : undefined
                                }
                                meta={<StatusBadge size="sm" status={state.status} label={t(state.label)} />}
                                actions={
                                    disabled ? (
                                        <ListLineAction
                                            icon={Play}
                                            label={t("settings.plugins.enable")}
                                            onClick={() => void act(p.id, "enable")}
                                        />
                                    ) : (
                                        <ListLineAction
                                            icon={RotateCw}
                                            label={t("settings.plugins.reload")}
                                            onClick={() => void act(p.id, "reload")}
                                        />
                                    )
                                }
                            >
                                <ListLineDetails
                                    footer={
                                        <>
                                            {disabled ? (
                                                <Button size="xs" onClick={() => void act(p.id, "enable")}>
                                                    {t("settings.plugins.enable")}
                                                </Button>
                                            ) : (
                                                <>
                                                    <Button
                                                        size="xs"
                                                        variant="outline"
                                                        onClick={() => void act(p.id, "reload")}
                                                    >
                                                        <RotateCw className="size-3.5" />
                                                        {t("settings.plugins.reload")}
                                                    </Button>
                                                    <Button
                                                        size="xs"
                                                        variant="outline"
                                                        muted
                                                        className="hover:text-danger"
                                                        onClick={() => setDisabling(p.id)}
                                                    >
                                                        {t("settings.plugins.disable")}
                                                    </Button>
                                                </>
                                            )}
                                            {p.removable ? (
                                                <Button
                                                    size="xs"
                                                    variant="ghost"
                                                    muted
                                                    className="ml-auto hover:text-danger"
                                                    onClick={() => setUninstalling(p.id)}
                                                >
                                                    <Trash2 className="size-3.5" />
                                                    {t("settings.plugins.uninstall")}
                                                </Button>
                                            ) : null}
                                        </>
                                    }
                                >
                                    <p
                                        className="truncate font-mono text-xs text-subtle-foreground select-text"
                                        title={p.dir}
                                    >
                                        {p.dir}
                                    </p>
                                    {p.error ? (
                                        <p className="font-mono text-xs break-words text-danger select-text">
                                            {p.error}
                                        </p>
                                    ) : null}
                                </ListLineDetails>
                            </ListLineRow>
                        );
                    })}
                </ListLine>
            )}

            <ConfirmDialog
                open={disabling !== null}
                onOpenChange={(o) => !o && setDisabling(null)}
                title={t("settings.plugins.disableTitle")}
                confirmText={t("settings.plugins.disable")}
                onConfirm={async () => {
                    if (!disabling) return;
                    const res = await pluginAction(disabling, "disable");
                    if (!res.ok) return res.message;
                    plugins.reload();
                }}
            >
                {t("settings.plugins.disableBody")}
            </ConfirmDialog>
            <ConfirmDialog
                open={uninstalling !== null}
                onOpenChange={(o) => !o && setUninstalling(null)}
                title={t("settings.plugins.uninstallTitle")}
                confirmText={t("settings.plugins.uninstall")}
                onConfirm={async () => {
                    if (!uninstalling) return;
                    const res = await uninstallPlugin(uninstalling);
                    if (!res.ok) return res.message;
                    plugins.reload();
                }}
            >
                {t("settings.plugins.uninstallBody")}
            </ConfirmDialog>
        </section>
    );
}
