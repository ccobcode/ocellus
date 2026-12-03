// 执行提交: 写回工具与交卷在内部组装的幂等信封. 校验 -> 一笔事务里写节点, 关系与状态, 任一处失败整笔回滚; 认不出的引用去掉, 写进回执的 notes.
import { createHash } from "node:crypto";
import { LOG_KINDS, STANCE_STATE, STANCES, canonical, claimKey, clipText, isValid, now } from "./model.js";
import { ID } from "./codes.js";
import { filterSerial } from "./serial.js";
import { executes, slotOf } from "./templates.js";

const DOMAIN_ARRAYS = ["logs", "knowledge", "knowledge_updates", "goal_reviews"];
/** 含 quote_log 索引的提交项 (指向本次提交 logs 数组的对应下标). */
const QUOTING = ["knowledge", "knowledge_updates"];
const text = (value) => String(value ?? "").trim();
const unique = (values) => [...new Set(values)];

/** 计算提交内容哈希 (排除正文派生的 artifact_ref/hash, 纳入 dispatchID 与执行轮次 run). */
export function executionSubmissionHash(identity, submission) {
    const { submission_id: _id, ...content } = submission;
    const hashable = {
        ...content,
        logs: (submission.logs ?? []).map((log) => {
            if (!log.body) return log;
            const { artifact_ref: _ref, hash: _hash, ...rest } = log;
            return rest;
        }),
    };
    const scope = { dispatchID: identity.dispatchID, ...(identity.run >= 1 ? { run: identity.run } : {}) };
    return createHash("sha256")
        .update(JSON.stringify(canonical({ ...scope, submission: hashable })))
        .digest("hex");
}

export const logBody = (log) => {
    const command = text(log.command);
    const body = log.body || log.excerpt || log.path || "";
    return command ? [`$ ${command}`, body].filter(Boolean).join("\n") : body;
};

function requireObject(value, label) {
    if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error(`${label} must be an object`);
    return value;
}
function rejectUnknownFields(value, schema, label) {
    const unknown = Object.keys(value).filter((key) => !(key in schema.properties));
    if (unknown.length)
        throw new Error(
            `${label} does not accept ${unknown.join(", ")}. Available fields: ${Object.keys(schema.properties).join(", ")}`,
        );
}
function requireText(value, label) {
    if (!text(value)) throw new Error(`${label} cannot be empty`);
    return text(value);
}
function validateRefs(value, label) {
    if (value === undefined) return [];
    if (!Array.isArray(value) || value.some((ref) => typeof ref !== "string" || !text(ref)))
        throw new Error(`${label} must be an array of node IDs`);
    return [...new Set(value)];
}
function persistedID(value, label) {
    if (typeof value !== "string" || !text(value)) throw new Error(`${label} must be a node ID`);
    return text(value);
}

