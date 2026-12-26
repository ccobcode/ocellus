// - Motive's Graph pane draws with the shared graph engine handed to the plugin by the host;
// - the asset graph is a unified left-to-right network & asset topology opened from the top right of the network, host,
//   asset, resource, finding and bridge ledgers (root on all organizations, an organization on itself) and from a record's
//   detail on that record (a resource's from its More menu or reachability card); clicking a node highlights its live
//   reachable route and separates discovery provenance in the card, clicking a ring expands more linked items in place,
//   and each graph has its own address: an organization's under the organization, selecting a node replaces it;
// - the kinds above the asset graph are one choice, as Motive's lenses are: picking one lights it in place, dropping any
//   selection, and takes nothing off the graph; one left behind by an organization without that kind stays off after;
// - a graph hidden behind another tab of the side pane keeps its view: its rows still hold their names once it shows again;
// - zooming out never leaves bare shapes: names shrink with their rows and the zoom stops while every row still holds its name;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { errors } from "../chrome.mjs";
import { fixture, graphReads, organization } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open }) {
    {
        const graph = `document.querySelector('[data-asset-graph]')`;
        const card = `${graph}?.querySelector('[data-asset-graph-card]')`;
        const cardKind = `${card}?.getAttribute('data-asset-graph-card')`;
        const node = (key) => `${graph}.querySelector('[data-graph-node="${key}"]')`;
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
            const within = route.startsWith("/organizations/");
            const at = within ? "/organizations/101/graph" : "/graph";
            await wait(
                `location.pathname==="${at}"&&${cardKind}==="${within ? "organization" : "all"}"&&!!${graph}.querySelector('[data-asset-graph-canvas] canvas')`,
                `${route}: the graph page on ${within ? "the organization" : "all organizations"}`,
            );
            const box = await evaluate(
                `(()=>{const c=${graph}.querySelector('canvas').getBoundingClientRect();const m=document.querySelector('[data-main-surface]').getBoundingClientRect();return {cw:Math.round(c.width),ch:Math.round(c.height),mw:Math.round(m.width),mh:Math.round(m.height),bottom:Math.round(c.bottom),scroll:document.scrollingElement.scrollHeight-innerHeight}})()`,
            );
            assert.ok(
                box.cw > box.mw - 80 && box.ch > box.mh / 2 && box.bottom <= 900 && box.scroll <= 0,
                `${route}: the canvas fills the window and the page does not scroll (${JSON.stringify(box)})`,
            );
            await evaluate(`history.back()`);
            await wait(`location.pathname==="${route}"`, `${route}: Back returns to the ledger`);
        }

        // Opening from a host's detail focuses that host in its organization's graph
        await open("/organizations/101/hosts/203.0.113.10");
        await evaluate(
            `[...document.querySelectorAll('[data-main-surface] header a')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Graph").click()`,
        );
        await wait(
            `location.pathname==="/organizations/101/graph/host/912"&&${cardKind}==="host"`,
            "a host's detail opening its graph",
        );
        await evaluate(`history.back()`);
        await wait(
            `location.pathname==="/organizations/101/hosts/203.0.113.10"`,
            "Back returns from the graph to the host's detail",
        );

        // The unified topology: all network planes, nodes, bridges, hosts, resources and findings are drawn together;
        // clicking a node switches focus in place without growing browser history, separates live reachability from
        // discovery provenance, and clicking a ring expands the rest of its group in place.
        await open("/graph/host/912");
        await wait(`${cardKind}==="host"`, "the host's graph across organizations");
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
        await open("/organizations/101/resources/701");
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
            `location.pathname==="/organizations/101/graph/resource/701"&&${cardKind}==="resource"`,
            "the resource's menu opening its graph",
        );

        // Zoomed all the way out by the wheel, one step out, and fitted: every shape in view keeps its name
        await open("/organizations/101/graph");
        const canvas = `${graph}?.querySelector('[data-asset-graph-canvas] canvas')`;
        const named = `(()=>{const [n,of]=(${canvas}?.dataset.labels??"0/1").split("/").map(Number);return of>5&&n===of})()`;
        const press = (label) =>
            evaluate(
                `[...${graph}.querySelectorAll('button')].find((b)=>b.getAttribute('aria-label')===${JSON.stringify(label)}).click()`,
            );
        await wait(`!!${canvas}?.dataset.labels`, "the organization's graph drawn");
        await press("Fit all");
        await wait(named, "fitted, every node is named");
        await press("Zoom out");
        await sleep(300);
        assert.ok(await evaluate(named), "one step out of the fitted graph, every node is still named");
        await evaluate(
            `(()=>{for(let i=0;i<40;i++)${canvas}.dispatchEvent(new WheelEvent("wheel",{deltaY:240,bubbles:true,cancelable:true}))})()`,
        );
        await sleep(300);
        assert.ok(await evaluate(named), "zoomed out as far as it goes, every node is still named");

        // The lens above the graph: one kind at a time, All to begin with; picking one lets go of the selected node
        const lens = `(()=>{const s=${graph}.querySelector('[data-graph-head] [data-segmented]');return {on:[...s.querySelectorAll('[aria-pressed=true]')].map((b)=>b.textContent),all:[...s.querySelectorAll('button')].map((b)=>b.textContent)}})()`;
        const drawn = `[...${graph}.querySelectorAll('[data-graph-node]')].map((b)=>b.getAttribute('data-graph-node')).join()`;
        const whole = await evaluate(drawn);
        const lenses = await evaluate(lens);
        assert.deepEqual(lenses.on, ["All"], `the graph opens on every kind (${JSON.stringify(lenses)})`);
        assert.ok(lenses.all.includes("Host") && lenses.all.includes("Finding"), JSON.stringify(lenses));
        await evaluate(`${node("host:912")}.click()`);
        await wait(`${cardKind}==="host"`, "a node selected before a lens");
        await evaluate(
            `[...${graph}.querySelectorAll('[data-graph-head] [data-segmented] button')].find((b)=>b.textContent==="Finding").click()`,
        );
        await wait(
            `${cardKind}==="organization"&&location.pathname==="/organizations/101/graph"`,
            "a lens lets go of the selected node",
        );
        assert.deepEqual((await evaluate(lens)).on, ["Finding"], "one lens is on at a time");
        assert.equal(await evaluate(drawn), whole, "a lens takes nothing off the graph");

        // Narrowing to an organization that has no finding puts the lens back on every kind, and it stays there
        fixture.organizations = [{ ...organization, id: 102, workspace_id: 102, key: "org-b", name: "Workspace B" }];
        await open("/graph");
        await wait(`${cardKind}==="all"&&${drawn}.includes("finding:")`, "the graph of every organization");
        await evaluate(
            `[...${graph}.querySelectorAll('[data-graph-head] [data-segmented] button')].find((b)=>b.textContent==="Finding").click()`,
        );
        await wait(`${lens}.on.join()==="Finding"`, "the Finding lens");
        for (const [name, kinds] of [
            ["Workspace B", `!${lens}.all.includes("Finding")`],
            ["Workspace A", `${lens}.all.includes("Finding")`],
        ]) {
            const option = `[...document.querySelectorAll('[role=option]')].find((o)=>o.textContent.includes("${name}"))`;
            await evaluate(`${graph}.querySelector('[data-graph-head] [role=combobox]').click()`);
            await wait(`!!${option}`, `${name} in the organization filter`);
            await evaluate(`${option}.click()`);
            await wait(`${cardKind}==="organization"&&${kinds}`, `the graph of ${name}`);
            assert.deepEqual((await evaluate(lens)).on, ["All"], `${name}'s graph shows every kind`);
        }
        fixture.organizations = [];

        // Behind another tab of the side pane the canvas has no size; back in front, its rows hold their names as before
        {
            const canvas = `document.querySelector('[data-side-pane] [data-asset-graph-canvas] canvas')`;
            const named = `Number((${canvas}?.dataset.labels??"0/0").split("/")[0])`;
            const tab = (selected) =>
                `document.querySelector('[data-side-pane] .window-tab [role=tab][aria-selected="${selected}"]')`;
            await open("/organizations/101/sessions/1011?side=/organizations/101/findings/501");
            await wait(`!!document.querySelector('[data-side-pane][data-open] h1')`, "a finding in the side pane");
            await open("/organizations/101/sessions/1011?side=/organizations/101/graph");
            await wait(`${named}>0`, "the graph in the side pane");
            await sleep(1500);
            const before = await evaluate(named);
            await evaluate(`${tab(false)}.click()`);
            await wait(`${canvas}?.clientHeight===0`, "the graph behind the finding's tab");
            await sleep(300);
            await evaluate(`${tab(false)}.click()`);
            await wait(`${canvas}?.clientHeight>0`, "the graph in front again");
            await sleep(1500);
            const after = await evaluate(named);
            assert.ok(
                after >= before,
                `the graph keeps its names when it shows again (${before} before, ${after} after)`,
            );
        }

        // An organization's graph: selecting updates the address in place, topology fetches stay scoped to the
        // organization, and the card opens the record within the organization
        const readsBefore = graphReads.length;
        await open("/organizations/101/graph");
        await wait(`${cardKind}==="organization"`, "the organization's graph");
        const orgDepth = await evaluate(`history.length`);
        await evaluate(`${node("host:912")}.click()`);
        await wait(
            `${cardKind}==="host"&&location.pathname==="/organizations/101/graph/host/912"`,
            "selecting inside the organization updates the address in place",
        );
        assert.equal(await evaluate(`history.length`), orgDepth, "selecting nodes adds no step to go back through");
        assert.ok(
            graphReads.slice(readsBefore).every((r) => new URLSearchParams(r.q).get("organization_id") === "101"),
            "inside the organization the topology fetch is scoped to the organization",
        );
        assert.equal(
            await evaluate(`${card}.querySelector('footer a')?.getAttribute('href')`),
            "/organizations/101/hosts/203.0.113.10",
            "the card opens the host within the organization",
        );
        assert.deepEqual(errors.slice(errorsBefore), [], "the graph throws nothing");
    }

    // Motive's Graph draws with the console's graph engine (@ocellus/design's GraphScene, handed to the plugin through the
    // plugin runtime): the real Motive bundle opens its Graph pane, the canvas fills the pane and nothing throws
    {
        const errorsBefore = errors.length;
        fixture.realMotive = true;
        await open("/organizations/101/plugins/motive/graph");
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
        // The host modules it imports keep their file names from one release to the next, so their addresses carry a
        // fingerprint: a browser that cached the last release's never hands them to this one's plugin
        const shims = await evaluate(
            `Object.values(JSON.parse(document.querySelector('script[type=importmap]').textContent).imports)`,
        );
        assert.ok(
            shims.length >= 5 && shims.every((s) => /^\/plugin-runtime\/[a-z-]+\.js\?v=[0-9a-f]{8}$/.test(s)),
            `the plugin runtime's addresses change with its content (${JSON.stringify(shims)})`,
        );
    }
}
