import assert from "node:assert/strict";
import test from "node:test";
import { loadPluginStyles } from "../apps/web/src/plugins/styles.ts";

test("plugin styles wait until ready, reuse an in-flight request and can retry after a failure", async (t) => {
    const links = [];
    const previous = globalThis.document;
    t.after(() => {
        if (previous === undefined) delete globalThis.document;
        else globalThis.document = previous;
    });
    globalThis.document = {
        head: { firstChild: null, insertBefore: (link) => links.push(link) },
        createElement: () => ({
            dataset: {},
            remove() {
                links.splice(links.indexOf(this), 1);
            },
        }),
    };
    let loaded = false;
    const ready = loadPluginStyles("ready", "/ready.css");
    ready.then(() => {
        loaded = true;
    });
    assert.equal(loadPluginStyles("ready", "/ready.css"), ready);
    await Promise.resolve();
    assert.equal(loaded, false);
    assert.equal(links.length, 1);
    links[0].onload();
    await ready;
    assert.equal(loaded, true);

    const failed = loadPluginStyles("retry", "/retry.css");
    links[1].onerror();
    await assert.rejects(failed, /Failed to load styles/);
    assert.equal(links.length, 1);
    const retry = loadPluginStyles("retry", "/retry.css");
    assert.notEqual(retry, failed);
    links[1].onload();
    await retry;
});
