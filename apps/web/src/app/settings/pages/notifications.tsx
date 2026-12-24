import * as React from "react";
import { Band, Button } from "@ocellus/design";
import { SwitchField } from "@ocellus/design";
import { useT } from "@/i18n";
import {
    requestSystemPermission,
    type SystemState,
    setNotifyPref,
    systemState,
    useNotifyPrefs,
} from "@/window/lib/notify";
import { NOTIFY_KINDS } from "@/window/lib/notify-core";

export default function NotificationsPage() {
    const t = useT();
    const prefs = useNotifyPrefs();
    const [state, setState] = React.useState<SystemState | null>(null);
    React.useEffect(() => setState(systemState()), []);
    return (
        <>
            <Band title={t("notify.kinds")} note={t("notify.kinds.note")}>
                <div className="flex flex-col">
                    {NOTIFY_KINDS.map((kind) => (
                        <div
                            key={kind}
                            className="flex min-h-12 items-center gap-3 border-t border-border-subtle py-2.5 first:border-t-0"
                        >
                            <SwitchField
                                label={t(`notify.kind.${kind}` as const)}
                                hint={t(`notify.kind.${kind}.note` as const)}
                                checked={prefs[kind]}
                                onCheckedChange={(next) => setNotifyPref(kind, next)}
                            />
                        </div>
                    ))}
                </div>
            </Band>
            {state ? (
                <Band
                    title={t("notify.system")}
                    note={t(`notify.system.${state}` as const)}
                    actions={
                        state === "default" ? (
                            <Button
                                size="xs"
                                variant="outline"
                                onClick={async () => setState(await requestSystemPermission())}
                            >
                                {t("notify.system.allow")}
                            </Button>
                        ) : null
                    }
                />
            ) : null}
        </>
    );
}
