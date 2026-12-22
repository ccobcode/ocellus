// 整合工具 (library_merge / node_remove / events_clear, 归属 curator): 单事务内提交改动与事件.
import { json, nodeIDs, toolScope } from "./scope.js";
import { refs, text } from "./execution.js";
import { AUTOMATOR } from "../automator.js";

const actorOf = (scope) => ({ kind: "session", id: scope.sessionID, ...(scope.role ? { role: scope.role } : {}) });

export function consolidationTools(stores) {
    return [
        {
            name: "library_merge",
            description:
                "Merges duplicate observations, related facts about one subject or conclusions from tested hypotheses into a single library entry. References and source records are linked to the new record. The originals are removed, and an event identifies their replacement for the planner.",
            schema: {
                type: "object",
                properties: {
                    library_ids: { ...nodeIDs, minItems: 2, description: "IDs of the library entries to merge" },
                    claim: {
                        type: "string",
                        minLength: 1,
                        description: "A single claim that retains the substance of each original record",
                    },
                    reason: { type: "string", description: "Why one claim can cover these records" },
                },
                required: ["library_ids", "claim"],
                additionalProperties: false,
            },
            readOnly: false,
            async call(_ctx, input, env) {
                const scope = await toolScope(stores, env);
                const result = await scope.store.mergeLibrary({
                    libraryIDs: refs(input.library_ids),
                    claim: text(input.claim),
                    reason: text(input.reason),
                    createdBy: actorOf(scope),
                });
                const output = json({
                    library_id: result.libraryID,
                    merged: result.merged,
                    ...(result.unchanged ? { note: "Only one valid record remains. No new record was created." } : {}),
                    ...(result.notes.length ? { notes: result.notes } : {}),
                });
                // 合并与删除写入了给 planner 的事件, 唤醒 Automator 及时推送与收口.
                return result.unchanged ? output : { output, wake: AUTOMATOR.id };
            },
        },
        {
            name: "node_remove",
            description:
                "Removes obsolete hypotheses and tasks. Removing a task also removes its dispatches and submissions. Its goal takes ownership of the results. Links to removed nodes are deleted, and an event records the removal for the planner.",
            schema: {
                type: "object",
                properties: {
                    node_ids: { ...nodeIDs, minItems: 1, description: "IDs of the hypotheses and tasks to remove" },
                    reason: { type: "string", description: "Why these records are no longer needed" },
                },
                required: ["node_ids"],
                additionalProperties: false,
            },
            readOnly: false,
            async call(_ctx, input, env) {
                const scope = await toolScope(stores, env);
                const result = await scope.store.removeNodes({
                    nodeIDs: refs(input.node_ids),
                    reason: text(input.reason),
                    createdBy: actorOf(scope),
                });
                const output = json({
                    removed: result.removed.map((node) => node.id),
                    ...(result.folded.length ? { folded_to_goal: result.folded.map((edge) => edge.nodeID) } : {}),
                    ...(result.dropped.length
                        ? {
                              dropped: result.dropped.map(
                                  (edge) => `${edge.sourceNodeID} -${edge.kind}-> ${edge.targetNodeID}`,
                              ),
                          }
                        : {}),
                    ...(result.missing.length ? { missing: result.missing } : {}),
                });
                return result.removed.length ? { output, wake: AUTOMATOR.id } : output;
            },
        },
        {
            name: "events_clear",
            description:
                "Clears events already received by the planner. A new event records the number cleared before deletion. Undelivered events are retained.",
            schema: { type: "object", properties: {}, additionalProperties: false },
            readOnly: false,
            async call(_ctx, _input, env) {
                const scope = await toolScope(stores, env);
                return json(await scope.store.clearEvents({ createdBy: actorOf(scope) }));
            },
        },
    ];
}
