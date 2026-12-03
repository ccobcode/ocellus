// - workspace tabs: the + and close actions survive tab styling, titles size the tabs (capped at 240px, shrinking under
//   pressure) and selection or hover never changes a tab's width;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { send } from "../chrome.mjs";

export default async function ({
    sessionId,
    evaluate,
    wait,
    open,
    contentTabs,
    near,
    checkMarkdownTables,
    checkTitles,
    checkLayout,
    toggleFiles,
    WS,
    overflow,
}) {
    // Tab styling must not remove the + or close actions (the close button is a sibling of role=tab).
    const browserTabs = await evaluate(contentTabs);
    await evaluate(`document.querySelector('[data-titlebar-slot="new"] button').click()`);
    await wait(`${contentTabs}===${browserTabs + 1}`, "the browser + action to open a new tab");
    await checkTitles("workspace, new tab");
    const closeNewTab = `[...document.querySelectorAll('[data-window-titlebar] [role=tab]')].at(-1).parentElement.querySelector('button:not([role=tab])')`;
    assert.ok(await evaluate(`!!${closeNewTab}?.querySelector('svg')`), "the new tab retains its close action icon");
    await evaluate(`${closeNewTab}.click()`);
    await wait(`${contentTabs}===${browserTabs}`, "the new browser tab's close action");
    await checkLayout("workspace, new tab closed");

    // Short titles fit their content, long titles cap at 240px, and all tabs shrink under width pressure.
    const savedTabs = await evaluate(`localStorage.getItem('ocellus-content-tabs')`);
    const sizingTabs = ["a.ts", "README.md", "a-very-long-filename-that-must-stop-at-the-tab-maximum-width.ts"];
    await evaluate(`localStorage.setItem('ocellus-content-tabs',JSON.stringify({101:{
        tabs:${JSON.stringify(sizingTabs.map((name) => ({ kind: "file", path: `/project/${name}` })))},
        own:[0,1,2],main:null,side:null,hidden:false}}))`);
    await open(`${WS}/sessions/1011`);
    await wait(`${contentTabs}===4`, "the sizing fixture's file tabs");
    await checkTitles("content-sized tabs");
    const tabWidths = `Array.from(document.querySelectorAll('[data-window-titlebar] .window-tab'),e=>e.getBoundingClientRect().width)`;
    const roomyWidths = await evaluate(tabWidths);
    assert.ok(roomyWidths[1] < roomyWidths[2], "a short file title produces a narrower tab than a medium title");
    assert.ok(roomyWidths[2] < roomyWidths[3], "a medium file title stays narrower than the maximum");
    near(roomyWidths[3], 240, "a long file title caps at 240px");
    // Overview tab and short tabs keep identical width whether selected or unselected.
    await open(WS);
    await wait(`${contentTabs}===4`, "Overview tab with file tabs");
    const overviewActiveWidths = await evaluate(tabWidths);
    await evaluate(`document.querySelectorAll('[data-window-titlebar] [role=tab]')[1].click()`);
    await wait(
        `document.querySelectorAll('[data-window-titlebar] [role=tab]')[0].getAttribute('aria-selected')==='false'`,
        "Overview tab unselected",
    );
    assert.deepEqual(
        await evaluate(tabWidths),
        overviewActiveWidths,
        "deselecting Overview tab or selecting a short tab never changes tab widths",
    );
    await open(`${WS}/sessions/1011`);
    await wait(`${contentTabs}===4`, "return to session tab sizing fixture");
    const hoverAt = await evaluate(
        `(()=>{const r=document.querySelectorAll('[data-window-titlebar] .window-tab')[1].getBoundingClientRect();return {x:r.left+8,y:r.top+8}})()`,
    );
    await send("Input.dispatchMouseEvent", { type: "mouseMoved", ...hoverAt }, sessionId);
    await sleep(300);
    assert.deepEqual(await evaluate(tabWidths), roomyWidths, "revealing a close action never widens a tab");
    await send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 2, y: 200 }, sessionId);
    await toggleFiles();
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 1100, height: 800, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    await sleep(650);
    const tightWidths = await evaluate(tabWidths);
    assert.ok(
        tightWidths.some((width, i) => width < roomyWidths[i] - 1),
        "tabs shrink when the available strip narrows",
    );
    assert.ok(
        tightWidths.every((width) => width >= 80 - 0.5 && width <= 240.5),
        "shrinking respects uniform tab minimum and maximum",
    );
    assert.ok(
        await evaluate(`document.scrollingElement.scrollWidth<=innerWidth+1`),
        "shrinking tabs do not overflow the page",
    );
    await toggleFiles();
    await evaluate(
        savedTabs === null
            ? `localStorage.removeItem('ocellus-content-tabs')`
            : `localStorage.setItem('ocellus-content-tabs',${JSON.stringify(savedTabs)})`,
    );

    // Keep these extra sessions after the navigation checks so their saved tabs cannot affect those fixtures.
    for (const width of [1440, 390]) {
        await send(
            "Emulation.setDeviceMetricsOverride",
            { width, height: 900, deviceScaleFactor: 1, mobile: width < 500 },
            sessionId,
        );
        await open(`${WS}/sessions/1014`);
        for (const theme of ["light", "ink"]) {
            await evaluate(
                `document.documentElement.dataset.theme=${JSON.stringify(theme)};document.documentElement.dataset.themeKind=${JSON.stringify(theme === "light" ? "light" : "dark")}`,
            );
            await checkMarkdownTables(`${width}px ${theme}`, width < 500);
            const spill = await evaluate(overflow);
            assert.ok(spill.feed <= 1 && spill.page <= 1, `tables stay within the feed: ${JSON.stringify(spill)}`);
        }
    }
}
