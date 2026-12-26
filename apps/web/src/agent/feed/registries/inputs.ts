import {
    AlarmClock,
    CodeXml,
    CornerDownRight,
    type LucideIcon,
    MessageSquare,
    Minimize2,
    RotateCcw,
    Settings2,
    Workflow,
} from "lucide-react";
import { plainMentions } from "@/agent/lib/mentions";
import { refLabel } from "@/agent/lib/refs";
import type { AgentInput } from "@/agent/lib/types";
import type { T, TKey } from "@/i18n";
import type { InputKind } from "./names";

/** 输入渲染规格（对应 meta.input）；human 标记人工轮次（供轮次导航与回退）。 */
export interface InputSpec {
    category: "user" | "developer";
    human: boolean;
    icon?: LucideIcon;
    label?: TKey;
}

export const inputSpecs = {
    user: { category: "user", human: true },
    schedule: { category: "user", human: false, icon: AlarmClock, label: "input.source.schedule" },
    external: { category: "developer", human: false, icon: Workflow },
    parent: { category: "developer", human: false, icon: CornerDownRight, label: "input.source.parent" },
    peer: { category: "developer", human: false, icon: MessageSquare, label: "input.source.peerUnknown" },
    compact: { category: "developer", human: false, icon: Minimize2, label: "input.source.compact" },
    replay: { category: "developer", human: false, icon: RotateCcw, label: "input.source.retry" },
    continue: { category: "developer", human: false, icon: RotateCcw, label: "input.source.continue" },
} satisfies Record<InputKind, InputSpec>;

export const instructions: Record<"system" | "developer", InputSpec> = {
    system: { category: "developer", human: false, icon: Settings2, label: "input.source.system" },
    developer: { category: "developer", human: false, icon: CodeXml, label: "input.source.developer" },
};

export function inputSpec(kind: string | undefined): InputSpec {
    if (kind === "system" || kind === "developer") return instructions[kind];
    return (inputSpecs as Record<string, InputSpec>)[kind ?? ""] ?? { category: "developer", human: false };
}

export const isHuman = (kind: string | undefined): boolean => inputSpec(kind).human;

export const externalSenders: Record<string, string> = { automator: "Automator" };

export const externalSender = (sender: string | undefined): string => externalSenders[sender ?? ""] ?? sender ?? "";

/** 格式化排队输入的来源标签与单行摘要（人工输入 source 为 null）。 */
export function queuedInput(
    t: T,
    q: AgentInput,
    sessionNameOf: (id: number) => string,
): { source: string | null; text: string } {
    const flat = (text: string) => plainMentions(text, refLabel).replace(/\s+/g, " ").trim();
    if (q.role === "system" || q.role === "developer")
        return { source: t(instructions[q.role].label as TKey), text: flat(q.text) };
    if (q.kind === "peer") {
        const source = q.from_session_id
            ? t("input.source.peer", { name: sessionNameOf(q.from_session_id) })
            : t("input.source.peerUnknown");
        return { source, text: flat(q.text) };
    }
    if (q.kind === "external") return { source: externalSender(q.sender), text: flat(q.text) };
    const r = inputSpec(q.kind);
    return { source: r.label ? t(r.label) : null, text: q.kind === "replay" ? "" : flat(q.text) };
}
