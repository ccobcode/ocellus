import { Kbd } from "@ocellus/design";
import { useT } from "@/i18n";
import { KEYMAP, keyLabels, SCOPES, type ShortcutId, scopeLabelKey, shortcutLabelKey } from "@/keyboard";
import { isMac } from "@/lib/os";
import { SettingsHead } from "../settings-head";

const IDS = Object.keys(KEYMAP) as ShortcutId[];

export default function ShortcutsPage() {
    const t = useT();
    const mac = isMac();
    const groups = SCOPES.map((scope) => ({
        scope,
        rows: IDS.filter((id) => KEYMAP[id].scope === scope)
            .map((id) => ({ id, keys: keyLabels(id, mac) }))
            .filter((row) => row.keys.length > 0),
    })).filter((g) => g.rows.length > 0);

    return (
        <>
            {groups.map((g) => (
                <section key={g.scope} className="flex flex-col gap-3">
                    <SettingsHead title={t(scopeLabelKey(g.scope))} />
                    <dl className="flex flex-col border-t border-border">
                        {g.rows.map((row) => (
                            <div
                                key={row.id}
                                className="flex min-h-10 items-center gap-4 border-b border-border-subtle text-sm"
                            >
                                <dt className="min-w-0 flex-1 truncate">{t(shortcutLabelKey(row.id))}</dt>
                                <dd className="flex shrink-0 items-center gap-1">
                                    {row.keys.map((k) => (
                                        <Kbd key={k}>{k}</Kbd>
                                    ))}
                                </dd>
                            </div>
                        ))}
                    </dl>
                </section>
            ))}
            <p className="text-xs text-muted-foreground">{t("settings.shortcuts.composer")}</p>
        </>
    );
}