/** 字段, 类型与状态的机械校验; 返回规范化后的副本 (数组补齐, 状态小写). */
export function validateExecutionSubmission(input) {
    const source = requireObject(input, "Execution submission");
    rejectUnknownFields(source, submissionSchema, "Execution submission");
    const out = structuredClone(source);
    out.status = text(out.status).toLowerCase();
    requireText(out.submission_id, "submission_id");
    if (!["succeeded", "running"].includes(out.status))
        throw new Error(
            `Invalid status=${JSON.stringify(source.status)}. Expected succeeded (completion receipt) or running (outputs only, task continues).`,
        );
    for (const key of DOMAIN_ARRAYS) {
        if (out[key] !== undefined && !Array.isArray(out[key])) throw new Error(`${key} must be an array`);
        out[key] = (out[key] ?? []).map((item, index) => {
            requireObject(item, `${key}[${index}]`);
            if (key === "knowledge") delete item.status;
            rejectUnknownFields(item, submissionSchema.properties[key].items, `${key}[${index}]`);
            if (item.asset_refs !== undefined)
                item.asset_refs = validateRefs(item.asset_refs, `${key}[${index}].asset_refs`);
            return item;
        });
    }
    if (out.hypothesis_ref !== undefined) persistedID(out.hypothesis_ref, "hypothesis_ref");
    for (const [index, log] of out.logs.entries()) {
        log.kind = text(log.kind || "command").toLowerCase();
        if (!LOG_KINDS.includes(log.kind)) throw new Error(`logs[${index}].kind must be one of ${LOG_KINDS.join("/")}`);
        if (!["body", "artifact_ref", "command", "path", "excerpt"].some((field) => text(log[field])))
            throw new Error(
                `logs[${index}] is empty. At least one of body, artifact_ref, command, path or excerpt is required.`,
            );
        if (log.artifact_ref && !/^artifact:[1-9]\d*$/.test(text(log.artifact_ref)))
            throw new Error("artifact_ref must be a host-issued artifact:<positive integer>");
    }
    for (const key of QUOTING)
        for (const [index, item] of out[key].entries())
            if (
                item.quote_log !== undefined &&
                !(Number.isInteger(item.quote_log) && item.quote_log >= 0 && item.quote_log < out.logs.length)
            )
                throw new Error(`${key}[${index}].quote_log is not an index into logs in this submission`);
    for (const [index, knowledge] of out.knowledge.entries()) {
        requireText(knowledge.claim, `knowledge[${index}].claim`);
        knowledge.log_refs = validateRefs(knowledge.log_refs, `knowledge[${index}].log_refs`);
        if (knowledge.hypothesis_ref !== undefined)
            persistedID(knowledge.hypothesis_ref, `knowledge[${index}].hypothesis_ref`);
        for (const relation of ["refutes", "supersedes", "cites"])
            knowledge[relation] = validateRefs(knowledge[relation], `knowledge[${index}].${relation}`);
        knowledge.supersedes = knowledge.supersedes.filter((ref) => !knowledge.refutes.includes(ref));
        if (knowledge.stance !== undefined && !STANCES[knowledge.stance])
            throw new Error(`knowledge[${index}].stance must be supports or refutes`);
    }
    for (const [index, update] of out.knowledge_updates.entries()) {
        persistedID(update.id, `knowledge_updates[${index}].id`);
        if (update.status !== "invalid")
            throw new Error("Existing knowledge can be marked invalid. Its body cannot be edited in place.");
        update.log_refs = validateRefs(update.log_refs, `knowledge_updates[${index}].log_refs`);
        update.reason = text(update.reason);
    }
    if (
        out.remaining !== undefined &&
        (!Array.isArray(out.remaining) || out.remaining.some((item) => typeof item !== "string"))
    )
        throw new Error("remaining must be an array of strings");
    out.remaining = (out.remaining ?? []).map(text).filter(Boolean);
    if (out.files !== undefined && (!Array.isArray(out.files) || out.files.some((item) => typeof item !== "string")))
        throw new Error("files must be an array of strings");
    out.files = unique((out.files ?? []).map(text).filter(Boolean));
    for (const [index, review] of out.goal_reviews.entries()) {
        persistedID(review.goal_id, `goal_reviews[${index}].goal_id`);
        if (review.recommendation !== undefined) review.recommendation = text(review.recommendation) || undefined;
        review.reason = text(review.reason);
        review.log_refs = validateRefs(review.log_refs, `goal_reviews[${index}].log_refs`);
        review.suggestions ??= [];
        if (!Array.isArray(review.suggestions)) throw new Error(`goal_reviews[${index}].suggestions must be an array`);
        for (const [n, suggestion] of review.suggestions.entries()) {
            const label = `goal_reviews[${index}].suggestions[${n}]`;
            requireObject(suggestion, label);
            rejectUnknownFields(
                suggestion,
                submissionSchema.properties.goal_reviews.items.properties.suggestions.items,
                label,
            );
            requireText(suggestion.action, `${label}.action`);
            requireText(suggestion.reason, `${label}.reason`);
        }
    }
    return out;
}

async function duplicateOf(store, identity, submission, payloadHash) {
    const duplicate = await store.submissionByID(identity.submissionID);
    if (duplicate) {
        if (duplicate.payloadHash !== payloadHash)
            throw new Error("The same submission_id cannot identify different content");
        return duplicate;
    }
    return (await store.submissionsForDispatch(identity.dispatchID)).find((item) => item.payloadHash === payloadHash);
}
const payloadHashOf = async (store, identity, submission) =>
    executionSubmissionHash(
        { ...identity, run: identity.run ?? (await store.dispatchByID(identity.dispatchID))?.run ?? 0 },
        submission,
    );
