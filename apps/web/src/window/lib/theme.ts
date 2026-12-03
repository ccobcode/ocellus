import { applyTheme, onThemeApply, subscribeTheme } from "@ocellus/design";
import { useSyncExternalStore } from "react";

export type CodeTheme = { id: string; name: string };
export const CODE_THEMES: CodeTheme[] = [
    { id: "github-light", name: "GitHub Light" },
    { id: "solarized-light", name: "Solarized Light" },
    { id: "github-dark", name: "GitHub Dark" },
    { id: "one-dark", name: "One Dark" },
    { id: "dracula", name: "Dracula" },
    { id: "monokai", name: "Monokai" },
];
export type CodeThemePref = "ui" | string;

const CODE_KEY = "ocellus-code-theme";

function readCode(): CodeThemePref {
    try {
        const v = localStorage.getItem(CODE_KEY);
        return v && CODE_THEMES.some((c) => c.id === v) ? v : "ui";
    } catch {
        return "ui";
    }
}

let codePref: CodeThemePref = readCode();

onThemeApply(() => {
    if (typeof document !== "undefined") {
        const root = document.documentElement;
        if (codePref === "ui") delete root.dataset.codeTheme;
        else root.dataset.codeTheme = codePref;
    }
});

if (typeof window !== "undefined") {
    const syncCode = () => {
        codePref = readCode();
        applyTheme();
    };
    window.addEventListener("storage", (e) => {
        if (e.key === CODE_KEY || e.key === null) syncCode();
    });
    window.addEventListener("pageshow", (e) => {
        if (e.persisted) syncCode();
    });
}

export function setCodeThemePref(p: CodeThemePref) {
    codePref = p;
    try {
        if (p === "ui") localStorage.removeItem(CODE_KEY);
        else localStorage.setItem(CODE_KEY, p);
    } catch {
        // ignore storage errors
    }
    applyTheme();
}

export const useCodeThemePref = () => useSyncExternalStore(subscribeTheme, () => codePref);
