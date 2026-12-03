import { fromModel } from "../codes.js";
import { json, oneID, toolScope } from "./scope.js";

/** 原始读取保留存储编号与原文, 不经过 forModel 的输出替换. */
export function nodeGetTool(stores) {
    return {
        name: "node_get",
        description:
            "Returns raw graph_nodes fields for a node and the corresponding type-specific row in detail, or null if there is no separate row. Column names, stored IDs, JSON text and content retain their original values.",
        readOnly: true,
        schema: oneID("node_id", "Node short code or internal ID, such as t4, task:t4 or n2"),
        async call(_ctx, input, env) {
            const { store } = await toolScope(stores, env);
            const id = await fromModel(store, input.node_id);
            const result = await store.nodeRecord(id);
            if (!result) throw new Error(`Node ${input.node_id} not found`);
            return json(result);
        },
    };
}
