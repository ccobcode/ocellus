// 主机与资产的关联工具: 把组织名下的主机或其上的资产连到任务 (asset_ref).
import { nodeID, toolScope } from "./scope.js";
import { slotOf } from "../templates.js";

export function assetTools(stores) {
    return [
        {
            name: "asset_link",
            description:
                "Links a host or an asset to a task in the graph. The target is a host (domain or IP), an asset (asset ID, host:port or URL) or the ID of a host or asset node. Its host is registered with ocellus__host_register first.",
            schema: {
                type: "object",
                properties: {
                    target: {
                        type: "string",
                        minLength: 1,
                        description: "Host, asset, or ID of a host or asset node",
                    },
                    task_id: {
                        ...nodeID,
                        description: "Task to link. Defaults to the task of the current session; the planner names it.",
                    },
                    description: { type: "string", description: "Optional note on why it relates to the task" },
                },
                required: ["target"],
                additionalProperties: false,
            },
            readOnly: false,
            async call(_ctx, input, env) {
                const scope = await toolScope(stores, env);
                const { store } = scope;
                const taskID = String(input?.task_id ?? "").trim() || scope.taskID;
                if (!taskID)
                    throw new Error(
                        slotOf(scope.role) === "planner"
                            ? "task_id is required: the planner names the task to link"
                            : "This session has no active task. task_id names the task to link.",
                    );
                if (!(await store.taskByID(taskID)))
                    throw new Error(await store.missingText(taskID, "task", "task_id"));
                const by = { kind: "session", id: String(scope.sessionID) };
                const targetID = await store.assetNodeOf(input.target, { by });
                await store.linkAssets(taskID, [targetID], {
                    createdBy: by,
                    reason: String(input?.description ?? "").trim(),
                });
                return `Linked ${await store.labelOf(targetID)} to ${await store.labelOf(taskID)}.`;
            },
        },
    ];
}
