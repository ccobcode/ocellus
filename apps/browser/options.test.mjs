import assert from "node:assert/strict";
import { test } from "node:test";

import { buildContextOptions, clampInt, mergeContextOptions, truncateUTF8 } from "./options.mjs";

test("buildContextOptions defaults to a 1280x800 viewport that ignores certificate errors", () => {
    assert.deepEqual(buildContextOptions(undefined), {
        ignoreHTTPSErrors: true,
        viewport: { width: 1280, height: 800 },
    });
    assert.deepEqual(buildContextOptions({}), { ignoreHTTPSErrors: true, viewport: { width: 1280, height: 800 } });
});

test("buildContextOptions maps the four host options onto Playwright names and bounds the viewport", () => {
    assert.deepEqual(
        buildContextOptions({
            user_agent: " UA/1.0 ",
            viewport: { width: 99999, height: 10 },
            locale: "zh-CN",
            timezone_id: "Asia/Shanghai",
        }),
        {
            ignoreHTTPSErrors: true,
            viewport: { width: 3840, height: 240 },
            userAgent: "UA/1.0",
            locale: "zh-CN",
            timezoneId: "Asia/Shanghai",
        },
    );
});

test("buildContextOptions passes nothing else through", () => {
    assert.deepEqual(buildContextOptions({ ignoreHTTPSErrors: false, extraHTTPHeaders: { A: "1" }, userAgent: "x" }), {
        ignoreHTTPSErrors: true,
        viewport: { width: 1280, height: 800 },
    });
});

test("clampInt bounds integers and falls back on missing or non-numeric values", () => {
    assert.equal(clampInt(undefined, 1, 10, 5), 5);
    assert.equal(clampInt("", 1, 10, 5), 5);
    assert.equal(clampInt("abc", 1, 10, 5), 5);
    assert.equal(clampInt("7.9", 1, 10, 5), 7);
    assert.equal(clampInt(-3, 1, 10, 5), 1);
    assert.equal(clampInt(42, 1, 10, 5), 10);
});

test("truncateUTF8 never splits a character", () => {
    assert.deepEqual(truncateUTF8("abc", 10), { text: "abc", truncated: false });
    assert.deepEqual(truncateUTF8("中文字", 4), { text: "中", truncated: true });
    assert.deepEqual(truncateUTF8("中文字", 6), { text: "中文", truncated: true });
});

test("mergeContextOptions applies the four options and refuses others", () => {
    const current = { user_agent: "UA/1", locale: "en-US" };
    assert.deepEqual(mergeContextOptions(current, { locale: "de-DE", viewport: { width: 99999, height: 600 } }), {
        user_agent: "UA/1",
        locale: "de-DE",
        viewport: { width: 3840, height: 600 },
    });
    assert.deepEqual(mergeContextOptions(current, { user_agent: "" }), { locale: "en-US" });
    assert.deepEqual(mergeContextOptions(current, undefined), current);
    assert.throws(() => mergeContextOptions(current, { userAgent: "x" }), /unknown option userAgent/);
    assert.throws(
        () => mergeContextOptions(current, { viewport: { width: 1, height: 1, deviceScaleFactor: 2 } }),
        /viewport/,
    );
});
