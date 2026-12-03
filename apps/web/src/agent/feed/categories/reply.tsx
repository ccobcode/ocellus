import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { settleMarkdown, useSmoothText } from "@/agent/harness/workspace/streaming-text";
import type { ReplyItem } from "../types";

/** 模型回复正文: 流式按帧匀速输出并稳住未闭合 Markdown, 落库后复用同节点续播剩余字符. */
export function Reply({ item }: { item: ReplyItem }) {
    const shown = useSmoothText(item.text);
    const typing = item.live || shown.length < item.text.length;
    return (
        <div className="chat-text break-words">
            <ChatMarkdown text={typing ? settleMarkdown(shown) : item.text} caret={typing} />
        </div>
    );
}
