// 通知的判定与合并 (notify-core): node --test 直接跑 (Node 去掉 notify-core.ts 里的类型).
import assert from "node:assert/strict";
import { mock, test } from "node:test";
import { advance, baseline, coalescer, summarize } from "./notify-core.ts";

const at = (minute) => `2026-11-12T08:${String(minute).padStart(2, "0")}:00Z`;
const ms = (minute) => Date.parse(at(minute));
const t = (key, vars = {}) => `${key}${Object.keys(vars).length ? JSON.stringify(vars) : ""}`;

test("the first fetch only aligns the position: it takes the recorded one, the latest of this batch and the latest of the moment", () => {
    assert.deepEqual(baseline(null, [{ id: "1/3", title: "f", at: at(5) }], ms(1)), { at: ms(5) });
    assert.deepEqual(baseline({ at: ms(9) }, [{ id: "7", title: "r", at: at(5) }], ms(1)), { at: ms(9) });
    assert.deepEqual(baseline(null, [], ms(3)), { at: ms(3) });
});

test("after that only items past the position are new, earliest first", () => {
    const finding = advance({ at: ms(10) }, [
        { id: "9", title: "最新", at: at(14) },
        { id: "8", title: "较新", at: at(12) },
        { id: "7", title: "旧", at: at(10) },
    ]);
    assert.deepEqual(
        finding.fresh.map((i) => i.id),
        ["8", "9"],
    );
    assert.deepEqual(finding.next, { at: ms(14) });
    // 位置挪过去之后 (这个标签页或别的标签页挪的), 同一件不重复提醒
    assert.deepEqual(advance(finding.next, [{ id: "9", title: "最新", at: at(14) }]).fresh, []);
    const later = advance({ at: ms(30) }, [{ id: "1/5", title: "发现", at: at(40) }]);
    assert.equal(later.fresh.length, 1);
    assert.deepEqual(advance(later.next, [{ id: "1/5", title: "发现", at: at(40) }]).fresh, []);
});

const places = {
    itemHref: (kind, item) => `/${kind}/${item.id}`,
    workspaceName: (id) => (id === 2 ? "供应商尽调" : undefined),
};

test("merges into one notification: the title follows the count, the body lists at most three, newest first, and says how many more; one item links to itself, several to the newest", () => {
    const one = summarize("finding", [{ id: "7", title: "交付记录", workspace: 2 }], t, places);
    assert.deepEqual(one, {
        kind: "finding",
        title: 'notify.finding.title{"count":1}',
        body: "交付记录 · 供应商尽调",
        target: "/finding/7",
    });
    const items = [1, 2, 3, 4, 5].map((n) => ({ id: `1/${n}`, title: `发现 ${n}` }));
    const many = summarize("finding", items, t, places);
    assert.equal(many.body, ["发现 5", "发现 4", "发现 3", 'notify.more{"count":2}'].join("\n"));
    assert.equal(many.target, "/finding/1/5", "several items open the newest");
});

test("batching: items wait a while from the first and merge into a batch", () => {
    mock.timers.enable({ apis: ["setTimeout"] });
    try {
        const out = [];
        const c = coalescer(4000, (kind, items) => out.push([kind, items.map((i) => i.id)]));
        c.push("finding", [{ id: "1", title: "a" }]);
        mock.timers.tick(2000);
        c.push("finding", [{ id: "2", title: "b" }]);
        mock.timers.tick(2000);
        assert.deepEqual(out, [["finding", ["1", "2"]]]);
        c.push("finding", []);
        c.push("finding", [{ id: "k1", title: "d" }]);
        c.dispose();
        mock.timers.tick(10000);
        assert.equal(out.length, 1, "卸载后不再交出攒着的");
    } finally {
        mock.timers.reset();
    }
});
