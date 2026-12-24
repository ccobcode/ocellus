import type { MentionRef } from "@/agent/lib/mentions";
import type { WorkspaceTab } from "@/window";

/** 将引用映射为右侧工作区标签页的视图工厂。 */
export type MentionView = (ref: MentionRef, label: string) => WorkspaceTab | null;

const views = new Map<string, MentionView>();

export function registerMentionView(kind: string, view: MentionView): void {
    views.set(kind, view);
}

export function mentionTab(ref: MentionRef, label: string): WorkspaceTab | null {
    return views.get(ref.kind)?.(ref, label) ?? null;
}