export async function duplicateExecutionSubmission(store, identity, input) {
    let submission;
    try {
        submission = validateExecutionSubmission(input);
    } catch {
        return false;
    }
    return Boolean(await duplicateOf(store, identity, submission, await payloadHashOf(store, identity, submission)));
}
async function mergePayload(store, submissionID, fields) {
    const row = await store._get(
        "SELECT payload FROM execution_submissions WHERE workspace_id=$ws AND submission_id=?",
        submissionID,
    );
    await store.patch(
        "execution_submissions",
        { submission_id: submissionID },
        { payload: { ...row.payload, ...fields } },
    );
}

/** 同一事务归并提交, 引用与状态; 相同内容重试返回原回执. */
export async function reduceExecutionSubmission(store, identity, input, { notes: given = [], usage = null } = {}) {
    const submission = validateExecutionSubmission(input);
    const { dispatchID, sessionID = 0, submissionID } = identity;
    requireText(submissionID, "submission_id");
    const run = identity.run ?? (dispatchID ? (await store.dispatchByID(dispatchID))?.run : 0) ?? 0;
    const payloadHash = await payloadHashOf(store, { ...identity, run }, submission);
    return await store._transaction(async () => {
        const duplicate = await duplicateOf(store, identity, submission, payloadHash);
        if (duplicate)
            return {
                ...duplicate.payload?.receipt,
                submissionID: duplicate.submissionID,
                created: false,
                duplicate: true,
            };
        const dispatch = dispatchID ? await store.dispatchByID(dispatchID) : null;
        const direct = !dispatch;
        const dropped = [];
        if (dispatchID && !dispatch) dropped.push("This dispatch was removed. Only outputs were recorded.");
        if (direct && submission.status !== "running")
            dropped.push(`No active dispatch. The outcome (${submission.status}) was not recorded.`);
        const supplement = !direct && !["ready", "running"].includes(dispatch.status);
        const otherWrites = ["logs", "knowledge", "knowledge_updates", "remaining"];
        const slot = direct ? null : slotOf(dispatch.role);
        if (supplement && !executes(dispatch.role))
            throw new Error(
                `${await store.labelOf(dispatch.taskID)} has ended (${dispatch.status}) and cannot accept another submission`,
            );
        if (slot === "reviewer") {
            if (otherWrites.some((key) => submission[key].length))
                throw new Error("The reviewer may only read the graph and submit goal_reviews");
            if (submission.status === "succeeded" && submission.goal_reviews.length !== 1)
                throw new Error("Each reviewer submission must contain one goal_reviews entry");
        } else if (submission.goal_reviews.length) throw new Error("Only the reviewer may submit a goal review");
        const producerSessionID = sessionID || dispatch?.sessionID;
        if (!producerSessionID) throw new Error("Execution submissions must be bound to an execution session");
        const createdBy = { kind: "session", id: producerSessionID, role: dispatch?.role ?? null };
        const by = { createdBy, sourceSubmissionID: submissionID };
        const timestamp = now();
        const notes = [...given, ...dropped];
        for (const key of DOMAIN_ARRAYS)
            for (const [index, item] of submission[key].entries())
                if (item.asset_refs !== undefined) {
                    const known = await store.knownAssetRefs(item.asset_refs, `${key}[${index}].asset_refs`);
                    item.asset_refs = known.ids;
                    notes.push(...known.notes);
                }
        await store.createSubmission({
            submission_id: submissionID,
            dispatch_id: dispatch ? dispatchID : null,
            status: supplement || direct ? "running" : submission.status,
            summary: text(submission.summary),
            payload: {
                ...submission,
                ...(supplement ? { supplement: true } : {}),
            },
            payload_hash: payloadHash,
            created_at: timestamp,
            updated_at: timestamp,
            session_id: producerSessionID,
        });
        const ids = { logs: [], knowledge: [], goalReviews: [] };
        const softRefs = async (kind, givenRefs, label) =>
            await filterSerial(givenRefs ?? [], async (ref) => {
                if ((await store.nodeByID(ref))?.nodeType === kind) return true;
                notes.push(`${label}: omitted ${ref} (${await store.missingText(ref, kind)})`);
                return false;
            });
        const logsOf = async (item, label) =>
            unique([
                ...(await softRefs("log", item.log_refs, `${label}.log_refs`)),
                ...(item.quote_log !== undefined ? [ids.logs[item.quote_log]] : []),
            ]);
        const relate = async (sourceNodeID, kind, targetNodeID, reason = "") =>
            await store.relate({ sourceNodeID, kind, targetNodeID, ...by, reason });

        for (const log of submission.logs) {
            const id = await store.createLog({
                artifactRef: log.artifact_ref || null,
                kind: log.kind,
                summary: log.summary,
                body: logBody(log),
                mediaType: log.media_type,
                artifactHash: log.hash,
                observedAt: log.observed_at ?? null,
                source: Object.fromEntries(
                    ["path", "lines", "excerpt"].filter((key) => log[key]).map((key) => [key, log[key]]),
                ),
                createdBy,
            });
            await store.linkAssets(id, log.asset_refs ?? [], by);
            ids.logs.push(id);
        }
        const investigated = direct ? [] : (await store.targetsOf(dispatch.taskID)).hypotheses;
        const earlier = new Map(
            (
                await Array.fromAsync(
                    direct ? [] : await store.dispatchKnowledgeIDs(dispatchID),
                    async (id) => await store.knowledgeByID(id),
                )
            )
                .filter((item) => isValid(item))
                .map((item) => [claimKey(item.claim), item.nodeID]),
        );
        const merged = [];
        const returned = [];
        const hypothesisOf = async (knowledge, label) => {
            if (knowledge.hypothesis_ref) {
                if (await store.hypothesisByID(knowledge.hypothesis_ref)) return knowledge.hypothesis_ref;
                notes.push(
                    `${label}.hypothesis_id: omitted ${knowledge.hypothesis_ref} (${await store.missingText(knowledge.hypothesis_ref, "hypothesis")})`,
                );
                return null;
            }
            if (submission.hypothesis_ref && (await store.hypothesisByID(submission.hypothesis_ref)))
                return submission.hypothesis_ref;
            return investigated.length === 1 ? investigated[0] : null;
        };
        for (const [index, knowledge] of submission.knowledge.entries()) {
            const label = `knowledge[${index}]`;
            const claim = text(knowledge.claim);
            const hypothesisID = await hypothesisOf(knowledge, label);
            const stance = knowledge.stance ?? null;
            if (stance && !hypothesisID && !knowledge.hypothesis_ref) {
                if (investigated.length > 1) {
                    returned.push({
                        claim,
                        reason: "hypothesis_id is required because this task tests multiple hypotheses",
                    });
                    continue;
                }
                notes.push(
                    `${label}.stance: no hypothesis_id and no hypothesis under test. Recorded without a stance.`,
                );
            }
            const invalidating = await filterSerial(
                unique([...knowledge.refutes, ...knowledge.supersedes]),
                async (id) => isValid(await store.knowledgeByID(id)),
            );
            if (stance && hypothesisID) {
                const hypothesis = await store.hypothesisByID(hypothesisID);
                const basis = (await store.hypothesisBasis(hypothesisID)).filter((id) => !invalidating.includes(id));
                if (hypothesis.status !== STANCE_STATE[stance] && basis.some((id) => !knowledge.cites.includes(id))) {
                    returned.push({
                        claim,
                        hypothesis_id: hypothesisID,
                        reason: `This claim ${stance} a hypothesis whose current status is ${hypothesis.status}, contrary to that assessment.`,
                        basis: await Array.fromAsync(basis, async (id) => ({
                            id,
                            claim: clipText((await store.knowledgeByID(id))?.claim, 120),
                        })),
                    });
                    continue;
                }
            }
            const logRefs = await logsOf(knowledge, label);
            const key = claimKey(knowledge.claim);
            const same = knowledge.supersedes.length ? null : earlier.get(key);
            let id = same;
            if (same) {
                const offset = (await store.knowledgeLogIDs(same)).length;
                const known = new Set(await store.knowledgeLogIDs(same));
                await store.addReferences(
                    same,
                    logRefs
                        .filter((ref) => !known.has(ref))
                        .map((ref, position) => ({ kind: "log", id: ref, role: "basis", position: offset + position })),
                    by,
                );
                merged.push({ claim: knowledge.claim, knowledge_id: same });
            } else {
                id = await store.createKnowledge({
                    claim: knowledge.claim,
                    statusReason: knowledge.status_reason,
                    observedAt: knowledge.observed_at ?? timestamp,
                    createdBy,
                    references: logRefs.map((ref, position) => ({ kind: "log", id: ref, role: "basis", position })),
                    sourceSubmissionID: submissionID,
                    sourceReason: hypothesisID ? "" : text(knowledge.reason),
                });
                earlier.set(key, id);
                ids.knowledge.push(id);
                await store.emit("knowledge.created", id);
            }
            await store.linkAssets(id, knowledge.asset_refs ?? [], by);
            for (const relation of ["refutes", "supersedes"])
                for (const oldID of knowledge[relation]) {
                    const old = await store.knowledgeByID(oldID);
                    if (!old || !isValid(old)) {
                        if (knowledge.supersede_required)
                            throw new Error(
                                `${oldID} ${old ? "is invalid or already superseded and cannot be superseded again" : "does not exist"}`,
                            );
                        notes.push(`${label}.${relation}: omitted ${oldID} (${old ? "invalid" : "missing"})`);
                        continue;
                    }
                    const refuting = relation === "refutes";
                    if (!refuting) {
                        await store._supersedeKnowledge({
                            newID: id,
                            oldID,
                            reason: text(knowledge.reason),
                            by,
                        });
                        await store._settleHypothesesOf(oldID, timestamp);
                        continue;
                    }
                    await store.update(oldID, {
                        status: "invalid",
                        status_reason: `Refuted by new knowledge: ${text(knowledge.claim)}`,
                        updated_at: timestamp,
                    });
                    const offset = (await store.knowledgeLogIDs(oldID)).length;
                    await store.addReferences(
                        oldID,
                        logRefs.map((ref, position) => ({
                            kind: "log",
                            id: ref,
                            role: "basis",
                            position: offset + position,
                        })),
                        by,
                    );
                    await relate(id, relation, oldID, text(knowledge.reason));
                    await store.emit("knowledge.refuted", oldID);
                    await store._settleHypothesesOf(oldID, timestamp);
                }
            if (hypothesisID)
                await store._applyStance({
                    knowledgeID: id,
                    hypothesisID,
                    stance,
                    by,
                    reason: text(knowledge.reason),
                    at: timestamp,
                });
        }
        for (const update of submission.knowledge_updates) {
            const knowledge = await store.knowledgeByID(update.id);
            if (!knowledge || !isValid(knowledge)) {
                notes.push(`knowledge_updates: omitted ${update.id} (${knowledge ? "invalid" : "missing"})`);
                continue;
            }
            const logIDs = await logsOf(update, "knowledge_updates");
            await store.update(update.id, {
                status: "invalid",
                status_reason: text(update.reason),
                updated_at: timestamp,
            });
            const offset = (await store.knowledgeLogIDs(update.id)).length;
            await store.addReferences(
                update.id,
                logIDs.map((id, position) => ({ kind: "log", id, role: "basis", position: offset + position })),
                by,
            );
            await store.linkAssets(update.id, update.asset_refs ?? [], by);
            await store.emit("knowledge.refuted", update.id);
            await store._settleHypothesesOf(update.id, timestamp);
        }
        for (const review of submission.goal_reviews) {
            ids.goalReviews.push(
                await store._createGoalReview({
                    goalID: review.goal_id,
                    dispatchID,
                    recommendation: review.recommendation,
                    reason: review.reason,
                    suggestions: review.suggestions,
                    logIDs: await softRefs("log", review.log_refs, "goal_reviews.log_refs"),
                    sessionID: producerSessionID,
                    sourceSubmissionID: submissionID,
                    notes,
                }),
            );
        }
        if (notes.length || returned.length) await mergePayload(store, submissionID, { notes, returned });
        if (dispatch)
            for (const nodeID of Object.values(ids).flat())
                await store.relate({
                    sourceNodeID: dispatch.taskID,
                    kind: "produces",
                    targetNodeID: nodeID,
                    createdBy,
                    sourceSubmissionID: submissionID,
                });
        if (ids.logs.length || merged.length || submission.files?.length || ids.goalReviews.length)
            await store.emit(
                "artifacts.recorded",
                null,
                `artifacts.recorded:${submissionID}`,
                {
                    submission_id: submissionID,
                    dispatch_id: dispatchID,
                    task_id: dispatch?.taskID ?? null,
                    session_id: producerSessionID,
                    knowledge_ids: merged.map((item) => item.knowledge_id),
                    log_ids: ids.logs,
                    files: submission.files,
                    reviews: ids.goalReviews,
                },
                { kind: "session", id: producerSessionID },
            );
        const checks = {
            ...(merged.length ? { merged } : {}),
            ...(returned.length ? { returned } : {}),
            ...(notes.length ? { notes } : {}),
        };
        const done = async (outcome, extra = {}) => {
            const receipt = { ...extra, ids, outcome, ...checks };
            await mergePayload(store, submissionID, { receipt });
            return { submissionID, created: true, duplicate: false, ...receipt };
        };
        if (supplement) {
            if (submission.remaining.length) await store._addRemaining(dispatch.taskID, submission.remaining);
            return await done(
                SUPPLEMENT_OUTCOME[dispatch.status] ??
                    "Task ended. This submission was recorded as supplementary material.",
                {
                    supplement: true,
                },
            );
        }
        const status = submission.status;
        if (direct) return await done();
        if (status === "running") {
            await store.clearDispatchRetry(dispatchID);
            return await done("In progress: outputs recorded. Completion receipt pending.");
        }
        const summaryText = text(submission.summary);
        await store.patch(
            "dispatches",
            { node_id: dispatchID },
            {
                status: "succeeded",
                error: "",
                result: summaryText,
                end_reason: summaryText,
                ended_at: timestamp,
                updated_at: timestamp,
            },
        );
        await store.update(dispatch.taskID, {
            status: "completed",
            result: summaryText,
            receipt: executes(dispatch.role)
                ? {
                      summary: summaryText,
                      remaining: submission.remaining,
                      dispatch_id: dispatchID,
                      submission_id: submissionID,
                      at: timestamp,
                  }
                : null,
            updated_at: timestamp,
        });
        await store.clearDispatchRetry(dispatchID);
        await store.emit(
            "task.completed",
            dispatch.taskID,
            await store._outcomeKey("task.completed", dispatch.taskID, dispatch),
            {
                dispatch_id: dispatchID,
                ...(usage ? { usage } : {}),
            },
        );
        return await done("Complete: receipt received");
    });
}

