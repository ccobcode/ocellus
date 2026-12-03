// - Motive's Graph pane draws with the shared graph engine handed to the plugin by the host;
// - the asset graph is a unified left-to-right network & asset topology opened from the top right of the network, host,
//   asset, resource, finding and bridge ledgers (root on all organizations, an organization on itself) and from a record's
//   detail on that record (a resource's from its More menu or reachability card); clicking a node highlights its live
//   reachable route and separates discovery provenance in the card, clicking a ring expands more linked items in place,
//   and inside an organization every entry lands in its one Graph tab;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { errors } from "../chrome.mjs";
import { fixture, graphReads } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open }) {
    {
        const graph = `document.querySelector('[data-asset-graph]')`;
        const card = `${graph}?.querySelector('[data-asset-graph-card]')`;
        const cardKind = `${card}?.getAttribute('data-asset-graph-card')`;
        const node = (key) => `${graph}.querySelector('[data-graph-node="${key}"]')`;
        const graphTabs = `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].filter((e)=>e.textContent.trim()==="Asset Graph").length`;
        const pill = "[data-main-surface] header button:has(.lucide-arrow-left)";
        const windowTabs = `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].map((e)=>e.textContent.trim())`;
        const graphTab = `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].find((e)=>e.textContent.trim()==="Asset Graph")?.querySelector('button:not([role=tab])')`;
        const closeGraphTab = async (what) => {
            await wait(
                `!!${graphTab}`,
                `${what}: the Graph tab can close (${JSON.stringify(await evaluate(windowTabs))})`,
            );
            await evaluate(`${graphTab}.click()`);
            await wait(`${graphTabs}===0`, `${what}: closing the Graph tab`);
        };
        const errorsBefore = errors.length;
        for (const route of [
            "/networks",
            "/hosts",
            "/assets",
            "/resources",
            "/findings",
            "/bridges",
            "/organizations/101/networks",
            "/organizations/101/hosts",
            "/organizations/101/assets",
            "/organizations/101/resources",
            "/organizations/101/findings",
            "/organizations/101/bridges",
        ]) {
            await open(route);
            const entry = `[...document.querySelectorAll('[data-main-surface] a,[data-main-surface] button')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Graph")`;
            await wait(`!!${entry}`, `${route}: the Graph entry`);
            const placed = await evaluate(`(()=>{
                const b=${entry}.getBoundingClientRect();
                return {right:Math.round(innerWidth-b.right),top:Math.round(b.top)};
            })()`);
            assert.ok(
                placed.right < 420 && placed.top < 140,
                `${route}: Graph sits at the top right (${JSON.stringify(placed)})`,
            );
            await evaluate(`${entry}.click()`);
            if (route.startsWith("/organizations/")) {
                await wait(
                    `${cardKind}==="organization"&&!!${graph}.querySelector('[data-asset-graph-canvas] canvas')&&location.pathname==="${route}"&&${graphTabs}===1`,
                    `${route}: the organization's one Graph tab on the organization, the view back on the ledger`,
                );
                await closeGraphTab(route);
            } else {
                await wait(
                    `location.pathname==="/graph"&&${cardKind}==="all"&&!!${graph}.querySelector('[data-asset-graph-canvas] canvas')`,
                    `${route}: the graph page on all organizations`,
                );
                const box = await evaluate(
                    `(()=>{const c=${graph}.querySelector('canvas').getBoundingClientRect();const m=document.querySelector('[data-main-surface]').getBoundingClientRect();return {cw:Math.round(c.width),ch:Math.round(c.height),mw:Math.round(m.width),mh:Math.round(m.height)}})()`,
                );
                assert.ok(
                    box.cw > box.mw - 80 && box.ch > box.mh / 2,
                    `${route}: the canvas fills the page (${JSON.stringify(box)})`,
                );
                await evaluate(`history.back()`);
                await wait(`location.pathname==="${route}"`, `${route}: Back returns to the ledger`);
            }
        }

        // Opening from a host's detail focuses that host inside the unified topology: all network planes, nodes,
        // bridges, hosts, resources and findings are drawn together; clicking a node switches focus in place without
        // growing browser history, separates live reachability from discovery provenance, and clicking a ring expands
        // the rest of its group in place.
        await open("/hosts/203.0.113.10");
        await evaluate(
            `[...document.querySelectorAll('[data-main-surface] header a')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Graph").click()`,
        );
        await wait(`location.pathname==="/graph/host/912"&&${cardKind}==="host"`, "a host's detail opening its graph");
        const host = await evaluate(
            `(()=>{const c=${card};return {href:c.querySelector('footer a')?.getAttribute('href'),hasRoute:!!c.querySelector('[data-graph-route-section]'),nodes:[...${graph}.querySelectorAll('[data-graph-node]')].map((b)=>b.getAttribute('data-graph-node'))}})()`,
        );
        assert.equal(host.href, "/hosts/203.0.113.10", "the card opens the host's detail");
        assert.equal(host.hasRoute, true, "the host's card displays its reachable route section");
        for (const key of [
            "node:2",
            "bridge:10",
            "network:1",
            "network:2",
            "network:3",
            "host:912",
            "host:7002",
            "host:920",
            "resource:701",
            "resource:702",
            "resource:703",
            "asset:9103",
            "finding:8",
            "ring:host:912>has_asset.asset",
        ]) {
            assert.ok(host.nodes.includes(key), `topology contains ${key} (${JSON.stringify(host.nodes)})`);
        }

        const depth = await evaluate(`history.length`);
        await evaluate(`${node("resource:702")}.click()`);
        await wait(
            `location.pathname==="/graph/resource/702"&&${cardKind}==="resource"&&!!${card}.querySelector('[data-graph-route-section]')&&!!${card}.querySelector('[data-graph-provenance-section]')`,
            "clicking a resource shows both its live reachable route and its separate discovery provenance",
        );
        assert.equal(await evaluate(`history.length`), depth, "selecting nodes replaces the address in place");

        // Expand host:912's remaining assets via its ring in place: the group is read page by page in its own order,
        // skipping what the topology already drew, until the ring has nothing left
        const ring = node("ring:host:912>has_asset.asset");
        await evaluate(`${ring}.click()`);
        await wait(`!!${node("asset:9119")}&&!!${ring}`, "a ring draws the next page of its group in place");
        await evaluate(`${ring}.click()`);
        await wait(`!${ring}&&!!${node("asset:9121")}`, "the ring goes once its group is read to the end");
        const offsets = graphReads
            .filter((r) => r.key === "host:912" && r.links && r.q.includes("rel=has_asset"))
            .map((r) => new URLSearchParams(r.q).get("offset"));
        assert.deepEqual(offsets, ["0", "12"], "the group's pages are read in order from its start");

        // Overview button returns the card to the topology overview
        await evaluate(
            `[...${card}.querySelectorAll('footer button')].find((b)=>b.textContent.trim()==="Overview").click()`,
        );
        await wait(
            `${cardKind}==="all"&&location.pathname==="/graph"`,
            "Overview returns to the topology overview card",
        );
        await evaluate(`document.querySelector('${pill}').click()`);
        await wait(`location.pathname==="/hosts/203.0.113.10"`, "the back pill returns to the host's detail");

        // A finding card states its severity once and opens its detail
        await open("/graph/finding/8");
        await wait(`${cardKind}==="finding"`, "the finding's graph");
        const finding = await evaluate(
            `(()=>{const c=${card};return {text:c.textContent,href:c.querySelector('footer a')?.getAttribute('href'),hasRoute:!!c.querySelector('[data-graph-route-section]')}})()`,
        );
        assert.equal(finding.href, "/findings/8", "the card opens the finding");
        assert.equal(finding.hasRoute, true, "the finding's card shows the reachable route to its host's plane");
        assert.equal(
            finding.text.split("High").length - 1,
            1,
            `the card states the finding's severity once, on its badge (${finding.text})`,
        );

        // A resource's detail keeps one action in its header: View in Graph is in its More menu
        await open("/resources/701");
        await wait(
            `!!document.querySelector('[data-main-surface] header button[aria-label="More"]')`,
            "the resource's More menu",
        );
        await evaluate(
            `document.querySelector('[data-main-surface] header button[aria-label="More"]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}))`,
        );
        await wait(
            `[...document.querySelectorAll('[role=menu] [role=menuitem]')].some((e)=>e.textContent.trim()==="View in Graph")`,
            "View in Graph in the resource's menu",
        );
        await evaluate(
            `[...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="View in Graph").click()`,
        );
        await wait(
            `location.pathname==="/graph/resource/701"&&${cardKind}==="resource"`,
            "the resource's menu opening its graph",
        );

        // In an organization every entry lands in the one Graph tab: selecting updates the tab in place, the view stays
        // put, topology fetches stay scoped to the organization, and the card opens the record within the organization
        await open("/organizations/101/networks");
        const readsBefore = graphReads.length;
        await evaluate(
            `[...document.querySelectorAll('[data-main-surface] a,[data-main-surface] button')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Graph").click()`,
        );
        await wait(`${cardKind}==="organization"&&${graphTabs}===1`, "the organization's Graph tab");
        await evaluate(`${node("host:912")}.click()`);
        await wait(
            `${cardKind}==="host"&&location.pathname==="/organizations/101/networks"&&${graphTabs}===1`,
            "selecting inside the organization updates the tab in place",
        );
        assert.ok(
            graphReads.slice(readsBefore).every((r) => new URLSearchParams(r.q).get("organization_id") === "101"),
            "inside the organization the topology fetch is scoped to the organization",
        );
        assert.equal(
            await evaluate(`${card}.querySelector('footer a')?.getAttribute('href')`),
            "/organizations/101/hosts/203.0.113.10",
            "the card opens the host within the organization",
        );
        await closeGraphTab("the organization's topology");
        assert.deepEqual(errors.slice(errorsBefore), [], "the graph throws nothing");
    }

    // Motive's Graph draws with the console's graph engine (@ocellus/design's GraphScene, handed to the plugin through the
    // plugin runtime): the real Motive bundle opens its Graph pane, the canvas fills the pane and nothing throws
    {
        const errorsBefore = errors.length;
        fixture.realMotive = true;
        await open("/organizations/101?tab=motive/graph");
        await wait(
            `!!document.querySelector('[data-main-surface] canvas[role="img"]')`,
            "Motive's Graph canvas from the shared engine",
        );
        await sleep(1500);
        const canvas = await evaluate(
            `(()=>{const c=document.querySelector('[data-main-surface] canvas[role="img"]').getBoundingClientRect();return {w:Math.round(c.width),h:Math.round(c.height)}})()`,
        );
        assert.ok(canvas.w > 400 && canvas.h > 300, `Motive's Graph canvas fills its pane (${JSON.stringify(canvas)})`);
        fixture.realMotive = false;
        assert.deepEqual(errors.slice(errorsBefore), [], "Motive's Graph throws nothing");
    }
}
