import assert from "node:assert/strict";
import { test } from "node:test";
import { formatDuration, formatPercent, formatSpan, translateDesign } from "./i18n.ts";

test("durations stay compact at unit boundaries in both locales", () => {
    const t = (key, vars) => translateDesign("en", key, vars);
    assert.equal(formatDuration(t, 4800000), "1h 20m");
    assert.equal(formatDuration(t, 90061000), "1d 1h");
    assert.equal(formatDuration(t, 59999), "59s");
    assert.equal(formatDuration(t, 60000), "1m");
    assert.equal(formatDuration(t, 59999, "minutes"), "59s");
    assert.equal(formatDuration(t, 123, "milliseconds"), "123ms");
    assert.equal(formatDuration(t, 1200, "milliseconds"), "1.2s");
    assert.equal(formatDuration(t, 4800000, "milliseconds"), "1h 20m");
    assert.equal(formatDuration(t, -1), "0s");
    assert.equal(formatDuration(t, NaN), "—");
    assert.equal(
        formatDuration((key, vars) => translateDesign("zh-CN", key, vars), 4800000),
        "1 小时 20 分钟",
    );
});

test("run-state spans are compact English whatever the interface language", () => {
    assert.equal(formatSpan(192000), "3m 12s");
    assert.equal(formatSpan(4800000), "1h 20m");
    assert.equal(formatSpan(500), "0s");
});

test("a tiny but non-zero share never reads as 0% (or a near-whole one as 100%)", () => {
    assert.equal(formatPercent(0), "0%");
    assert.equal(formatPercent(0.003), "<1%");
    assert.equal(formatPercent(0.0004, 1), "<0.1%");
    assert.equal(formatPercent(0.4567), "46%");
    assert.equal(formatPercent(0.998), ">99%");
    assert.equal(formatPercent(1), "100%");
    assert.equal(formatPercent(0.1234, 1), "12.3%");
});
