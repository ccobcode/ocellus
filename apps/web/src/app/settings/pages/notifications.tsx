import { Band, Button, ListLine, ListLineRow, Switch } from "@ocellus/design";
import { BellRing, Lightbulb, type LucideIcon } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import {
    requestSystemPermission,
    type SystemState,
    setNotifyPref,
    systemState,
    useNotifyPrefs,
} from "@/window/lib/notify";
import { NOTIFY_KINDS, type NotifyKind } from "@/window/lib/notify-core";

const KIND_ICON: Record<NotifyKind, LucideIcon> = { finding: Lightbulb };

const lead = (Icon: LucideIcon) => <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />;
const note = (text: string) => <span className="text-xs text-muted-foreground">{text}</span>;

export default function NotificationsPage() {
    const t = useT();
    const uid = React.useId();
    const prefs = useNotifyPrefs();
    const [state, setState] = React.useState<SystemState>(systemState);
    return (
        <Band title={t("notify.kinds")} note={t("notify.kinds.note")}>
            <ListLine topBorder>
                {NOTIFY_KINDS.map((kind) => (
                    <ListLineRow
                        key={kind}
                        lead={lead(KIND_ICON[kind])}
                        title={<label htmlFor={`${uid}-${kind}`}>{t(`notify.kind.${kind}` as const)}</label>}
                        sub={note(t(`notify.kind.${kind}.note` as const))}
                        meta={
                            <Switch
                                id={`${uid}-${kind}`}
                                checked={prefs[kind]}
                                onCheckedChange={(next) => setNotifyPref(kind, next)}
                            />
                        }
                    />
                ))}
                <ListLineRow
                    lead={lead(BellRing)}
                    title={t("notify.system")}
                    sub={note(t(`notify.system.${state}` as const))}
                    meta={
                        state === "default" ? (
                            <Button
                                size="xs"
                                variant="outline"
                                onClick={async () => setState(await requestSystemPermission())}
                            >
                                {t("notify.system.allow")}
                            </Button>
                        ) : undefined
                    }
                />
            </ListLine>
        </Band>
    );
}
