import assert from "node:assert/strict";
import { test } from "node:test";
import { searchKeywords } from "./keywords.ts";

test("keywords match any word, ignoring case, and rank rows with more hits first", () => {
    const rows = ["alpha", "beta", "Alpha and Beta", "gamma"];
    const search = (q) => searchKeywords(rows, q, (row) => row);
    assert.deepEqual(search(""), rows);
    assert.deepEqual(search("  "), rows);
    assert.deepEqual(search("ALPHA"), ["alpha", "Alpha and Beta"]);
    assert.deepEqual(search("beta alpha beta"), ["Alpha and Beta", "alpha", "beta"]);
    assert.deepEqual(search("delta beta"), ["beta", "Alpha and Beta"]);
    assert.deepEqual(search("delta epsilon"), []);
    assert.deepEqual(
        searchKeywords([{ name: "redis", tags: ["unauth"] }], "unauth", (row) => [row.name, ...row.tags]).length,
        1,
    );
});
