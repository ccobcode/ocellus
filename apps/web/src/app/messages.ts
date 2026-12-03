import { agentEn } from "@/agent/messages/en";
import { agentZhCN } from "@/agent/messages/zh-CN";
import { editorEn } from "@/editor/messages/en";
import { editorZhCN } from "@/editor/messages/zh-CN";
import { en as baseEn } from "@/i18n/en";
import type { Locale } from "@/i18n/locale";
import type { Messages } from "@/i18n/translate";
import { zhCN as baseZhCN } from "@/i18n/zh-CN";
import { pluginsEn } from "@/plugins/messages/en";
import { pluginsZhCN } from "@/plugins/messages/zh-CN";
import { windowEn } from "@/window/messages/en";
import { windowZhCN } from "@/window/messages/zh-CN";
import { appEn } from "./messages/en";
import { appZhCN } from "./messages/zh-CN";

type Part = Readonly<Record<string, string>>;

function merge(...parts: Part[]): Messages {
    const out: Record<string, string> = {};
    for (const part of parts)
        for (const [key, text] of Object.entries(part)) {
            if (import.meta.env.DEV && key in out) console.error(`i18n: duplicate key ${key}`);
            out[key] = text;
        }
    return out as Messages;
}

/** 合并基础词表, 各领域词条与组装根传入的词条. */
export function dictionaryOf(locale: Locale, root: Part): Messages {
    return locale === "zh-CN"
        ? merge(baseZhCN, windowZhCN, editorZhCN, agentZhCN, pluginsZhCN, appZhCN, root)
        : merge(baseEn, windowEn, editorEn, agentEn, pluginsEn, appEn, root);
}
