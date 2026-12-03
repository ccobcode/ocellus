import test from "node:test";
import assert from "node:assert/strict";
import { setTimeout as delay } from "node:timers/promises";
import { startPlugin } from "./host.js";

// 插件自成进程组, 宿主终端的挂断传不到这里: stdin 结束 (宿主关掉它, 或宿主进程没了) 时边车自己退出.
test("the sidecar exits when its stdin ends", async (t) => {
    const plugin = await startPlugin(t);
    await plugin.request("plugin.manifest");
    const exited = new Promise((resolve) => plugin.child.once("exit", (code, signal) => resolve({ code, signal })));
    plugin.child.stdin.end();
    assert.deepEqual(await Promise.race([exited, delay(5000, "still running")]), { code: 0, signal: null });
});
