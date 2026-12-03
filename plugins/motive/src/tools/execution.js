// 执行角色 (recon / executor) 与审查角色 (reviewer) 的工具集.
import { resolveInput } from "../codes.js";
import { duplicateExecutionSubmission, executionSubmissionHash, logBody, submissionSchema } from "../submission.js";
import { changedFiles, sessionCalls } from "../tool-records.js";
import { AUTOMATOR } from "../automator.js";
import { nodeID, nodeIDs, dispatchScope, toolScope } from "./scope.js";
import { clipText, specOf } from "../model.js";
import { executes } from "../templates.js";

export async function identityFor(stores, env, slots) {
    const { store, dispatch, sessionID } = await dispatchScope(stores, env, slots);
    return { store, dispatch, identity: { dispatchID: dispatch.nodeID, sessionID, run: dispatch.run } };
}
export async function writerFor(stores, env, slots, givenDispatchID) {
    await checkDispatchID(await toolScope(stores, env), givenDispatchID);
    return await identityFor(stores, env, slots);
}

/** 校验提交携带的 dispatch_id: 常驻会话必填且须匹配当前派发, 一次性会话可选但提供时须匹配. */
export async function checkDispatchID(scope, given) {
    const id = String(given ?? "").trim();
    const ref = async (value) => (await scope.store.codeOf(value)) ?? value;
    if (scope.resident && !scope.dispatchID) throw new Error("No active task");
    if (scope.resident && !id)
        throw new Error(
            `Resident submissions require dispatch_id. The current assignment is ${await ref(scope.dispatchID)}`,
        );
    if (id && scope.dispatchID && id !== scope.dispatchID)
        throw new Error(
            `dispatch_id ${await ref(id)} does not match the current assignment ${await ref(scope.dispatchID)}`,
        );
}
async function executionSessions(store, dispatchID, sessionID) {
    const dispatch = await store.dispatchByID(dispatchID);
    return [dispatch?.sessionID, dispatch?.residentSessionID, sessionID].filter((id) => Number(id) > 0);
}
async function callsOf(ctx, store, identity) {
    if (typeof ctx.call !== "function") return null;
    try {
        return await sessionCalls(ctx, await executionSessions(store, identity.dispatchID, identity.sessionID));
    } catch {
        return null;
    }
}
/** 经宿主 session.usage 查询本次派发起止窗口的 token 用量, 不可用时返回 null. */
async function usageOf(ctx, store, dispatch, identity) {
    if (typeof ctx.call !== "function") return null;
    const sid = store.sessionOfDispatch(dispatch) || identity.sessionID;
    if (!(sid > 0)) return null;
    try {
        return await ctx.call("session.usage", {
            session_id: sid,
            ...(dispatch.startedAt ? { since: new Date(dispatch.startedAt * 1000).toISOString() } : {}),
        });
    } catch {
        return null;
    }
}

/** 日志正文先存成宿主 Artifact, 再整笔归并; 重复提交返回原回执. */
export async function commit(ctx, store, identity, input, { notes = [], usage = null } = {}) {
    const submission = { ...input, submission_id: "pending" };
    submission.submission_id = `${identity.dispatchID}:${executionSubmissionHash(identity, submission)}`;
    const hosted = typeof ctx.call === "function";
    const resent = await duplicateExecutionSubmission(
        store,
        { ...identity, submissionID: submission.submission_id },
        submission,
    );
    if (hosted && !resent)
        for (const log of submission.logs ?? []) {
            if (!log.body) continue;
            const artifact = await ctx.call("artifact.create", {
                media_type: log.media_type || "text/plain",
                source: `motive:dispatch:${identity.dispatchID}:submission:${submission.submission_id}`,
                content: Buffer.from(logBody(log)).toString("base64"),
            });
            log.artifact_ref = artifact?.ref ?? null;
            log.hash = artifact?.sha256 ?? "";
        }
    return await store.reduceSubmission({ ...identity, submissionID: submission.submission_id }, submission, {
        notes,
        usage,
    });
}

export const text = (value) => (typeof value === "string" ? value.trim() : "");
const list = (value) => (Array.isArray(value) ? value : []);
export const refs = (value) => [...new Set(list(value).map(text).filter(Boolean))];
export const objectOf = (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {});
const STANCE_WORDS = {
    supports: "supports",
    support: "supports",
    supporting: "supports",
    支持: "supports",
    refutes: "refutes",
    refute: "refutes",
    refuting: "refutes",
    contradicts: "refutes",
    反驳: "refutes",
};
const remainingText = (item) =>
    typeof item === "string" ? text(item) : text(objectOf(item).subject) || text(objectOf(item).text);

