import { useSyncExternalStore } from "react";

export type ThemeId = "light" | "ink";
export type Theme = {
    id: ThemeId;
    name: string;
    nameKey: "theme.light" | "theme.ink";
    kind: "light" | "dark";
};

export const THEMES: Theme[] = [
    { id: "light", name: "Light", nameKey: "theme.light", kind: "light" },
    { id: "ink", name: "Ink", nameKey: "theme.ink", kind: "dark" },
];

export const SYSTEM_THEMES = { light: "light", dark: "ink" } as const;
export type ThemePref = "system" | ThemeId | string;
export const DEFAULT_THEME_PREF: ThemePref = "ink";

/** 控制界面是否展示主题切换入口; 为 false 时仍按本地偏好或默认主题生效. */
export const THEME_PICKER_SHOWN = true;

export const themeById = (id: string): Theme | undefined => THEMES.find((t) => t.id === id);

const KEY = "ocellus-theme";
const listeners = new Set<() => void>();
const applyHooks = new Set<(theme: Theme) => void>();

export function subscribeTheme(cb: () => void): () => void {
    listeners.add(cb);
    return () => {
        listeners.delete(cb);
    };
}

export function emitThemeChange(): void {
    for (const cb of listeners) cb();
}

export function onThemeApply(fn: (theme: Theme) => void): () => void {
    applyHooks.add(fn);
    fn(activeTheme);
    return () => {
        applyHooks.delete(fn);
    };
}

function getMedia(): MediaQueryList | null {
    if (typeof window === "undefined" || !window.matchMedia) return null;
    return window.matchMedia("(prefers-color-scheme: dark)");
}

function readPref(): ThemePref {
    try {
        const v = localStorage.getItem(KEY);
        if (v === "system") return "system";
        return v && themeById(v) ? v : DEFAULT_THEME_PREF;
    } catch {
        return DEFAULT_THEME_PREF;
    }
}

function systemDark(): boolean {
    try {
        return getMedia()?.matches ?? false;
    } catch {
        return false;
    }
}

function resolveTheme(p: ThemePref): Theme {
    if (p === "system") {
        return (systemDark() ? themeById(SYSTEM_THEMES.dark) : themeById(SYSTEM_THEMES.light)) ?? THEMES[0];
    }
    return themeById(p) ?? THEMES[0];
}

let pref: ThemePref = readPref();
let activeTheme: Theme = resolveTheme(pref);

export function applyTheme(): void {
    activeTheme = resolveTheme(pref);
    if (typeof document !== "undefined") {
        const root = document.documentElement;
        root.dataset.theme = activeTheme.id;
        root.dataset.themeKind = activeTheme.kind;
    }
    for (const fn of applyHooks) fn(activeTheme);
    emitThemeChange();
}

if (typeof window !== "undefined") {
    getMedia()?.addEventListener("change", () => {
        if (pref === "system") applyTheme();
    });
    const sync = () => {
        pref = readPref();
        applyTheme();
    };
    window.addEventListener("storage", (e) => {
        if (e.key === KEY || e.key === null) sync();
    });
    window.addEventListener("pageshow", (e) => {
        if (e.persisted) sync();
    });
    applyTheme();
}

export function setThemePref(next: ThemePref): void {
    pref = next;
    try {
        localStorage.setItem(KEY, next);
    } catch {
        // ignore storage errors
    }
    applyTheme();
}

export const useThemePref = () => useSyncExternalStore(subscribeTheme, () => pref);
export const useTheme = () => useSyncExternalStore(subscribeTheme, () => activeTheme);
export const useDark = () => useSyncExternalStore(subscribeTheme, () => activeTheme.kind === "dark");
