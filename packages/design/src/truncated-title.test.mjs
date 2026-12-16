import assert from "node:assert/strict";
import { test } from "node:test";
import { fullTextTitle } from "./truncated-title.ts";

test("truncated text gets its full text as the tooltip, ahead of a hint that lacks it", () => {
    assert.equal(fullTextTitle("198.51.100.20:3308", null), "198.51.100.20:3308");
    assert.equal(fullTextTitle("fingerprint-name", "#12"), "fingerprint-name\n#12");
});

test("a tooltip that already carries the full text, or empty text, is left alone", () => {
    assert.equal(fullTextTitle("a.example:443", "a.example:443\nnginx"), null);
    assert.equal(fullTextTitle("a.example", "a.example"), null);
    assert.equal(fullTextTitle("", "hint"), null);
    assert.equal(fullTextTitle("", null), null);
});
