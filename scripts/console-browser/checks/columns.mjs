// - one value per column: where rows differ in what sits before a value (an HTTP method, a status code or none, a target or
//   port of another width before a transport, a scope or relation badge, a username, an ASN, a severity seal or host kind in
//   a list, a model of any length), each value still starts on one line in every row, under a header of its own; on a phone
//   the paths table scrolls in its own box, the path with the rest;
// - the root ledgers (resources, paths) are tables only: an organization column is always a link to that organization's
//   tab of the ledger's kind, no row is clickable as a whole (a record opens from its title, a path's host is a link), and a
//   sortable column header cycles ascending, descending and the default order (by id), asking the server each time;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { send } from "../chrome.mjs";
import { pathRows, resourceRows, sortsAsked } from "../fixtures/ocellus.mjs";
import { alignment, rows } from "../alignment.mjs";

export default async function ({ sessionId, evaluate, wait, open }) {
    // One value per column (@docs/internals/console.md#视觉): rows that differ in what a merged cell would put in front of a
    // value (an HTTP method, a status code or none, a transport after ports and targets of other widths, a scope or relation
    // badge, a username, an ASN, a severity seal or a host kind in a list) still start each value on one line, and each split
    // value has its own header (on its line when nothing is drawn in front of it). Misses are reported together.
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { column, show } = alignment({ evaluate, wait }, expect);
    await open("/paths");
    await show("/api/v1/orders", "the paths");
    await column(
        "/paths",
        rows,
        pathRows.map((p) => p.method),
        "Method",
    );
    await column(
        "/paths",
        rows,
        pathRows.map((p) => p.path),
        "Path",
        true,
    );
    await column("/paths", rows, pathRows.map((p) => p.description).filter(Boolean), "Description", true);

    await open("/resources");
    await show("administrator", "the resources");
    await column(
        "/resources",
        rows,
        resourceRows.map((c) => c.username),
        "Username",
        true,
    );
    await column(
        "/resources",
        rows,
        resourceRows.map((c) => c.address),
        "Address",
        true,
    );

    // A ledger's organization column is always a link, to the organization's tab of the ledger's kind; no row is clickable as
    // a whole: a record opens from its title (a path has no page of its own: its host and organization are links)
    const ledger = () =>
        evaluate(`(()=>{const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                const body=main.querySelector('[data-table] tbody');
                return {orgs:[...body.querySelectorAll('[data-organization-cell]')].map((a)=>a.getAttribute('href')),
                    rows:body.querySelectorAll('tr').length,clickable:body.querySelectorAll('tr.cursor-pointer').length,
                    titles:body.querySelectorAll('a[data-title]').length,
                    hosts:body.querySelectorAll('a[href^="/hosts/"]').length}})()`);
    const resourceLedger = await ledger();
    const resourceHeads = await evaluate(
        `[...[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0).querySelectorAll('[data-table] thead th')].map((h)=>h.textContent.trim())`,
    );
    expect(
        JSON.stringify(resourceHeads) ===
            JSON.stringify(["Username", "Kind", "Address", "Title", "Organization", "Status", "Updated", "Actions"]),
        `/resources: the columns are username, kind, address, title, organization, status, time and actions (${JSON.stringify(resourceHeads)})`,
    );
    expect(
        resourceLedger.orgs.length === resourceLedger.rows &&
            resourceLedger.rows > 0 &&
            resourceLedger.orgs.every((h) => h === "/organizations/101/resources") &&
            resourceLedger.clickable === 0 &&
            resourceLedger.titles === resourceLedger.rows,
        `/resources: no row is clickable as a whole, each title opens its resource, its organization links to the organization's resources (${JSON.stringify(resourceLedger)})`,
    );
    // Every clickable title underlines one way on hover: a ledger's title cell and a host ledger's address read the same
    const titleHover = async (sel) => {
        const find = `[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0).querySelector(${JSON.stringify(sel)})`;
        const at = await evaluate(
            `(()=>{const r=${find}.getBoundingClientRect();return {x:r.left+4,y:r.top+r.height/2}})()`,
        );
        await send("Input.dispatchMouseEvent", { type: "mouseMoved", ...at }, sessionId);
        await sleep(150);
        const style = await evaluate(
            `(()=>{const c=getComputedStyle(${find});return {line:c.textDecorationLine,offset:c.textUnderlineOffset,color:c.color}})()`,
        );
        await send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 2, y: 200 }, sessionId);
        return style;
    };
    const ledgerTitleHover = await titleHover("[data-table] tbody a[data-title]");
    expect(
        ledgerTitleHover.line === "underline",
        `/resources: a hovered title is underlined (${JSON.stringify(ledgerTitleHover)})`,
    );
    // The Updated header cycles ascending, descending and back to the default order, asking the server each time
    const sortHead = `[...[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0).querySelectorAll('[data-table] thead th')].find((h)=>h.textContent.trim()==="Updated")`;
    const cycle = [];
    for (let i = 0; i < 3; i++) {
        await evaluate(`${sortHead}.querySelector('button').click()`);
        await sleep(400);
        cycle.push([sortsAsked.get("/api/v1/resources"), await evaluate(`${sortHead}.getAttribute('aria-sort')`)]);
    }
    // Back to the default order the list is the one first read (cached), so the last order asked stays the descending one
    expect(
        JSON.stringify(cycle) ===
            JSON.stringify([
                ["updated_at", "ascending"],
                ["-updated_at", "descending"],
                ["-updated_at", null],
            ]),
        `/resources: the Updated header cycles ascending, descending and the default order, asking the server for each order (${JSON.stringify(cycle)})`,
    );
    // A row shows its secret inline; probing, validity and deleting sit in its More menu, Delete last and apart
    const rowActions = await evaluate(`(async()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const out=[];
            for(const row of main.querySelectorAll('[data-table] tbody tr')){
                const cell=row.querySelector('[data-row-actions]');
                const inline=[...cell.querySelectorAll('button:not([aria-label="More"]),a')].map((b)=>b.textContent.trim());
                cell.querySelector('button[aria-label="More"]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                out.push({inline,menu:[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim())});
                document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            }
            return out;
        })()`);
    expect(
        rowActions.length > 0 &&
            rowActions.some((r) => r.menu.includes("Probe")) &&
            rowActions.every((r) => r.menu.at(-1) === "Delete" && r.inline.every((s) => s === "Secret")),
        `/resources: the secret is inline, probing, validity and Delete (last) are in each row's More menu (${JSON.stringify(rowActions)})`,
    );
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0).querySelector('[data-table] thead [role="checkbox"]').click()`,
    );
    await wait(
        `[...document.querySelectorAll('[data-main-surface] button')].some((b)=>/^Probe \\(\\d+\\)$/.test(b.textContent.trim()))`,
        "batch probe button after selecting all resources",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>/^Probe \\(\\d+\\)$/.test(b.textContent.trim())).click()`,
    );
    await wait(
        `!!document.querySelector('[role="dialog"]')&&document.querySelector('[role="dialog"]').textContent.includes("Batch Run Resource Probes")`,
        "batch probe dialog",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role="dialog"]')`, "closing batch probe dialog");
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>b.textContent.trim()==="Clear").click()`,
    );
    await open("/paths");
    await show("/api/v1/orders", "the paths");
    const pathLedger = await ledger();
    expect(
        pathLedger.orgs.length === pathLedger.rows &&
            pathLedger.rows > 0 &&
            pathLedger.orgs.every((h) => h === "/organizations/101/paths") &&
            pathLedger.hosts === pathLedger.rows &&
            pathLedger.clickable === 0,
        `/paths: rows are inert, host and organization (to its paths section) are links (${JSON.stringify(pathLedger)})`,
    );

    await open("/assets");
    await show("Under maintenance", "the assets");
    await column("/assets", rows, ["tcp", "udp"], "Transport");
    await column("/assets", rows, ["200", "403"], "Status Code", true);
    await column(
        "/assets",
        rows,
        ["SSH-2.0-OpenSSH_9.6", "Forbidden", "Example Shop", "Under maintenance"],
        "Title / Banner",
        true,
    );

    await open("/hosts");
    await show("mail.example.test", "the hosts");
    const hostTitleHover = await titleHover("[data-table] tbody tr td:first-child a");
    expect(
        JSON.stringify(hostTitleHover) === JSON.stringify(ledgerTitleHover),
        `/hosts: a hovered address underlines like a ledger's title (${JSON.stringify(hostTitleHover)} vs ${JSON.stringify(ledgerTitleHover)})`,
    );
    await column("/hosts", rows, ["shop.example.test", "api.example.test"], "Resolved From", true);
    await column("/hosts", rows, ["cname", "a", "aaaa"], "Relation");
    assert.deepEqual(misses, [], "one value per column: columns");
}
