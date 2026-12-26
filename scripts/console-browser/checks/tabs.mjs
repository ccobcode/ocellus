// - the session page's side pane: a record's address in ?side= opens it there as a tab, a link inside it opens the next
//   record beside it without leaving the session, Back returns to the tab before and then folds the pane, a ⌘-click is
//   left to the browser, and the pane, its tabs and what was read last survive a reload, on a session outside the
//   organizations too; what only opens under its own organization is not opened under another; coming back to the
//   sessions from another page returns to the session that was open and its pane; a file changed there and not saved is
//   kept meanwhile, and closing the browser's tab asks about it on whatever page;
// - its tabs: the + and close actions survive tab styling, titles size the tabs (capped at 240px, shrinking under
//   pressure) and selection or hover never changes a tab's width; where they do not all fit, the active one is in sight
//   and a menu lists them all;
// - its views (files, source control, browsers): a view fills the pane and gives way to what is opened from it, Back and
//   closing the last tab return to it, and where the pane is wide enough it stays beside the content until dismissed;
// - the width dragged between the session and the pane is kept;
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
    press,
    resize,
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
    await evaluate(`document.querySelector('[data-side-pane] button[aria-label="New tab"]').click()`);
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
    const tabWidths = `Array.from(document.querySelectorAll('[data-side-pane] .window-tab'),e=>e.getBoundingClientRect().width)`;
    const steadyWidths = async () => {
        for (let i = 0, last = ""; i < 40; i++) {
            const widths = await evaluate(tabWidths);
            if (widths[0] > 0 && widths.join() === last) return widths;
            last = widths.join();
            await sleep(150);
        }
        assert.fail("the tabs' widths come to rest");
    };
    const roomyWidths = await steadyWidths();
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
    await wait(`${tabWidths}.join()!=="${roomyWidths.join()}"`, "a narrower window resizes the tabs");
    const tightWidths = await steadyWidths();
    assert.ok(
        tightWidths.some((width, i) => width < roomyWidths[i] - 1),
        `tabs shrink when the pane narrows (${JSON.stringify(tightWidths)})`,
    );
    assert.ok(
        tightWidths.every((width) => width >= 112 - 0.5 && width <= 240.5),
        "shrinking respects uniform tab minimum and maximum",
    );
    assert.ok(
        await evaluate(`document.scrollingElement.scrollWidth<=innerWidth+1`),
        "shrinking tabs do not overflow the page",
    );
    // Beside an open pane the session list gives its width to the session unless all of them fit (1440px); the header's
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
            return {list:!!list,feed:!!feed&&feed.width>=320,handle:!!handle,covers:Math.abs(pane.left-(nav?.right??0))<=1&&Math.abs(pane.right-document.querySelector('[data-topbar]').getBoundingClientRect().right)<=1}})()`);
    };
    const beside = { list: false, feed: true, handle: true, covers: false };
    assert.deepEqual(await columns(1440), { ...beside, list: true }, "at 1440px the list, session and pane all fit");
    assert.deepEqual(await columns(1280), beside, "at 1280px the list folds, the session and the pane share the width");
    const listButton = `[...document.querySelectorAll('button[aria-label="Sessions"][aria-expanded]')].find((e)=>e.getClientRects().length>0)`;
    await evaluate(`${listButton}.click()`);
    await wait(
        `document.querySelector('[data-session-list]').getClientRects().length>0&&${listButton}.getAttribute("aria-expanded")==="true"`,
        "the header's button brings the list back",
    );
    await evaluate(`${listButton}.click()`);
    assert.deepEqual(await columns(1000), beside, "at 1000px the session and the pane still share the width");
    assert.deepEqual(
        await columns(620),
        { list: false, feed: false, handle: false, covers: true },
        "in a narrow window the side pane covers the session",
    );
    await evaluate(
        savedTabs === null
            ? `localStorage.removeItem('ocellus-content-tabs')`
            : `localStorage.setItem('ocellus-content-tabs',${JSON.stringify(savedTabs)})`,
    );

    // The pane's views. At 1440px there is room for the view or the content, in the expanded pane for both
    await resize(1440, 900);
    const file = (name) => `f:/project/${name}`;
    const viewShown = `[...document.querySelectorAll('[data-side-view]')].find((e)=>e.getClientRects().length>0)?.dataset.sideView??null`;
    const row = (name) =>
        `[...document.querySelectorAll('[data-side-view=files] span')].find((e)=>e.textContent.trim()===${JSON.stringify(name)})`;
    const viewButton = (name) =>
        `[...document.querySelectorAll('[data-side-pane] button[aria-pressed]')].find((e)=>/${name}/i.test(e.getAttribute('aria-label')))`;
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);
    await open(session);
    await mod("E", "KeyE", 69, true);
    await at({ tabs: 0, on: -1, side: "files", path: session }, "the files shortcut opens the pane on the files");
    await wait(`!!${row("package.json")}`, "the project's files");
    await evaluate(`${row("package.json")}.click()`);
    await at({ tabs: 1, on: 0, side: file("package.json"), path: session }, "a file opens as a tab");
    assert.equal(await evaluate(viewShown), null, "and takes the pane over from the files");
    await evaluate(`history.back()`);
    await at({ tabs: 1, on: -1, side: "files", path: session }, "Back returns to the files");
    assert.equal(await evaluate(viewShown), "files", "which fill the pane again");
    await evaluate(`${row("README.md")}.click()`);
    await at({ tabs: 2, on: 1, side: file("README.md"), path: session }, "the next file opens beside the first");
    await evaluate(`document.querySelector('[data-side-pane] button[aria-label="Expand the side pane"]').click()`);
    await wait(`${viewShown}==="files"`, "in the expanded pane the files stay beside the content");
    const beside2 = await evaluate(
        `(()=>{const v=document.querySelector('[data-side-view]').getBoundingClientRect();const c=[...document.querySelectorAll('[data-side-pane] [role=tabpanel]')].find((e)=>e.getClientRects().length>0).getBoundingClientRect();return {view:v.width,meets:Math.abs(v.right-c.left)<=1,content:c.width}})()`,
    );
    near(beside2.view, 240, "the docked view is 240px wide");
    assert.ok(beside2.meets && beside2.content >= 560, `the content has the rest (${JSON.stringify(beside2)})`);
    await evaluate(`${viewButton("files")}.click()`);
    await wait(`${viewShown}===null`, "its button dismisses the docked view");
    await at({ tabs: 2, on: 1, side: file("README.md"), path: session }, "and leaves the content");
    await evaluate(`${viewButton("source control")}.click()`);
    await wait(`${viewShown}==="git"`, "another view docks in its place");
    await evaluate(`document.querySelector('[data-side-pane] button[aria-label="Restore the split"]').click()`);
    await wait(`${viewShown}===null`, "back in the split there is room for the content alone");
    for (const left of [1, 0])
        await evaluate(
            `document.querySelector('[data-side-pane] .window-tab[data-active] button:not([role=tab])').click()`,
        ).then(() => wait(`${tabs}.length===${left}`, "a tab closes"));
    await at({ tabs: 0, on: -1, side: "git", path: session }, "closing the last tab returns to the view in use");
    await evaluate(`${viewButton("source control")}.click()`);
    await at(null, "dismissing the view that fills an empty pane folds the pane");

    // Tabs that do not all fit
    const crowd = Array.from({ length: 9 }, (_, i) => ({ kind: "file", path: `/project/reports/section-${i}.md` }));
    await evaluate(
        `localStorage.setItem('ocellus-content-tabs',${JSON.stringify(JSON.stringify({ 101: { tabs: crowd, last: null } }))})`,
    );
    await open(label(file("reports/section-7.md")));
    await at({ tabs: 9, on: 7, side: file("reports/section-7.md"), path: session }, "nine files are open");
    const inSight = (i) =>
        `(()=>{const l=document.querySelector('[data-side-pane] [role=tablist]').getBoundingClientRect();const r=${tabs}[${i}].closest('.window-tab').getBoundingClientRect();return r.left>=l.left-1&&r.right<=l.right+1})()`;
    await wait(inSight(7), "the active tab is in sight");
    const all = `document.querySelector('[data-side-pane] button[aria-label="All tabs"]')`;
    await evaluate(`${all}.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}))`);
    await wait(`document.querySelectorAll('[role=menu] [role=menuitem]').length===9`, "the menu lists every tab");
    await evaluate(`document.querySelectorAll('[role=menu] [role=menuitem]')[1].click()`);
    await at({ tabs: 9, on: 1, side: file("reports/section-1.md"), path: session }, "and goes to the one picked");
    await wait(inSight(1), "which scrolls into sight");

    // The width dragged is kept
    const split = `document.querySelector('[role=separator][aria-orientation=vertical]')`;
    const ratio = `Number(${split}.getAttribute('aria-valuenow'))`;
    assert.equal(await evaluate(ratio), 60, "the pane takes three fifths to begin with");
    await evaluate(`${split}.focus()`);
    await press("ArrowRight", "ArrowRight", 39);
    await wait(`${ratio}===55`, "the arrow key narrows the pane");
    await open(label(file("reports/section-7.md")));
    await wait(`!!${split}`, "the split after a reload");
    assert.equal(await evaluate(ratio), 55, "a reload keeps the width");
    await evaluate(`localStorage.removeItem('ocellus-side-ratio');localStorage.removeItem('ocellus-side-view')`);

    // A session outside the organizations: its workspace is known only once the session is read, and until then the saved
    // tabs and the one in the address stay as they are
    const outside = { 2147483647: { tabs: [{ kind: "file", path: "/project/kept.ts" }], last: null } };
    await evaluate(`localStorage.setItem('ocellus-content-tabs',${JSON.stringify(JSON.stringify(outside))})`);
    await open(`/sessions/1301?side=${encodeURIComponent("f:/project/kept.ts")}`);
    await wait(
        `!!document.querySelector('[data-session-header]')?.textContent.includes("Author sample")`,
        "the session",
    );
    await at({ tabs: 1, on: 0, side: "f:/project/kept.ts", path: "/sessions/1301" }, "its side pane survives a reload");
    assert.deepEqual(
        await evaluate(`JSON.parse(localStorage.getItem('ocellus-content-tabs'))[2147483647].tabs.length`),
        1,
        "its saved tabs are kept",
    );
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);
    // A browser session and a plugin's entry are shown under the session's own workspace, so another organization's are not
    // opened beside it
    for (const other of ["/organizations/102/browser-sessions/41", "/organizations/102/plugins/motive/node/t1"]) {
        await open(label(other));
        await wait(`location.search===""`, `${other} is not opened under organization 101`);
        assert.equal(await evaluate(shown), null, "and the side pane stays folded");
    }
    // Leaving for another page and coming back by Sessions in the sidebar
    const kept = `${WS}/sessions/1014`;
    await open(`${kept}?side=${encodeURIComponent(finding)}`);
    await at(
        { tabs: 1, on: 0, side: finding, path: kept },
        "a session that is not the first of the list, its pane open",
    );
    const navItem = (href) => `document.querySelector('[data-left-sidebar] a[href="${href}"]')`;
    await evaluate(`${navItem(`${WS}/usage`)}.click()`);
    await wait(`location.pathname==="${WS}/usage"`, "the organization's usage");
    await evaluate(`${navItem(`${WS}/sessions`)}.click()`);
    await at({ tabs: 1, on: 0, side: finding, path: kept }, "Sessions returns to that session and its pane");
    await wait(
        `!!document.querySelector('[data-breadcrumb] a[href="${WS}/sessions"]')`,
        "the breadcrumb names the session",
    );
    await evaluate(`${navItem(`${WS}/sessions`)}.click()`);
    await at(null, "on the sessions page itself it starts over");
    assert.equal(await evaluate(`location.pathname`), session, "with the first session of the list");
    // A file changed and not saved: other pages open without a question, the change waits in its tab
    const asks = `!window.dispatchEvent(new Event("beforeunload",{cancelable:true}))`;
    const unsaved = `document.querySelector('[data-side-pane] [aria-label="Close package.json (unsaved changes)"]')`;
    await mod("E", "KeyE", 69, true);
    await wait(`!!${row("package.json")}`, "the project's files again");
    await evaluate(`${row("package.json")}.click()`);
    await wait(`!!document.querySelector('[data-side-pane] .cm-content')`, "the file's editor");
    await evaluate(
        `document.querySelector('[data-side-pane] .cm-content').focus();document.execCommand("insertText",false,"x")`,
    );
    await wait(`!!${unsaved}`, "the change marks the file's tab");
    await evaluate(`${navItem(`${WS}/usage`)}.click()`);
    await wait(`location.pathname==="${WS}/usage"`, "another page opens at once");
    assert.ok(await evaluate(asks), "closing the browser's tab there asks about the file");
    await evaluate(`${navItem(`${WS}/sessions`)}.click()`);
    await wait(`!!${unsaved}?.getClientRects().length`, "the change is still there");
    await evaluate(`${unsaved}.click()`);
    await wait(`!${unsaved}`, "the file's tab closes");
    assert.ok(!(await evaluate(asks)), "with it closed there is nothing left to ask about");
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);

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
