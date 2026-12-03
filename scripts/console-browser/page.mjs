// The one page the checks drive, and the helpers they share (evaluate, wait, open, keys, layout probes).
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { errors, send } from "./chrome.mjs";
import { origin } from "./server.mjs";

// Measure rendered boxes, not class names. Hidden layers (a workspace kept alive, settings) stay mounted, so only inspect the
// visible main surface.
const sampleLayout = `(()=>{
    const rect=(el)=>{if(!el)return null;const r=el.getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom,width:r.width,height:r.height}};
    const shown=(el)=>el.getBoundingClientRect().height>0&&el.getBoundingClientRect().width>0;
    const mains=[...document.querySelectorAll('[data-main-surface]')].filter(shown);
    const right=[...document.querySelectorAll('#right-region')].find(shown)??null;
    return {viewport:{width:innerWidth,height:innerHeight},
        pageOverflow:document.scrollingElement.scrollWidth-document.scrollingElement.clientWidth,
        main:rect(mains[0]),mainCount:mains.length,right:rect(right)};
})()`;

/** Opens the page every check drives and returns the helpers they share. */
export async function openPage() {
    const { targetId } = await send("Target.createTarget", { url: "about:blank" });
    const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
    await send("Page.enable", {}, sessionId);
    await send("Runtime.enable", {}, sessionId);
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    const evaluate = async (expression) => {
        const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
        if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
        return r.result.value;
    };
    const wait = async (expr, what = expr) => {
        for (let i = 0; i < 100; i++) {
            if (await evaluate(expr)) return;
            await sleep(100);
        }
        throw Error(
            `timed out waiting for ${what}\n${JSON.stringify({ errors, url: await evaluate("location.href") })}`,
        );
    };
    const open = async (route) => {
        await send("Page.navigate", { url: origin + route }, sessionId);
        // the document being replaced can have no root element for a moment
        await wait(
            `[...document.querySelectorAll("[data-main-surface]")].some((e)=>e.getClientRects().length>0)`,
            route,
        );
        await sleep(400);
    };
    const resize = (width, height, mobile = false) =>
        send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile }, sessionId);
    // ⌘ on the Mac, Ctrl elsewhere (keyboard/keymap.ts reads navigator.platform)
    const mod = async (key, code, vk, shift = false) => {
        const mac = await evaluate(`/Mac|iPhone|iPad/.test(navigator.platform)`);
        const base = { key, code, modifiers: (mac ? 4 : 2) | (shift ? 8 : 0), windowsVirtualKeyCode: vk };
        await send("Input.dispatchKeyEvent", { type: "rawKeyDown", ...base }, sessionId);
        await send("Input.dispatchKeyEvent", { type: "keyUp", ...base }, sessionId);
        await sleep(300);
    };
    // A plain key (no modifier; 8 is Shift): Enter, Escape
    const press = async (key, code, vk, modifiers = 0) => {
        const base = { key, code, windowsVirtualKeyCode: vk, modifiers };
        await send("Input.dispatchKeyEvent", { type: "rawKeyDown", ...base }, sessionId);
        await send("Input.dispatchKeyEvent", { type: "keyUp", ...base }, sessionId);
        await sleep(300);
    };
    const contentTabs = `document.querySelectorAll("[data-window-titlebar] [role=tab]").length`;
    const near = (actual, expected, label) =>
        assert.ok(
            Number.isFinite(actual) && Math.abs(actual - expected) <= 0.5,
            `${label}: expected ${expected}px, got ${actual}px`,
        );
    const checkMarkdownTables = async (label, narrow = false) => {
        await wait(
            `document.querySelectorAll('[data-feed-scroll] .md table').length===4`,
            "the Markdown table fixtures",
        );
        await evaluate("document.fonts.ready");
        const tables = await evaluate(`Array.from(document.querySelectorAll('[data-feed-scroll] .md table'),table=>{
            const wrap=table.parentElement;
            const cell=(el)=>{
                const s=getComputedStyle(el),r=el.getBoundingClientRect();
                const range=document.createRange();range.selectNodeContents(el);
                return {align:s.textAlign,vertical:s.verticalAlign,font:s.fontSize,weight:Number(s.fontWeight),numerals:s.fontVariantNumeric,
                    line:parseFloat(s.lineHeight),textHeight:range.getBoundingClientRect().height,
                    width:r.width,left:r.left,right:r.right,overflow:el.scrollWidth-el.clientWidth,
                    padding:[s.paddingTop,s.paddingRight,s.paddingBottom,s.paddingLeft].map(parseFloat)};
            };
            return {width:table.getBoundingClientRect().width,available:wrap.clientWidth,
                scroll:wrap.scrollWidth-wrap.clientWidth,overflowX:getComputedStyle(wrap).overflowX,
                headers:Array.from(table.tHead.rows[0].cells,cell),rows:Array.from(table.tBodies[0].rows,r=>Array.from(r.cells,cell))};
        })`);
        const [mixed, aligned, tokens, wide] = tables;
        for (const [i, table] of tables.entries()) {
            for (const row of table.rows) {
                for (const [column, cell] of row.entries()) {
                    assert.equal(cell.vertical, "top", `${label}: table ${i}, cell ${column} aligns to the row top`);
                    near(cell.left, table.headers[column].left, `${label}: header and body share a column edge`);
                    assert.ok(cell.overflow <= 1, `${label}: cell content does not paint across its column`);
                }
            }
        }
        for (const column of [1, 2]) {
            assert.ok(
                mixed.rows[0][column].textHeight > mixed.rows[0][column].line * 1.5,
                `${label}: both prose columns wrap instead of reserving all width for only one`,
            );
        }
        assert.ok(mixed.scroll <= 1, `${label}: ordinary prose fits the available width`);
        if (!narrow) {
            assert.ok(
                mixed.rows[0][0].textHeight < mixed.rows[0][0].line * 1.5,
                `${label}: short labels remain readable on one line`,
            );
        }
        assert.deepEqual(
            aligned.headers.map((c) => c.align),
            ["left", "center", "right", "left"],
            `${label}: Markdown column alignment is preserved in headers`,
        );
        assert.deepEqual(
            aligned.rows[0].map((c) => c.align),
            ["left", "center", "right", "left"],
            `${label}: body alignment matches the headers`,
        );
        for (const [column, header] of aligned.headers.entries()) {
            assert.equal(header.font, aligned.rows[0][column].font, `${label}: header and body use one type scale`);
            assert.ok(header.weight > aligned.rows[0][column].weight, `${label}: header hierarchy comes from weight`);
            near(header.padding[1], header.padding[3], `${label}: balanced horizontal cell padding`);
        }
        assert.equal(aligned.rows[0][2].numerals, "tabular-nums", `${label}: numeric values use aligned digits`);
        assert.ok(tokens.scroll <= 1, `${label}: long links, inline code and CJK wrap inside the table`);
        if (narrow) {
            assert.ok(wide.scroll > 0, `${label}: genuinely wide tables scroll locally`);
            assert.equal(wide.overflowX, "auto", `${label}: wide table owns its scrolling`);
            const scroll = await evaluate(`(()=>{
                const wrap=document.querySelectorAll('[data-feed-scroll] .md table')[3].parentElement;
                wrap.scrollLeft=0;wrap.focus();return {focused:document.activeElement===wrap,region:wrap.matches('section[aria-label]'),label:wrap.getAttribute('aria-label')};
            })()`);
            assert.ok(
                scroll.focused && scroll.region && scroll.label,
                `${label}: scroll area is named and keyboard focusable`,
            );
            await press("ArrowRight", "ArrowRight", 39);
            assert.ok(
                await evaluate(
                    `document.querySelectorAll('[data-feed-scroll] .md table')[3].parentElement.scrollLeft>0`,
                ),
                `${label}: keyboard users can reach offscreen columns`,
            );
            await press("Tab", "Tab", 9);
            assert.ok(
                await evaluate(
                    `document.activeElement!==document.querySelectorAll('[data-feed-scroll] .md table')[3].parentElement`,
                ),
                `${label}: keyboard focus can leave the table`,
            );
        }
    };
    const checkTitles = async (page) => {
        const titles = await evaluate(`(()=>{
            const bar=document.querySelector('[data-window-titlebar]');
            const tabs=[...bar.querySelectorAll('[role=tab]')].map((tab)=>{
                const icon=tab.querySelector('[data-tab-icon]');
                const walker=document.createTreeWalker(tab.querySelector('[data-tab-label]'),NodeFilter.SHOW_TEXT);let text;
                while((text=walker.nextNode())&&!text.textContent.trim()){}
                const range=document.createRange();if(text)range.selectNodeContents(text);
                const box=tab.parentElement,r=box.getBoundingClientRect(),b=bar.getBoundingClientRect();
                return {label:tab.textContent.trim(),icon:!!icon?.firstElementChild,align:getComputedStyle(tab).textAlign,
                    iconWidth:icon?.getBoundingClientRect().width,
                    width:r.width,
                    inset:text?range.getBoundingClientRect().left-tab.getBoundingClientRect().left:null,
                    height:r.height,middle:(r.top+r.bottom)/2,headerMiddle:(b.top+b.bottom)/2,
                    radius:parseFloat(getComputedStyle(box).borderTopLeftRadius),
                    selected:tab.getAttribute('aria-selected')==='true',
                    filled:getComputedStyle(box).backgroundColor!=='rgba(0, 0, 0, 0)'};
            });
            return {tabs};
        })()`);
        for (const tab of titles.tabs) {
            assert.ok(tab.label, `${page}: tab title is not empty`);
            assert.ok(tab.icon, `${page}: ${tab.label} restores its tab icon`);
            near(tab.iconWidth, 16, `${page}: ${tab.label} keeps a fixed icon slot`);
            assert.ok(tab.width <= 240.5, `${page}: ${tab.label} never exceeds the 240px maximum`);
            assert.equal(tab.align, "left", `${page}: ${tab.label} text is left-aligned`);
            near(
                tab.inset,
                36,
                `${page}: ${tab.label} text follows 10px padding, a 16px icon and a 10px gap, as a sidebar item`,
            );
            near(tab.height, 32, `${page}: ${tab.label} is as tall as a sidebar item`);
            near(tab.middle, tab.headerMiddle, `${page}: ${tab.label} sits on the titlebar's center line`);
            assert.ok(tab.radius > 0, `${page}: ${tab.label} has rounded corners`);
            if (tab.selected)
                assert.ok(tab.filled, `${page}: the selected tab ${tab.label} wears the sidebar's selected fill`);
        }
    };
    const checkLayout = async (page, { rightOpen = false } = {}) => {
        // Allow the right-region transition (500ms) to finish before measuring
        await sleep(600);
        const g = await evaluate(sampleLayout);
        assert.equal(g.mainCount, 1, `${page}: exactly one main surface is visible`);
        assert.ok(g.main.width > 0 && g.main.height > 0, `${page}: main has usable space`);
        near(g.main.bottom, g.viewport.height, `${page}: main meets the window bottom`);
        assert.ok(g.pageOverflow <= 1, `${page}: no horizontal page overflow (${g.pageOverflow}px)`);
        if (rightOpen) {
            near(g.right?.width ?? 0, 320, `${page}: right region width`);
            near(g.right.right, g.viewport.width, `${page}: right region meets the window edge`);
            near(g.main.right, g.right.left, `${page}: main meets the right region`);
        } else if (g.right) {
            near(g.right.width, 0, `${page}: right region closed`);
        }
    };
    // keymap.ts + workspace-panels.tsx: files.toggle is mod+shift+e
    const toggleFiles = () => mod("E", "KeyE", 69, true);
    const WS = "/organizations/101";
    const routes = [
        ["overview", "/overview"],
        ["workspace", `${WS}/sessions/1011`],
        ["settings", "/settings/appearance"],
    ];
    const overflow = `(()=>{const f=document.querySelector("[data-feed-scroll]");const d=document.scrollingElement;return {feed:f.scrollWidth-f.clientWidth,page:d.scrollWidth-d.clientWidth}})()`;
    const box = `document.querySelector('[data-keyboard-scope="composer"]')`;
    const feed = `[...document.querySelectorAll('[data-feed-scroll]')].find(e=>e.getClientRects().length)`;
    // Smooth scrolling takes longer over a longer way: wait until the feed stops moving
    const settle = async () => {
        let last = -1;
        for (let i = 0; i < 40; i++) {
            await sleep(150);
            const top = await evaluate(`${feed}.scrollTop`);
            if (Math.abs(top - last) < 0.5) return;
            last = top;
        }
    };
    const settles = async (read, want, what) => {
        let got = await read();
        for (let i = 0; i < 30 && JSON.stringify(got) !== JSON.stringify(want); i++) {
            await sleep(100);
            got = await read();
        }
        assert.deepEqual(got, want, what);
    };
    return {
        sessionId,
        evaluate,
        wait,
        open,
        resize,
        mod,
        press,
        contentTabs,
        near,
        checkMarkdownTables,
        checkTitles,
        checkLayout,
        toggleFiles,
        WS,
        routes,
        overflow,
        box,
        feed,
        settle,
        settles,
    };
}
