import { useSyncExternalStore } from "react";
import { emitter } from "@/lib/emitter";
import { recall, remember } from "./local-memory";

/** 界面与代码字体设置 (经 local-memory 持久化; 键名需与 themeInitScript 保持同步). */
export interface Typography {
    uiFont: "system" | "inter";
    uiSize: 12 | 13 | 14;
    codeFont: string;
    codeSize: 11 | 12 | 13 | 14;
}

export const UI_SIZES = [12, 13, 14] as const;
export const CODE_SIZES = [11, 12, 13, 14] as const;
const DEFAULT: Typography = { uiFont: "system", uiSize: 14, codeFont: "", codeSize: 14 };
const NAME = "typography";

function read(): Typography {
    const v = recall(NAME) as Partial<Typography> | undefined;
    return {
        uiFont: v?.uiFont === "inter" ? "inter" : "system",
        uiSize: UI_SIZES.find((s) => s === v?.uiSize) ?? DEFAULT.uiSize,
        codeFont: typeof v?.codeFont === "string" ? v.codeFont.trim() : "",
        codeSize: CODE_SIZES.find((s) => s === v?.codeSize) ?? DEFAULT.codeSize,
    };
}

let current = read();
const changed = emitter();

const quoted = (font: string) => `"${font.replace(/["';\\]/g, "")}"`;

function apply() {
    const root = document.documentElement;
    const set = (name: string, value: string | null) => {
        if (value === null) delete root.dataset[name];
        else root.dataset[name] = value;
    };
    set("uiFont", current.uiFont === "inter" ? "inter" : null);
    set("uiSize", current.uiSize === DEFAULT.uiSize ? null : String(current.uiSize));
    set("codeSize", current.codeSize === DEFAULT.codeSize ? null : String(current.codeSize));
    set("codeFont", current.codeFont ? "" : null);
    if (current.codeFont) root.style.setProperty("--code-font-family", quoted(current.codeFont));
    else root.style.removeProperty("--code-font-family");
    changed.emit();
}

window.addEventListener("storage", (e) => {
    if (e.key === `ocellus-${NAME}` || e.key === null) {
        current = read();
        apply();
    }
});
apply();

export function setTypography(patch: Partial<Typography>) {
    current = { ...current, ...patch };
    remember(NAME, current);
    apply();
}

export const useTypography = () => useSyncExternalStore(changed.subscribe, () => current);
