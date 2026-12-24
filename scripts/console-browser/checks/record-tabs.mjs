// - a badge in its own column hugs its word; a host's and an asset's detail page is one header line, the block of the
//   record's facts and one row of tabs for the sections it fills; on a phone a table scrolls in its own box, the first
//   column with the rest;
import assert from "node:assert/strict";
import { findings, pathRows, reconHosts } from "../fixtures/ocellus.mjs";
import { failedRequests } from "../fixtures/runtime.mjs";
import { alignment, rows } from "../alignment.mjs";

export default async function ({ evaluate, wait, open, resize }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { column, show } = alignment({ evaluate, wait }, expect);
    // A badge in its own column hugs its word like the relation badges: the kind and source badges each start on their
    // column's line, the same word is one width and different words are not stretched to the widest (only a list's lead does that)
    const ledgerBadges = await evaluate(`(()=>{const out={};
            for(const b of document.querySelectorAll('[data-main-surface] [data-table] tbody [data-slot=badge]')){
                const w=b.innerText.trim();
                if(!b.getClientRects().length||!["IP","Domain","Registered","Derived"].includes(w))continue;
                const r=b.getBoundingClientRect();(out[w]=out[w]||[]).push([Math.round(r.left),Math.round(r.width)]);
            }return out})()`);
    const hugs = (a, b) => {
        const one = [...(ledgerBadges[a] ?? []), ...(ledgerBadges[b] ?? [])];
        const width = (w) => new Set((ledgerBadges[w] ?? []).map(([, x]) => x));
        return (
            (ledgerBadges[a] ?? []).length > 0 &&
            (ledgerBadges[b] ?? []).length > 0 &&
            new Set(one.map(([left]) => left)).size === 1 &&
            width(a).size === 1 &&
            width(b).size === 1 &&
            [...width(a)][0] !== [...width(b)][0]
        );
    };
    expect(
        hugs("IP", "Domain") && hugs("Registered", "Derived"),
        `/hosts: the kind and source badges start on their column's line and hug their words (${JSON.stringify(ledgerBadges)})`,
    );

    // A host's and an asset's detail page: one header line (the kind's mark, the title and the actions), under it the
    // block of facts, then one row of tabs listing only the sections the record fills, each with its count, the first open
    const detailShape = `(()=>{const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const heads=[...main.querySelectorAll('[data-page-header]')].filter((e)=>e.getClientRects().length>0);
            const box=main.querySelector('[data-detail-sections]');
            const tabs=[...(box?.querySelectorAll('[role=tab]')??[])].map((b)=>({text:b.innerText.replace(/\\s+/g," ").trim(),on:b.getAttribute('aria-selected')==='true'}));
            const tables=[...(box?.querySelectorAll('[data-table]')??[])].map((w)=>{const tb=w.querySelector('table');
                const cols=[...tb.querySelectorAll('col')].map((c)=>c.style.width);
                return {fixed:cols.every(Boolean),sum:cols.reduce((n,c)=>n+(parseFloat(c)||0),0),width:tb.getBoundingClientRect().width,box:box.getBoundingClientRect().width}});
            const factsBlock=heads[0]?.nextElementSibling;
            return {heads:heads.length,facts:!heads[0]?.querySelector('[data-detail-facts]')&&!!factsBlock?.matches('[data-detail-facts]'),under:!!factsBlock?.nextElementSibling?.matches('[data-detail-sections]'),tabs,tables}})()`;
    const tabShown = (label) =>
        wait(
            `[...document.querySelectorAll('[data-main-surface] [data-detail-sections] [role=tab]')].some((b)=>b.getClientRects().length>0&&b.innerText.startsWith(${JSON.stringify(label)}))`,
            `the ${label} tab`,
        );
    const openTab = (label) =>
        evaluate(
            `[...document.querySelectorAll('[data-main-surface] [data-detail-sections] [role=tab]')].find((b)=>b.getClientRects().length>0&&b.innerText.startsWith(${JSON.stringify(label)}))?.dispatchEvent(new MouseEvent("mousedown",{bubbles:true,button:0}))`,
        );
    const tabsAre = (shape, labels) =>
        shape.heads === 1 &&
        shape.facts &&
        shape.under &&
        JSON.stringify(shape.tabs.map((x) => x.text)) === JSON.stringify(labels) &&
        shape.tabs[0].on;

    await open("/hosts/203.0.113.10");
    await show("SSH-2.0-OpenSSH_9.6", "the host's endpoints");
    await tabShown("Findings");
    const hostShape = await evaluate(detailShape);
    expect(
        tabsAre(hostShape, ["Endpoints 3", "Sites 2", "Findings 1"]),
        `/hosts/:host: one header line, the facts under it, and tabs for only the sections the host fills, the first open (${JSON.stringify(hostShape)})`,
    );
    await column("/hosts/:host endpoints", rows, ["22", "53", "8443"], "Port", true);
    await column("/hosts/:host endpoints", rows, ["tcp", "udp"], "Transport");
    await column("/hosts/:host endpoints", rows, ["SSH-2.0-OpenSSH_9.6", "Forbidden"], "Title / Banner", true);
    await openTab("Sites");
    await show("Under maintenance", "the host's sites");
    await column("/hosts/:host sites", rows, ["Example Shop", "Under maintenance"], "Title", true);

    await open("/assets/9103");
    await show("Tiny AS", "the site's IPs");
    await tabShown("Findings");
    const assetShape = await evaluate(detailShape);
    const ipsTable = assetShape.tables.find((tb) => tb.fixed);
    expect(
        tabsAre(assetShape, ["Resolved IPs 3", "Findings 6", "Paths 4"]) &&
            ipsTable &&
            Math.abs(ipsTable.width - ipsTable.sum) <= 1 &&
            ipsTable.width < ipsTable.box - 40,
        `/assets/:id: one header line, the facts under it, tabs for only the sections the asset fills, and the IPs table as wide as its columns (${JSON.stringify(assetShape)})`,
    );
    await column("/assets/:id IPs", rows, ["AS64500", "AS13335", "AS7"], "ASN", true);
    await column("/assets/:id IPs", rows, ["Example Net", "Cloudflare, Inc.", "Tiny AS"], "ASN Name", true);
    await column("/assets/:id IPs", rows, ["US", "DE", "JP"], "Country", true);

    const titles = findings.slice(0, 5).map((_, i) => `Finding ${i + 1}`);
    await open("/overview");
    await show("Finding 5", "the overview's latest findings");
    await column("/overview latest findings", "[data-list-line]", titles);
    await open("/organizations/101");
    await show("Finding 5", "the organization's findings");
    await column("/organizations/:id findings", "[data-list-line]", titles);
    await column(
        "/organizations/:id hosts",
        "[data-list-line]",
        reconHosts.map((h) => h.key),
    );

    await open("/settings/failed-requests");
    await show("Invalid API key", "the failed requests");
    await column(
        "/settings/failed-requests",
        "[data-list-line]",
        failedRequests.map((f) => f.model),
    );

    // On a phone the table scrolls in its own box and the first column, which is the path, scrolls with the rest
    await resize(390, 844, true);
    await open("/paths");
    await show("/api/v1/orders", "the paths on a phone");
    await column(
        "390 /paths",
        rows,
        pathRows.map((p) => p.path),
    );
    const scrolled = await evaluate(`(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const box=main.querySelector('[data-table-frame].overflow-x-auto');
            const path=[...main.querySelectorAll('[data-table] tbody *')].find((e)=>e.childElementCount===0&&e.textContent==="/api/v1/orders");
            const before=Math.round(path.getBoundingClientRect().left);
            box.scrollLeft=200;
            const after=Math.round(path.getBoundingClientRect().left);
            box.scrollLeft=0;
            return {scroll:box.scrollWidth-box.clientWidth,moved:after-before,
                page:document.scrollingElement.scrollWidth-document.scrollingElement.clientWidth};
        })()`);
    expect(
        scrolled.scroll > 0 && scrolled.moved === -Math.min(200, scrolled.scroll) && scrolled.page <= 1,
        `390 /paths: the table scrolls in its own box with its first column, the page does not (${JSON.stringify(scrolled)})`,
    );
    await resize(1440, 900);
    assert.deepEqual(misses, [], "one value per column: record-tabs");
}
