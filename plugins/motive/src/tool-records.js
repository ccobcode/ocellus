const PAGE = 200;
const MAX_PAGES = 25;
const str = (value) => String(value ?? "");
const inputOf = (call) => (call?.input && typeof call.input === "object" ? call.input : {});
/** 仅统计 Write/Edit 成功修改的 file_path (Bash 等命令改动不可观测, 省略). */
const FILE_TOOLS = new Set(["Write", "Edit"]);
export function changedFiles(calls) {
    const files = [];
    for (const call of calls ?? []) {
        if (!FILE_TOOLS.has(call.tool) || (call.outcome && call.outcome !== "ok")) continue;
        const file = str(inputOf(call).file_path).trim();
        if (file && !files.includes(file)) files.push(file);
    }
    return files;
}

/** 分页读取执行会话及其子会话的工具调用记录并按时间排序. */
export async function sessionCalls(ctx, sessionIDs) {
    const records = new Map();
    for (const id of [...new Set(sessionIDs.map(Number).filter((value) => value > 0))]) {
        let after = "";
        for (let page = 0; page < MAX_PAGES; page++) {
            let list;
            try {
                list = await ctx.call("tool_call.list", {
                    session_id: id,
                    include_descendants: true,
                    after,
                    limit: PAGE,
                });
            } catch (error) {
                throw new Error(
                    `Cannot read the tool call records for execution session #${id} (${error?.message ?? error})`,
                );
            }
            for (const record of Array.isArray(list) ? list : [])
                records.set(`${record.session_id}:${record.tool_use_id}`, record);
            if (!Array.isArray(list) || list.length < PAGE || !list.at(-1)?.cursor) break;
            after = list.at(-1).cursor;
        }
    }
    const at = (record) => Date.parse(record.at) || 0;
    return [...records.values()].sort((a, b) => at(a) - at(b));
}