/** task_finish 仅收摘要与剩余项, 误填的过程产物在此映射提示对应写回工具. */
const RECORD_TOOLS = {
    knowledge: "knowledge_create",
    resources: "ocellus__resource_create",
    knowledge_updates: "knowledge_invalidate",
    findings: "ocellus__finding_create",
};

export function normalizeFinish(input, { domain = true } = {}) {
    const source = objectOf(input);
    const notes = [];
    const summary = text(source.summary);
    const submission = {
        status: summary ? "succeeded" : "running",
        summary,
    };
    if (!domain) {
        for (const key of ["knowledge", "resources", "remaining"])
            if (list(source[key]).length) notes.push(`${key} omitted: this task only accepts a summary`);
        return { submission, notes };
    }
    for (const [key, tool] of Object.entries(RECORD_TOOLS))
        if (list(source[key]).length)
            notes.push(`${key} omitted from the receipt. Individual records are submitted with ${tool}.`);
    submission.remaining = [...new Set([...list(source.remaining), ...list(source.tasks)].map(remainingText))].filter(
        Boolean,
    );
    return { submission, notes };
}

/** 将写回工具入参转为提交通道格式: 摘录 (quote) 去重转为同批日志并关联资产. */
export function normalizeRecords(input) {
    const source = objectOf(input);
    const notes = [];
    const logs = [];
    const quoted = new Map();
    const evidence = (entry) => {
        const assets = entry.asset_refs !== undefined ? { asset_refs: refs(entry.asset_refs) } : {};
        const quote = text(entry.quote);
        let quoteLog;
        if (quote) {
            if (!quoted.has(quote)) {
                quoted.set(quote, logs.length);
                logs.push({ kind: "note", summary: clipText(quote, 80), body: quote });
            }
            quoteLog = quoted.get(quote);
            const log = logs[quoteLog];
            if (assets.asset_refs) log.asset_refs = [...new Set([...(log.asset_refs ?? []), ...assets.asset_refs])];
        }
        const logRefs = refs(entry.log_refs);
        return {
            ...(logRefs.length ? { log_refs: logRefs } : {}),
            ...(quoteLog !== undefined ? { quote_log: quoteLog } : {}),
            ...assets,
        };
    };
    const submission = { status: "running" };
    submission.knowledge = list(source.knowledge).flatMap((item, index) => {
        const entry = typeof item === "string" ? { claim: item } : objectOf(item);
        const claim = text(entry.claim);
        if (!claim) {
            notes.push(`knowledge[${index}] omitted: claim missing`);
            return [];
        }
        const given = text(entry.stance).toLowerCase();
        const stance = STANCE_WORDS[given];
        if (given && !stance)
            notes.push(
                `knowledge[${index}].stance: unrecognized value ${entry.stance}. Recorded without a stance. Accepted values are supports and refutes.`,
            );
        const refuted = refs(entry.refutes);
        const superseded = refs(entry.supersedes).filter((id) => {
            if (!refuted.includes(id)) return true;
            notes.push(
                `knowledge[${index}].supersedes: omitted ${id} because it also appears in refutes and was recorded as refuted`,
            );
            return false;
        });
        return [
            {
                claim,
                ...evidence(entry),
                ...(refuted.length ? { refutes: refuted } : {}),
                ...(superseded.length ? { supersedes: superseded } : {}),
                ...(text(entry.hypothesis_id) ? { hypothesis_ref: text(entry.hypothesis_id) } : {}),
                ...(stance ? { stance } : {}),
                ...(refs(entry.cites).length ? { cites: refs(entry.cites) } : {}),
                ...(text(entry.reason) ? { reason: text(entry.reason) } : {}),
            },
        ];
    });
    submission.knowledge_updates = list(source.knowledge_updates).flatMap((item) => {
        const entry = objectOf(item);
        if (!text(entry.id)) return [];
        return [{ id: text(entry.id), status: "invalid", reason: text(entry.reason), ...evidence(entry) }];
    });
    submission.logs = logs;
    return { submission, notes };
}

export function finishReceipt(receipt) {
    const { notes, returned, outcome, supplement: _supplement, ...rest } = receipt;
    return {
        persisted: true,
        ...rest,
        ...(outcome ? { task: outcome } : {}),
        ...(returned?.length
            ? {
                  returned,
                  returned_note:
                      "These records were not saved. A revised submission must cite the current evidence in basis through cites and identify the hypothesis_id where required. The most recent supported conclusion applies.",
              }
            : {}),
        ...(notes?.length ? { notes } : {}),
    };
}

