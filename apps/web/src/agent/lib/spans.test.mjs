// 时间线已取到的历史段 (spans.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { cover, covers, gapsOf, keepTail, splitAtGaps } from "./spans.ts";

test("cover merges overlapping and adjacent spans and keeps the rest apart", () => {
    let spans = cover([], 154, 159);
    spans = cover(spans, 20, 25);
    assert.deepEqual(spans, [
        { lo: 20, hi: 25 },
        { lo: 154, hi: 159 },
    ]);
    spans = cover(spans, 148, 153);
    assert.deepEqual(spans, [
        { lo: 20, hi: 25 },
        { lo: 148, hi: 159 },
    ]);
    spans = cover(spans, 26, 147);
    assert.deepEqual(spans, [{ lo: 20, hi: 159 }]);
    assert.deepEqual(cover(spans, 160, 160), [{ lo: 20, hi: 160 }]);
    assert.deepEqual(cover(spans, 30, 29), spans, "an empty range changes nothing");
    assert.deepEqual(
        cover(
            [
                { lo: 0, hi: 5 },
                { lo: 10, hi: 12 },
                { lo: 20, hi: 30 },
            ],
            4,
            21,
        ),
        [{ lo: 0, hi: 30 }],
    );
});

test("gaps lie between spans, top to bottom", () => {
    const spans = [
        { lo: 0, hi: 5 },
        { lo: 20, hi: 25 },
        { lo: 154, hi: 159 },
    ];
    assert.deepEqual(gapsOf(spans), [
        { after: 5, before: 20 },
        { after: 25, before: 154 },
    ]);
    assert.deepEqual(gapsOf([{ lo: 3, hi: 9 }]), []);
    assert.ok(covers(spans, 22) && !covers(spans, 6) && !covers(spans, 160));
});

test("items split at gaps; notes after a message stay with it", () => {
    const items = [{ seq: -1 }, { seq: 0 }, { seq: 5 }, { seq: 20 }, { seq: 25 }, { seq: 25 }, { seq: 154 }];
    const parts = splitAtGaps(items, [
        { after: 5, before: 20 },
        { after: 25, before: 154 },
    ]);
    assert.deepEqual(
        parts.map((p) => p.map((i) => i.seq)),
        [[-1, 0, 5], [20, 25, 25], [154]],
    );
    assert.deepEqual(splitAtGaps(items, []), [items]);
});

test("a session left keeps the tail of its last span only", () => {
    const messages = [0, 1, 2, 20, 21, 22, 23].map((seq) => ({ seq }));
    const spans = [
        { lo: 0, hi: 2 },
        { lo: 20, hi: 23 },
    ];
    assert.deepEqual(keepTail(messages, spans, 10), { messages: messages.slice(3), spans: [{ lo: 20, hi: 23 }] });
    assert.deepEqual(keepTail(messages, spans, 2), {
        messages: [{ seq: 22 }, { seq: 23 }],
        spans: [{ lo: 22, hi: 23 }],
    });
    assert.deepEqual(keepTail([], [], 5), { messages: [], spans: [] });
});
