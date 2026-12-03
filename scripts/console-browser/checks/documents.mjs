// - Markdown tables share natural column sizing, readable multiline cells, semantic alignment and keyboard scrolling, and a
//   document's authored HTML tables keep their geometry;
import assert from "node:assert/strict";
import { send } from "../chrome.mjs";

export default async function ({ sessionId, evaluate, wait, open, near, WS }) {
    // The document pipeline also renders sanitized HTML tables, including author-supplied geometry.
    const beforeDocument = await evaluate(`localStorage.getItem('ocellus-content-tabs')`);
    await evaluate(`localStorage.setItem('ocellus-content-tabs',JSON.stringify({101:{
        tabs:[{kind:'file',path:'/project/tables.md'}],own:[0],main:null,side:null,hidden:false}}))`);
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 900, height: 800, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    await open(`${WS}/sessions/1011`);
    await wait(
        `[...document.querySelectorAll('[role=tab]')].some(t=>t.textContent.includes('tables.md'))`,
        "the document tab",
    );
    await evaluate(`[...document.querySelectorAll('[role=tab]')].find(t=>t.textContent.includes('tables.md')).click()`);
    await wait(
        `!!document.querySelector('.md[data-md-size=sm] table[aria-label="Authored table"]')`,
        "the HTML table preview",
    );
    const authored = await evaluate(`(()=>{
        const table=document.querySelector('.md[data-md-size=sm] table[aria-label="Authored table"]');
        const wrap=table.parentElement,first=table.tBodies[0].rows[0].cells[0];
        return {width:table.getAttribute('width'),renderedWidth:table.getBoundingClientRect().width,
            cellWidth:table.tHead.rows[0].cells[0].getAttribute('width'),scope:table.tHead.rows[0].cells[0].scope,
            colSpan:table.tHead.rows[0].cells[1].colSpan,rowSpan:first.rowSpan,
            aligns:Array.from(table.tBodies[0].rows[0].cells,c=>getComputedStyle(c).textAlign),
            inherited:Array.from(table.tBodies[1].rows,r=>Array.from(r.cells,c=>getComputedStyle(c).textAlign)),
            outerMargins:[getComputedStyle(first.firstElementChild).marginTop,getComputedStyle(first.lastElementChild).marginBottom],
            codeWhitespace:getComputedStyle(table.querySelector('.not-md .whitespace-pre')).whiteSpace,
            scroll:wrap.scrollWidth-wrap.clientWidth,label:wrap.getAttribute('aria-label')};
    })()`);
    assert.equal(authored.width, "960", "document table retains its authored width");
    near(authored.renderedWidth, 960, "the renderer does not override the authored table width");
    assert.equal(authored.cellWidth, "25%", "document cells retain authored widths");
    assert.equal(authored.scope, "col", "column header semantics survive rendering");
    assert.equal(authored.colSpan, 2, "merged columns retain their span");
    assert.equal(authored.rowSpan, 2, "merged rows retain their span");
    assert.deepEqual(authored.aligns, ["left", "center", "right"], "HTML cell alignment is preserved");
    assert.ok(
        authored.inherited[0].every((align) => align.endsWith("right")),
        "cells inherit row-group alignment",
    );
    assert.ok(
        authored.inherited[1].every((align) => align.endsWith("center")),
        "cells inherit row alignment",
    );
    assert.deepEqual(authored.outerMargins, ["0px", "0px"], "block content has no extra outer cell margins");
    assert.equal(authored.codeWhitespace, "pre", "table wrapping does not leak into embedded code blocks");
    assert.ok(authored.scroll > 0, "an authored wide table scrolls within the document");
    assert.equal(authored.label, "Authored table", "the scroll area uses the authored accessible name");
    assert.ok(
        await evaluate(`document.scrollingElement.scrollWidth<=innerWidth+1`),
        "document tables do not widen the page",
    );
    await evaluate(
        beforeDocument === null
            ? `localStorage.removeItem('ocellus-content-tabs')`
            : `localStorage.setItem('ocellus-content-tabs',${JSON.stringify(beforeDocument)})`,
    );
}