const KNOWLEDGE_PROPERTIES = {
    claim: {
        type: "string",
        minLength: 1,
        description: "A claim about the subject that another reader can verify",
    },
    quote: {
        type: "string",
        description: "Verbatim excerpt from a command or output observed in this session that supports the claim",
    },
    refutes: { ...nodeIDs, description: "IDs of existing knowledge records contradicted by this evidence" },
    supersedes: { ...nodeIDs, description: "IDs of existing knowledge records that this more accurate claim replaces" },
    reason: {
        type: "string",
        description: "How the evidence refutes or supersedes an earlier claim, or supports or refutes the hypothesis",
    },
    hypothesis_id: {
        ...nodeID,
        description: "ID of the hypothesis under test. Optional when the task tests exactly one.",
    },
    stance: {
        type: "string",
        enum: ["supports", "refutes"],
        description: "Whether the evidence supports or refutes the hypothesis",
    },
    cites: {
        ...nodeIDs,
        description:
            "IDs of the evidence records already reviewed that support the current assessment, when the new conclusion conflicts with it",
    },
};

const FINISH_SCHEMA = {
    type: "object",
    properties: {
        dispatch_id: {
            ...nodeID,
            description: "dispatch_id identifying the assignment in the task input",
        },
        summary: {
            type: "string",
            description:
                "Final receipt for a reader who did not follow the work. It records what was done, the conclusion and what did not work. Providing it marks the task complete.",
        },
        remaining: {
            type: "array",
            items: { type: "string", minLength: 1 },
            description: "Unfinished work, leads or questions worth pursuing, one item per entry",
        },
    },
};

const RECORD_LOG_REFS = { ...nodeIDs, description: "IDs of existing logs that support this record" };

const WRITE_TOOLS = [
    {
        name: "knowledge_create",
        description:
            "Records an observation or conclusion, with optional references to existing logs or a verbatim excerpt.",
        field: "knowledge",
        properties: { ...KNOWLEDGE_PROPERTIES, log_refs: RECORD_LOG_REFS },
        required: ["claim"],
    },
    {
        name: "knowledge_supersede",
        description: "Replaces an existing knowledge record with a more accurate claim and records the reason.",
        field: "knowledge",
        supersede: true,
        properties: {
            knowledge_id: { ...nodeID, description: "ID of the knowledge record being replaced" },
            claim: { ...KNOWLEDGE_PROPERTIES.claim },
            reason: { type: "string", minLength: 1, description: "Why the new claim supersedes the previous one" },
        },
        required: ["knowledge_id", "claim", "reason"],
    },
    {
        name: "knowledge_invalidate",
        description: "Marks an existing knowledge record invalid and records the reason and supporting evidence.",
        field: "knowledge_updates",
        properties: {
            knowledge_id: { ...nodeID, description: "ID of the knowledge record to mark invalid" },
            reason: { type: "string", minLength: 1, description: "Why the knowledge record is invalid" },
            quote: { type: "string", description: "Verbatim tool output supporting the correction" },
            log_refs: RECORD_LOG_REFS,
        },
        required: ["knowledge_id", "reason"],
    },
    {
        name: "log_create",
        description: "Stores verbatim tool output and returns a log ID for use in knowledge records or findings.",
        field: "logs",
        properties: {
            quote: {
                type: "string",
                minLength: 1,
                description: "Verbatim tool output or command observed in this session",
            },
        },
        required: ["quote"],
    },
];

function writebackTools(stores) {
    return WRITE_TOOLS.map(({ name, description, field, properties, required, supersede = false }) => ({
        name,
        description,
        schema: {
            type: "object",
            properties: {
                dispatch_id: FINISH_SCHEMA.properties.dispatch_id,
                ...properties,
                asset_refs: { ...nodeIDs, description: "Optional IDs of assets associated with this record" },
            },
            required,
            additionalProperties: false,
        },
        readOnly: false,
        async call(ctx, input, env) {
            const { store, identity } = await writerFor(stores, env, ["executor", "recon"], input?.dispatch_id);
            for (const key of required) if (!text(input?.[key])) throw new Error(`${key} cannot be empty`);
            if (field === "knowledge_updates" && !(await store.knowledgeByID(input.knowledge_id)))
                throw new Error(await store.missingText(input.knowledge_id, "knowledge"));
            let submission;
            let notes = [];
            if (field === "logs") {
                const quote = text(input.quote);
                submission = {
                    status: "running",
                    logs: [
                        {
                            kind: "note",
                            summary: clipText(quote, 80),
                            body: quote,
                            ...(input.asset_refs !== undefined ? { asset_refs: refs(input.asset_refs) } : {}),
                        },
                    ],
                };
            } else {
                const entry = supersede
                    ? {
                          claim: input.claim,
                          reason: input.reason,
                          supersedes: [input.knowledge_id],
                          ...(input.asset_refs !== undefined ? { asset_refs: input.asset_refs } : {}),
                      }
                    : field === "knowledge_updates"
                      ? { ...input, id: input.knowledge_id }
                      : input;
                ({ submission, notes } = normalizeRecords({ [field]: [entry] }));
                if (supersede) submission.knowledge[0].supersede_required = true;
            }
            const receipt = await commit(ctx, store, identity, submission, { notes });
            const result = finishReceipt(receipt);
            if (supersede) {
                const newKnowledgeID = receipt.ids.knowledge[0];
                Object.assign(result, {
                    old_knowledge_id: input.knowledge_id,
                    new_knowledge_id: newKnowledgeID,
                    new_revision: (await store.knowledgeByID(newKnowledgeID)).revision,
                });
            }
            const output = JSON.stringify(result);
            return receipt.created ? { output, wake: AUTOMATOR.id } : output;
        },
    }));
}

