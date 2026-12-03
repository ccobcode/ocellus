// AskUserQuestion 的回答 (question-answer.ts): 表单写成一行, 卡片拆回选项与自己写的. node --test 直接跑.
import assert from "node:assert/strict";
import { test } from "node:test";
import { answersOf, joinAnswer, splitAnswer } from "./question-answer.ts";

const single = { options: [{ label: "date-fns" }, { label: "Day.js" }] };
const multi = { multiSelect: true, options: [{ label: "Auth" }, { label: "Auth, SSO" }, { label: "Logs" }] };

test("an answer splits back into the options and the own text the form joined", () => {
    for (const [q, chosen, own] of [
        [single, ["Day.js"], ""],
        [single, [], "luxon"],
        [multi, ["Logs", "Auth, SSO"], ""],
        [multi, ["Auth"], "audit, too"],
        [multi, [], "none of these"],
    ]) {
        const back = splitAnswer(q, joinAnswer(q, chosen, own));
        assert.deepEqual(
            back,
            { chosen: q.options.map((o) => o.label).filter((l) => chosen.includes(l)), own },
            JSON.stringify({ chosen, own }),
        );
    }
});

test("answers come from the tool result's JSON; a cancelled or failed result has none", () => {
    assert.deepEqual(answersOf(JSON.stringify({ questions: [], answers: { "Which?": "Day.js" } }, null, 2)), {
        "Which?": "Day.js",
    });
    assert.equal(answersOf("The user question was cancelled."), null);
    assert.equal(answersOf(undefined), null);
});
