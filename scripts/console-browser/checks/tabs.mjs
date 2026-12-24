// - the session page's side pane: a record's address in ?side= opens it there as a tab, a link inside it opens the next
//   record beside it without leaving the session, Back returns to the tab before and then folds the pane, a ⌘-click is
//   left to the browser, and the pane, its tabs and what was read last survive a reload;
// - its tabs: the + and close actions survive tab styling, titles size the tabs (capped at 240px, shrinking under
//   pressure) and selection or hover never changes a tab's width;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { send } from "../chrome.mjs";

export default async function ({
    sessionId,
    evaluate,
    wait,
    open,
    near,
    checkMarkdownTables,
    checkLayout,
    mod,
    WS,
    overflow,
}) {
    const session = `${WS}/sessions/1011`;
    const finding = `${WS}/findings/501`;
    const tabs = `[...document.querySelectorAll('[data-side-pane] .window-tab [role=tab]')]`;
    const label = (href) => `${session}?side=${encodeURIComponent(href)}`;
    const shown = `(()=>{const p=document.querySelector('[data-side-pane][data-open]');return p&&{tabs:${tabs}.length,on:${tabs}.findIndex((e)=>e.getAttribute('aria-selected')==='true'),side:new URLSearchParams(location.search).get('side'),path:location.pathname}})()`;
    const at = async (want, what) => {
        for (let i = 0; i < 50; i++) {
            const got = await evaluate(shown);
            if (JSON.stringify(got) === JSON.stringify(want)) return;
            await sleep(100);
        }
        assert.deepEqual(await evaluate(shown), want, what);
    };
    const savedTabs = await evaluate(`localStorage.getItem('ocellus-content-tabs')`);
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);

    await open(session);
    assert.equal(await evaluate(shown), null, "a session opens without its side pane");
    await open(label(finding));
    await wait(`!!document.querySelector('[data-side-pane][data-open] h1')`, "the finding in the side pane");
    await at({ tabs: 1, on: 0, side: finding, path: session }, "a record's address in ?side= opens it in the pane");
    assert.ok(
        await evaluate(`document.title.startsWith("Console checks · ")`),
        "the page keeps the session's title while a record is open beside it",
    );
    const asset = `document.querySelector('[data-side-pane] a[href^="${WS}/assets/"]')`;
    await wait(`!!${asset}`, "the finding's affected asset");
    const assetHref = await evaluate(`${asset}.getAttribute('href')`);
    // ⌘/Ctrl and the middle button are the browser's: the console leaves the event alone
    const left = await evaluate(`(()=>{const link=${asset};const seen=[];
        const note=(e)=>{seen.push(e.defaultPrevented);e.preventDefault()};
        window.addEventListener('click',note);
        for(const keys of [{metaKey:true},{ctrlKey:true},{shiftKey:true}])link.dispatchEvent(new MouseEvent('click',{bubbles:true,cancelable:true,button:0,...keys}));
        window.removeEventListener('click',note);return seen})()`);
    assert.deepEqual(left, [false, false, false], "a click with ⌘, Ctrl or Shift on a record is the browser's to open");
    await at({ tabs: 1, on: 0, side: finding, path: session }, "nothing opens in the pane for it");
    await evaluate(`${asset}.click()`);
    await at({ tabs: 2, on: 1, side: assetHref, path: session }, "a record linked in the pane opens beside the first");
    await evaluate(`history.back()`);
    await at({ tabs: 2, on: 0, side: finding, path: session }, "Back returns to the tab before");
    await open(label(finding));
    await at({ tabs: 2, on: 0, side: finding, path: session }, "a reload keeps the tabs and the one in the address");
    // The pane folds and comes back to the tab read last
    await evaluate(`document.querySelector('[data-side-pane] button[aria-label="Close the side pane"]').click()`);
    await wait(`!document.querySelector('[data-side-pane][data-open]')`, "the pane's close button folds it");
    assert.equal(await evaluate(`location.search`), "", "a folded pane leaves the address");
    await mod("\\", "Backslash", 220);
    await at({ tabs: 2, on: 0, side: finding, path: session }, "the shortcut brings back the tab read last");
    await evaluate(`history.back()`);
    await wait(`!document.querySelector('[data-side-pane][data-open]')`, "Back folds the pane it opened");

    // Tab styling must not remove the + or close actions (the close button is a sibling of role=tab).
    await mod("\\", "Backslash", 220);
    await evaluate(`document.querySelector('[data-side-pane] [role=tablist] button[aria-label="New tab"]').click()`);
    await wait(`${tabs}.length===3`, "the pane's + opens a new tab");
    const closeNewTab = `${tabs}.at(-1).parentElement.querySelector('button:not([role=tab])')`;
    assert.ok(await evaluate(`!!${closeNewTab}?.querySelector('svg')`), "the new tab retains its close action icon");
    await evaluate(`${closeNewTab}.click()`);
    await wait(`${tabs}.length===2`, "the new tab's close action");
    await checkLayout("workspace, side pane open", { fill: true });

    // Short titles fit their content, long titles cap at 240px, and all tabs shrink under width pressure.
    const sizingTabs = ["a.ts", "README.md", "a-very-long-filename-that-must-stop-at-the-tab-maximum-width.ts"];
    await evaluate(`localStorage.setItem('ocellus-content-tabs',JSON.stringify({101:{
        tabs:${JSON.stringify(sizingTabs.map((name) => ({ kind: "file", path: `/project/${name}` })))},last:null}}))`);
    await open(session);
    await mod("\\", "Backslash", 220);
    await wait(`${tabs}.length===3`, "the sizing fixture's file tabs");
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 1920, height: 900, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    await sleep(300);
    const tabWidths = `Array.from(document.querySelectorAll('[data-side-pane] .window-tab'),e=>e.getBoundingClientRect().width)`;
    const roomyWidths = await evaluate(tabWidths);
    assert.ok(
        roomyWidths[0] < roomyWidths[1],
        `a short file title produces a narrower tab than a medium title (${JSON.stringify(roomyWidths)})`,
    );
    assert.ok(roomyWidths[1] < roomyWidths[2], "a medium file title stays narrower than the maximum");
    near(roomyWidths[2], 240, "a long file title caps at 240px");
    await evaluate(`${tabs}[0].click()`);
    await wait(`${tabs}[0].getAttribute('aria-selected')==='true'`, "the first file tab selected");
    assert.deepEqual(await evaluate(tabWidths), roomyWidths, "selecting a tab never changes tab widths");
    const hoverAt = await evaluate(
        `(()=>{const r=document.querySelectorAll('[data-side-pane] .window-tab')[1].getBoundingClientRect();return {x:r.left+8,y:r.top+8}})()`,
    );
    await send("Input.dispatchMouseEvent", { type: "mouseMoved", ...hoverAt }, sessionId);
    await sleep(300);
    assert.deepEqual(await evaluate(tabWidths), roomyWidths, "revealing a close action never widens a tab");
    await send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 2, y: 200 }, sessionId);
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 1200, height: 800, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    await sleep(300);
    const tightWidths = await evaluate(tabWidths);
    assert.ok(
        tightWidths.some((width, i) => width < roomyWidths[i] - 1),
        `tabs shrink when the pane narrows (${JSON.stringify(tightWidths)})`,
    );
    assert.ok(
        tightWidths.every((width) => width >= 80 - 0.5 && width <= 240.5),
        "shrinking respects uniform tab minimum and maximum",
    );
    assert.ok(
        await evaluate(`document.scrollingElement.scrollWidth<=innerWidth+1`),
        "shrinking tabs do not overflow the page",
    );
    // Beside an open pane the session list gives its width to the session unless all of them fit (1920px); the header's
    // button brings it back. Where the session and the pane cannot both be read, the pane covers the session; there is no
    // width to drag or fill
    const columns = async (width) => {
        await send(
            "Emulation.setDeviceMetricsOverride",
            { width, height: 800, deviceScaleFactor: 1, mobile: false },
            sessionId,
        );
        await sleep(300);
        return evaluate(`(()=>{const at=(s)=>[...document.querySelectorAll(s)].find((e)=>e.getClientRects().length>0)?.getBoundingClientRect();
            const [list,feed,handle,pane,nav]=['[data-session-list]','[data-feed-scroll]','[role=separator][aria-orientation=vertical]','[data-side-pane]','[data-left-sidebar]'].map(at);
            return {list:!!list,feed:!!feed&&feed.width>=320,handle:!!handle,covers:Math.abs(pane.left-nav.right)<=1&&Math.abs(pane.right-document.documentElement.clientWidth)<=1}})()`);
    };
    const beside = { list: false, feed: true, handle: true, covers: false };
    assert.deepEqual(await columns(1920), { ...beside, list: true }, "a wide window holds the list, session and pane");
    assert.deepEqual(await columns(1440), beside, "at 1440px the list folds, the session and the pane share the width");
    const listButton = `[...document.querySelectorAll('button[aria-label="Sessions"][aria-expanded]')].find((e)=>e.getClientRects().length>0)`;
    await evaluate(`${listButton}.click()`);
    await wait(
        `document.querySelector('[data-session-list]').getClientRects().length>0&&${listButton}.getAttribute("aria-expanded")==="true"`,
        "the header's button brings the list back",
    );
    await evaluate(`${listButton}.click()`);
    assert.deepEqual(await columns(1000), beside, "at 1000px the session and the pane still share the width");
    assert.deepEqual(
        await columns(860),
        { list: false, feed: false, handle: false, covers: true },
        "in a narrow window the side pane covers the session",
    );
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
