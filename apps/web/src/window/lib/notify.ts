import { Lightbulb, type LucideIcon } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { emitter } from "@/lib/emitter";
import { recall, remember } from "./local-memory";
import type { Marker, Notice, NotifyKind } from "./notify-core";

/** 浏览器侧通知偏好, 游标持久化与投递 (纯逻辑见 notify-core). */

export type NotifyPrefs = Readonly<Record<NotifyKind, boolean>>;

const PREFS = "notify";
const prefsChanged = emitter();

// 保持快照引用稳定以配合 useSyncExternalStore.
let cachedPrefs: NotifyPrefs = { finding: true };
function prefsSnapshot(): NotifyPrefs {
    const stored = recall(PREFS) as Partial<Record<NotifyKind, unknown>> | undefined;
    const finding = stored?.finding !== false;
    if (finding !== cachedPrefs.finding) cachedPrefs = { finding };
    return cachedPrefs;
}

function subscribePrefs(onChange: () => void) {
    window.addEventListener("storage", onChange);
    const off = prefsChanged.subscribe(onChange);
    return () => {
        window.removeEventListener("storage", onChange);
        off();
    };
}

export const useNotifyPrefs = (): NotifyPrefs => React.useSyncExternalStore(subscribePrefs, prefsSnapshot);

export function setNotifyPref(kind: NotifyKind, on: boolean) {
    remember(PREFS, { ...prefsSnapshot(), [kind]: on });
    prefsChanged.emit();
}

const markerKey = (kind: NotifyKind) => `notify-seen.${kind}`;

export function readMarker(kind: NotifyKind): Marker | null {
    const m = recall(markerKey(kind)) as { at?: unknown } | undefined;
    if (typeof m?.at === "number" && Number.isFinite(m.at)) return { at: m.at };
    return null;
}

export function writeMarker(kind: NotifyKind, marker: Marker) {
    remember(markerKey(kind), marker);
}

export type SystemState = "granted" | "default" | "denied" | "unsupported";

export function systemState(): SystemState {
    if (typeof Notification === "undefined") return "unsupported";
    return Notification.permission;
}

export const canNotifySystem = () => systemState() === "granted";

export async function requestSystemPermission(): Promise<SystemState> {
    if (typeof Notification === "undefined") return "unsupported";
    try {
        await Notification.requestPermission();
    } catch {
        // 兼容仅回调签名或拒绝权限的场景.
    }
    return systemState();
}

const NOTICE_ICON: Record<NotifyKind, LucideIcon> = { finding: Lightbulb };

const foreground = () => document.visibilityState === "visible" && document.hasFocus();

/** 页面不在前台且已授权时发系统通知 (同类共用 tag), 否则退回应用内 toast. */
export function deliverNotice(notice: Notice, open: () => void, openLabel: string) {
    if (!foreground() && canNotifySystem()) {
        try {
            const note = new Notification(notice.title, { body: notice.body, tag: `ocellus-${notice.kind}` });
            note.onclick = () => {
                window.focus();
                open();
                note.close();
            };
            return;
        } catch {
            // 浏览器不支持直接构造 Notification 时退回应用内 toast.
        }
    }
    toast(notice.title, {
        icon: React.createElement(NOTICE_ICON[notice.kind], { className: "size-4" }),
        description: notice.body,
        classNames: { description: "whitespace-pre-line" },
        duration: 8000,
        action: { label: openLabel, onClick: open },
    });
}
