import { MessageSquare } from "lucide-react";
import * as React from "react";
import { SentAttachments } from "@/agent/harness/workspace/attachments";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { find, parseContext, textOf } from "@/agent/lib/context-xml";
import { sessionName } from "@/agent/lib/meta";
import { useT } from "@/i18n";
import { useFeedEnv } from "../context";
import { externalSender, inputSpec } from "../registries/inputs";
import type { InputItem } from "../types";
import { InputLine } from "./user";

export function DeveloperMessage({ item: e, time }: { item: InputItem; time?: string }) {
    const t = useT();
    const { isChild, firstParent, sessions, onOpenSession } = useFeedEnv();
    const spec = inputSpec(e.input);
    const Icon = spec.icon ?? MessageSquare;
    const body = React.useMemo(
        () => (e.peer ? textOf(find(parseContext(e.text), "cross-session-message")) || e.text : e.text),
        [e.peer, e.text],
    );
    let label = spec.label ? t(spec.label) : "";
    if (e.input === "external") label = externalSender(e.sender);
    if (isChild && e.seq === firstParent) label = t("feed.parentTask");
    if (e.peer)
        label = t("input.source.peer", {
            name: sessionName(t, sessions.get(e.peer.from) ?? { id: e.peer.from, title: "" }),
        });
    return (
        <InputLine tone="other">
            <span className="flex min-w-0 items-center gap-1 text-xs leading-6 text-subtle-foreground">
                <Icon aria-hidden className="size-3.5 shrink-0" />
                <span className="truncate">{label}</span>
            </span>
            <SentAttachments items={e.files} />
            {body.trim() ? (
                <div title={time} className="min-w-0 chat-text break-words text-foreground">
                    <ChatMarkdown text={body} variant="user" />
                </div>
            ) : null}
            {e.peer ? (
                <button
                    type="button"
                    onClick={() => onOpenSession(e.peer?.from ?? 0)}
                    className="w-fit text-xs text-foreground underline underline-offset-3 hover:no-underline"
                >
                    {t("session.open", { id: e.peer.from })}
                </button>
            ) : null}
        </InputLine>
    );
}