export function executionTools(stores) {
    const reviewProperties = { ...submissionSchema.properties.goal_reviews.items.properties };
    delete reviewProperties.goal_id;
    delete reviewProperties.log_refs;
    reviewProperties.recommendation = {
        type: "string",
        enum: ["continue", "abandon", "uncertain"],
        description:
            "Goal review recommendation. Use continue for a worthwhile remaining route, abandon when the goal should be dropped, or uncertain when the evidence is inconclusive.",
    };
    return [
        ...writebackTools(stores),
        {
            name: "task_finish",
            description: "Submits a task receipt in summary.",
            schema: FINISH_SCHEMA,
            readOnly: false,
            async call(ctx, input, env) {
                const scope = await toolScope(stores, env);
                const givenID = String(input?.dispatch_id ?? "").trim();
                const justFinished =
                    scope.resident && !scope.dispatchID && givenID
                        ? await (async () => {
                              const lastID = (await scope.store.residentByLabel(scope.label))?.dispatchID;
                              if (lastID !== givenID) return null;
                              const last = await scope.store.dispatchByID(lastID);
                              return last?.status === "succeeded" ? last : null;
                          })()
                        : null;
                if (!justFinished) await checkDispatchID(scope, input?.dispatch_id);
                const { store, dispatch, identity } = justFinished
                    ? {
                          store: scope.store,
                          dispatch: justFinished,
                          identity: {
                              dispatchID: justFinished.nodeID,
                              sessionID: scope.sessionID,
                              run: justFinished.run,
                          },
                      }
                    : await identityFor(stores, env, ["executor", "recon", "reviewer"]);
                const domain = executes(dispatch.role);
                if (!domain && !["ready", "running"].includes(dispatch.status)) {
                    const last = await store.submissionForDispatch(dispatch.nodeID);
                    if (last)
                        return JSON.stringify({
                            persisted: true,
                            submissionID: last.submissionID,
                            created: false,
                            duplicate: true,
                            note: "The previous submission completed the task. No further finish is required.",
                        });
                }
                const calls = domain ? await callsOf(ctx, store, identity) : null;
                const { submission, notes } = normalizeFinish(await resolveInput(store, FINISH_SCHEMA, input), {
                    domain,
                });
                if (domain) submission.files = changedFiles(calls);
                const usage =
                    domain && submission.status === "succeeded" ? await usageOf(ctx, store, dispatch, identity) : null;
                const receipt = await commit(ctx, store, identity, submission, { notes, usage });
                const output = JSON.stringify(finishReceipt(receipt));
                const finished = domain && submission.status === "succeeded" && !receipt.supplement;
                return receipt.created && finished ? { output, wake: AUTOMATOR.id } : output;
            },
        },
        {
            name: "goal_review_submit",
            description:
                "Submits an independent goal review with a recommendation, supporting reasons and any remaining routes worth pursuing.",
            schema: {
                type: "object",
                properties: {
                    summary: { type: "string", description: "Optional one-sentence summary of the judgment" },
                    ...reviewProperties,
                },
            },
            readOnly: false,
            async call(ctx, input, env) {
                const { store, dispatch, identity } = await identityFor(stores, env, ["reviewer"]);
                const source = objectOf(input);
                const goalID = specOf((await store.taskByID(dispatch.taskID))?.spec).goalID;
                const review = {
                    goal_id: goalID,
                    reason: text(source.reason),
                    ...(text(source.recommendation) ? { recommendation: text(source.recommendation) } : {}),
                    suggestions: list(source.suggestions)
                        .filter((entry) => text(entry?.action))
                        .map((entry) => ({
                            action: text(entry.action),
                            reason: text(entry.reason) || text(entry.action),
                        })),
                };
                const receipt = await commit(ctx, store, identity, {
                    status: "succeeded",
                    summary: text(source.summary),
                    goal_reviews: [review],
                });
                const output = JSON.stringify({ persisted: true, ...receipt });
                return receipt.created ? { output, wake: AUTOMATOR.id } : output;
            },
        },
    ];
}
