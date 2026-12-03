// 整合工具 (knowledge_merge / node_remove / events_clear, 归属 curator): 单事务内提交改动与事件.
import { json, nodeIDs, toolScope } from "./scope.js";
import { refs, text } from "./execution.js";

const actorOf = (scope) => ({ kind: "session", id: scope.sessionID, ...(scope.role ? { role: scope.role } : {}) });

export function consolidationTools(stores) {
    return [
        {
            name: "knowledge_merge",
            description:
                "Merges duplicate observations, related facts about one subject or conclusions from tested hypotheses into a single knowledge claim. References and source records are linked to the new record. The originals are removed, and an event identifies their replacement for the planner.",
            schema: {
                type: "object",
                properties: {
                    knowledge_ids: { ...nodeIDs, minItems: 2, description: "IDs of the knowledge records to merge" },
                    claim: {
                        type: "string",
                        minLength: 1,
                        description: "A single claim that retains the substance of each original record",
                    },
                    reason: { type: "string", description: "Why one claim can cover these records" },
                },
                required: ["knowledge_ids", "claim"],
                additionalProperties: false,
            },
            readOnly: false,
            async call(_ctx, input, env) {
                const scope = await toolScope(stores, env);
                const result = await scope.store.mergeKnowledge({
                    knowledgeIDs: refs(input.knowledge_ids),
                    claim: text(input.claim),
                    reason: text(input.reason),
                    createdBy: actorOf(scope),
                });
                return json({
                    knowledge_id: result.knowledgeID,
                    merged: result.merged,
                    ...(result.unchanged ? { note: "Only one valid record remains. No new record was created." } : {}),
                    ...(result.notes.length ? { notes: result.notes } : {}),
                });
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
                return json({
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
