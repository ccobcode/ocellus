import * as React from "react";
import { emitter } from "@/lib/emitter";
import { HOME_HREF } from "@/lib/console";
import { recall, remember } from "./lib/local-memory";
import { inSettings } from "./settings-layer";

/** 持久化的窗口状态 (记录进入设置层前的返回地址). */
const KEY = "window";

interface Stored {
    settingsFrom: string;
}

function load(): Stored {
    const home = HOME_HREF;
    const raw = recall(KEY) as Partial<Stored> | undefined;
    const from = typeof raw?.settingsFrom === "string" ? raw.settingsFrom : home;
    return { settingsFrom: inSettings(from.split("?")[0]) ? home : from };
}

function createWindowState() {
    let snapshot = { stored: { settingsFrom: "" } as Stored, ready: false };
    const { subscribe, emit } = emitter();
    return {
        snapshot: () => snapshot,
        subscribe,
        load: () => {
            snapshot = { stored: load(), ready: true };
            emit();
        },
        update: (fn: (state: Stored) => Stored) => {
            const stored = fn(snapshot.stored);
            if (stored === snapshot.stored) return;
            snapshot = { ...snapshot, stored };
            if (snapshot.ready) remember(KEY, stored);
            emit();
        },
    };
}

const WindowState = React.createContext<ReturnType<typeof createWindowState> | null>(null);

export function WindowStateProvider({ children }: { children: React.ReactNode }) {
    const [store] = React.useState(createWindowState);
    React.useLayoutEffect(() => store.load(), [store]);
    return <WindowState.Provider value={store}>{children}</WindowState.Provider>;
}

export function useWindowState() {
    const store = React.useContext(WindowState);
    if (!store) throw new Error("WindowStateProvider is required");
    const state = React.useSyncExternalStore(store.subscribe, store.snapshot);
    return { ...state, update: store.update };
}