const SUPPLEMENT_OUTCOME = {
    succeeded: "Already complete: receipt received earlier. This submission was recorded as supplementary material.",
    failed: "Task ended. This submission was recorded as supplementary material.",
};

const idSchema = (description) => ({ type: "string", minLength: 1, description, [ID]: true });
const nodeRefsSchema = {
    type: "array",
    items: idSchema("Existing node ID"),
};
const QUOTE_LOG = {
    type: "integer",
    minimum: 0,
    description: "Index of the log containing the excerpt in this submission's logs array",
};
const objectSchema = (properties, required = []) => ({
    type: "object",
    properties,
    required,
    additionalProperties: false,
});
const arraySchema = (items) => ({ type: "array", items });
export const submissionSchema = objectSchema(
    {
        submission_id: { type: "string", minLength: 1, description: "Unique idempotency key for this submission" },
        status: {
            type: "string",
            enum: ["succeeded", "running"],
            description:
                "Derived from the submission. A summary receipt sets succeeded, and outputs alone set running.",
        },
        summary: { type: "string", description: "Receipt describing the work, conclusions and unsuccessful attempts" },
        remaining: {
            type: "array",
            items: { type: "string" },
            description: "Remaining work, one item per entry, saved with the receipt",
        },
        files: {
            type: "array",
            items: { type: "string" },
            description:
                "Files modified with file tools by the execution session or its children, populated from tool call records",
        },
        hypothesis_ref: idSchema(
            "Hypothesis tested by this submission's knowledge, used when the record omits hypothesis_ref",
        ),
        logs: arraySchema(
            objectSchema({
                asset_refs: nodeRefsSchema,
                command: {
                    type: "string",
                    description: "Verbatim command, stored at the beginning of the log body",
                },
                path: {
                    type: "string",
                    description: "File path read, retained as a source location",
                },
                excerpt: {
                    type: "string",
                    minLength: 1,
                    description: "Verbatim excerpt from tool output",
                },
                body: {
                    type: "string",
                    description:
                        "Original observation. Excerpts preserve the source text, with inference distinguished from observation.",
                },
                lines: { type: "string", description: "Line numbers for file evidence, such as 12 or 12-18" },
                artifact_ref: { type: "string", pattern: "^artifact:[1-9]\\d*$" },
                kind: {
                    type: "string",
                    enum: LOG_KINDS,
                    default: "command",
                    description:
                        "Log kind: command for commands or tool output, http for HTTP responses, file for file or source observations, note for excerpts and reasoning, and user for user material",
                },
                summary: { type: "string" },
                media_type: { type: "string" },
                hash: { type: "string" },
                observed_at: { type: "integer" },
            }),
        ),
        knowledge: arraySchema(
            objectSchema(
                {
                    asset_refs: nodeRefsSchema,
                    claim: {
                        type: "string",
                        minLength: 1,
                        description: "A specific claim supported by logs. Immutable after creation.",
                    },
                    status_reason: { type: "string" },
                    log_refs: {
                        ...nodeRefsSchema,
                        description: "IDs of existing logs supporting this knowledge",
                    },
                    quote_log: QUOTE_LOG,
                    hypothesis_ref: idSchema(
                        "Hypothesis under test. Defaults to the task's hypothesis when it has exactly one.",
                    ),
                    stance: {
                        type: "string",
                        enum: Object.keys(STANCES),
                        description: "supports or refutes. Omitting the stance leaves the hypothesis state unchanged.",
                    },
                    cites: {
                        ...nodeRefsSchema,
                        description:
                            "Existing evidence for the current assessment reviewed before submitting a conflicting conclusion",
                    },
                    refutes: {
                        ...nodeRefsSchema,
                        description: "Knowledge records refuted by the new claim and marked invalid",
                    },
                    supersedes: {
                        ...nodeRefsSchema,
                        description: "Knowledge records superseded by the new claim and linked in its revision history",
                    },
                    supersede_required: { type: "boolean" },
                    reason: { type: "string", description: "Notes on verification or execution" },
                    observed_at: { type: "integer" },
                },
                ["claim"],
            ),
        ),
        knowledge_updates: arraySchema(
            objectSchema(
                {
                    asset_refs: nodeRefsSchema,
                    id: idSchema("Knowledge record to mark invalid"),
                    status: { type: "string", enum: ["invalid"] },
                    log_refs: nodeRefsSchema,
                    quote_log: QUOTE_LOG,
                    reason: { type: "string" },
                },
                ["id", "status"],
            ),
        ),
        goal_reviews: arraySchema(
            objectSchema(
                {
                    goal_id: idSchema("Goal being reviewed"),
                    recommendation: {
                        type: "string",
                        enum: ["continue", "abandon", "uncertain"],
                        description:
                            "Recommendation: continue when actionable routes remain, abandon when covered routes are ruled out, or uncertain when evidence is inconclusive",
                    },
                    reason: { type: "string", description: "Supporting rationale for the review" },
                    log_refs: nodeRefsSchema,
                    suggestions: {
                        ...arraySchema(
                            objectSchema(
                                {
                                    action: {
                                        type: "string",
                                        minLength: 1,
                                        description: "Next actionable investigation",
                                    },
                                    reason: {
                                        type: "string",
                                        minLength: 1,
                                        description: "Why this route is worth pursuing",
                                    },
                                },
                                ["action", "reason"],
                            ),
                        ),
                        description: "Follow-up investigation routes proposed by the reviewer",
                    },
                },
                ["goal_id"],
            ),
        ),
    },
    ["submission_id", "status"],
);
