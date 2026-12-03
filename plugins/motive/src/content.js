// 节点的展示内容: 标题, 描述与正文, 以及由它们得出的一行标签与检索的概括. 图, 详情, 报错, 检索与 @ 引用的标题都取这里.
const text = (value) => String(value ?? "").trim();

export function resourceLabel(meta) {
    const title = text(meta?.title);
    if (title) return title;
    const username = text(meta?.username);
    const address = text(meta?.address);
    if (username && address) return `${username}@${address}`;
    if (address) return address;
    if (username) return username;
    const summary = text(meta?.summary);
    if (summary) return summary;
    return text(meta?.kind) || "other";
}

/** 内容原语: 描述是共同内容, 标题与正文只取真实字段; 图上的 title 只是导航标签. */
export function nodeContent(node) {
    if (node.content) return { title: "", description: "", body: "", ...node.content };
    const meta = node.meta ?? node;
    const kind = node.nodeType ?? node.kind;
    let title = "";
    let description = "";
    let body = "";
    switch (kind) {
        case "goal":
            description = meta.text ?? meta.summary ?? node.summary ?? node.title;
            break;
        case "knowledge":
        case "hypothesis":
            description = meta.claim ?? node.title;
            break;
        case "task":
            description = meta.subject ?? node.title;
            break;
        case "log":
            description =
                meta.summary ||
                String(meta.body ?? "")
                    .split("\n")[0]
                    .slice(0, 100);
            body = meta.body;
            break;
        case "finding":
            title = meta.title || meta.summary || node.summary;
            description = meta.summary;
            body = meta.detail;
            break;
        case "resource":
            title = resourceLabel(meta);
            description = meta.summary;
            break;
        case "host":
            title = meta.host || meta.summary || node.summary;
            description = [
                meta.cdn ? `CDN ${meta.cdn}` : "",
                Array.isArray(meta.assets) ? meta.assets.map((asset) => asset.label).join(", ") : "",
            ]
                .filter(Boolean)
                .join(" · ");
            break;
        case "asset":
            title = meta.summary || node.summary || (meta.host && meta.port ? `${meta.host}:${meta.port}` : "");
            description = [meta.protocol, meta.title].filter(Boolean).join(" ");
            break;
        case "goal_review":
            description = meta.reason;
            break;
        default:
            description = meta.summary ?? node.title;
    }
    return {
        title: text(title),
        description: text(
            description || title || node.title || node.summary || node.short_id || node.id || node.nodeID,
        ),
        body: text(body),
    };
}
export function nodeLabel(node) {
    const { title, description } = nodeContent(node);
    return title || description;
}
export function nodeSummary(node) {
    const meta = node.meta ?? node;
    switch (node.nodeType ?? node.kind) {
        case "knowledge":
            return text(meta.sourceReason);
        case "finding":
            return text(meta.summary);
        case "resource":
            return text(meta.summary) || [text(meta.kind), text(meta.address)].filter(Boolean).join(" · ");
        case "log":
            return text(meta.summary);
        case "hypothesis":
        case "task":
            return text(meta.reason);
        default:
            return "";
    }
}
