// 插件注册表的按项订阅 (plugin-port.ts): node --test 直接跑 (Node 去掉类型).
// 使用模拟插件宿主加载插件 bundle, 验证各 hook 读到的项随之变化.
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

registerHooks({
    resolve(specifier, context, next) {
        if (specifier.startsWith(".") && !/\.\w+$/.test(specifier)) return next(`${specifier}.ts`, context);
        return next(specifier, context);
    },
});

const { Puzzle } = await import("lucide-react");
const { mentionIcon, paneIcon, providePluginHost, useMentionRenderer, usePaneFlush, usePaneIcon } =
    await import("./plugin-port.ts");

/** 假的插件宿主: 注册表按插件存分区与引用渲染, load 装入一个插件的 bundle 后通知订阅者. */
function fakeHost() {
    const panes = new Map();
    const mentions = new Map();
    const listeners = new Set();
    const host = {
        subscribe: (fn) => {
            listeners.add(fn);
            return () => listeners.delete(fn);
        },
        useEnsure: () => {},
        entryIcon: (plugin, key) => panes.get(plugin)?.[key]?.icon,
        entryFlush: (plugin, key) => {
            const entry = panes.get(plugin)?.[key];
            return entry ? Boolean(entry.flush) : undefined;
        },
        icon: () => undefined,
        mentionRenderer: (kind) => mentions.get(kind.slice(0, kind.indexOf("/")))?.[kind.slice(kind.indexOf("/") + 1)],
        PaneFrame: () => null,
        ViewTab: () => null,
        ViewDialog: () => null,
    };
    const load = (plugin, bundle) => {
        panes.set(plugin, bundle.panes ?? {});
        mentions.set(plugin, bundle.mentions ?? {});
        for (const fn of listeners) fn();
    };
    return { host, load };
}

test("loading a plugin bundle changes only the items of that plugin", () => {
    const fake = fakeHost();
    const undo = providePluginHost(fake.host);
    try {
        const MotiveIcon = () => null;
        const OtherIcon = () => null;
        const renderer = { icon: MotiveIcon };
        fake.load("other", { panes: { board: { icon: OtherIcon, flush: true } } });
        // 一个组件读几项 (同各处的 usePaneIcon, usePaneFlush, useMentionRenderer), 读到的项按身份记下
        const seen = [];
        const named = (v) => (v === Puzzle ? "puzzle" : v === MotiveIcon ? "motive" : v === OtherIcon ? "other" : v);
        const Probe = () => {
            const read = {
                motive: usePaneIcon({ plugin: "motive", key: "graph" }),
                other: usePaneIcon({ plugin: "other", key: "board" }),
                otherFlush: usePaneFlush({ plugin: "other", key: "board", label: "" }),
                motiveMention: useMentionRenderer("motive/finding") === renderer,
            };
            seen.push(Object.fromEntries(Object.entries(read).map(([k, v]) => [k, named(v)])));
            return null;
        };
        renderToStaticMarkup(createElement(Probe));
        fake.load("motive", { panes: { graph: { icon: MotiveIcon } }, mentions: { finding: renderer } });
        renderToStaticMarkup(createElement(Probe));
        assert.deepEqual(seen, [
            { motive: "puzzle", other: "other", otherFlush: true, motiveMention: false },
            { motive: "motive", other: "other", otherFlush: true, motiveMention: true },
        ]);
    } finally {
        undo();
    }
});

test("icon components handed to lists are one stable component per pane or mention kind", () => {
    assert.equal(paneIcon({ plugin: "motive", key: "graph" }), paneIcon({ plugin: "motive", key: "graph" }));
    assert.notEqual(paneIcon({ plugin: "motive", key: "graph" }), paneIcon({ plugin: "motive", key: "board" }));
    assert.equal(mentionIcon("motive/finding"), mentionIcon("motive/finding"));
});
