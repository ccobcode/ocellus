// - the networks section and the root networks ledger, the organization's profile, a ledger section's header, back
//   pills that go up to the page's parent, filters that search as you type, and the sessions sub-page under its
//   organization;
import assert from "node:assert/strict";
import { organizationSearches } from "../fixtures/ocellus.mjs";
import { navigation, pill, recordTransitions } from "../navigation.mjs";

export default async function ({ sessionId, evaluate, wait, open, WS }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { relation, click, orgLedger } = navigation({ evaluate, wait }, expect);
    await recordTransitions(sessionId);
    // The networks section: the planes ledger (the root ledger without its organization column); a plane's title opens
    // the asset Graph centered on it
    await relation(
        "an organization's networks section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/networks"]'),
        `location.pathname==="/organizations/101/networks"&&!!document.querySelector('[data-organization-tab] tbody [data-title]')`,
        null,
    );
    const orgPlanes = await orgLedger("networks");
    const orgPlaneLinks = await evaluate(`(()=>{
            const tab=document.querySelector('[data-organization-tab]');
            return {
                rows:tab.querySelectorAll('tbody tr.cursor-pointer').length,
                vpc:[...tab.querySelectorAll('tbody a[data-title]')].find((e)=>e.textContent.trim()==="private:corp-vpc")?.getAttribute('href')??null,
            };
        })()`);
    expect(
        JSON.stringify(orgPlanes.heads) ===
            JSON.stringify(["Plane", "Kind", "CIDR / Owner", "Hosts", "Bridges", "Updated", "Actions"]) &&
            orgPlanes.orgs === 0 &&
            orgPlanes.boxed &&
            orgPlaneLinks.rows === 0 &&
            orgPlaneLinks.vpc === "/organizations/101/graph/network/2",
        `the networks section opens on the planes ledger without its organization column, a plane's title opening the asset Graph on it (${JSON.stringify(orgPlanes)}, ${JSON.stringify(orgPlaneLinks)})`,
    );
    // The merge wizard is in the header's More menu (the root page's header, one more action than its create)
    await evaluate(`(async()=>{
            document.querySelector('[data-organization-tab="networks"] [data-page-header] [data-ledger-slot="menu"] button[aria-label="More"]')
                .dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            const merge=()=>[...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Merge");
            for(let i=0;i<80&&!merge();i++)await new Promise((r)=>setTimeout(r,25));
            merge().click();
        })()`);
    await wait(`!!document.querySelector('[data-merge-preview]')`, "the network merge preview dialog");
    const mergePreviewText = await evaluate(`document.querySelector('[data-merge-preview]').textContent`);
    expect(
        mergePreviewText.includes("lan:host:902/10.20.1.99 -> private:corp-vpc/10.20.1.99") &&
            mergePreviewText.includes("10.20.1.50"),
        `the merge dialog previews key rewrites and duplicate host conflicts (${mergePreviewText})`,
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role="dialog"]')`, "closing the merge dialog");
    // The root networks ledger: every plane, the organization a column linking to its networks section, in the server's
    // order (the global public plane, then private planes newest first)
    await open("/networks");
    await wait(`!!document.querySelector('[data-main-surface] tbody [data-title]')`, "the networks ledger");
    const rootPlanes = await evaluate(`(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            return {
                heads:[...main.querySelectorAll('[data-table] thead th')].map((h)=>h.textContent.trim()),
                planes:[...main.querySelectorAll('tbody [data-title]')].map((e)=>e.textContent.trim()),
                orgs:[...main.querySelectorAll('tbody [data-organization-cell]')].map((a)=>a.getAttribute('href')),
            };
        })()`);
    expect(
        JSON.stringify(rootPlanes.heads) ===
            JSON.stringify([
                "Plane",
                "Kind",
                "Organization",
                "CIDR / Owner",
                "Hosts",
                "Bridges",
                "Updated",
                "Actions",
            ]) &&
            JSON.stringify(rootPlanes.planes) === JSON.stringify(["public", "lan:host:902", "private:corp-vpc"]) &&
            JSON.stringify(rootPlanes.orgs) ===
                JSON.stringify(["/organizations/101/networks", "/organizations/101/networks"]),
        `/networks lists every plane in the server's order, its organization linking to that organization's networks (${JSON.stringify(rootPlanes)})`,
    );
    // The root ledger offers what the organization's section does: creating a private network is the header's one solid
    // action (its dialog picks the organization), and a private plane of an organization with two or more private planes
    // merges from its row, in the same dialog as the section's
    const rootPlaneActions = await evaluate(`(async()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const head=main.querySelector('[data-page-header]');
            const menus={};
            for(const row of main.querySelectorAll('[data-table] tbody tr')){
                const key=row.querySelector('[data-title]').textContent.trim();
                const more=row.querySelector('[data-row-actions] button[aria-label="More"]');
                menus[key]=[];
                if(!more)continue;
                more.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                menus[key]=[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim());
                document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            }
            return {
                create:[...head.querySelectorAll('[data-ledger-slot="create"] button')].map((b)=>b.textContent.trim()),
                menus,
            };
        })()`);
    expect(
        JSON.stringify(rootPlaneActions) ===
            JSON.stringify({
                create: ["Create Network"],
                menus: { public: [], "lan:host:902": ["Merge"], "private:corp-vpc": ["Merge"] },
            }),
        `/networks creates a private network from its header and merges an organization's private planes from their rows (${JSON.stringify(rootPlaneActions)})`,
    );
    await evaluate(`(async()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const row=[...main.querySelectorAll('[data-table] tbody tr')].find((r)=>r.querySelector('[data-title]').textContent.trim()==="private:corp-vpc");
            row.querySelector('[data-row-actions] button[aria-label="More"]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            [...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Merge").click();
        })()`);
    await wait(`!!document.querySelector('[data-merge-preview]')`, "the root ledger's merge dialog with its preview");
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role="dialog"]')`, "closing the root ledger's merge dialog");
    await open("/organizations/101/networks");
    await wait(
        `!!document.querySelector('[data-organization-tab] tbody [data-title]')`,
        "back in the networks section",
    );
    // The organization's profile: who it is, what it is doing, and its creation date in one card
    await open("/organizations/101");
    await wait(`!!document.querySelector('[data-organization-profile] dl')`, "the organization's profile");
    const profile = await evaluate(
        `(()=>{const p=document.querySelector('[data-organization-profile]');return {name:p.querySelector('h2').textContent.trim(),facts:[...p.querySelectorAll('dl dd')].map((d)=>d.textContent.trim())}})()`,
    );
    expect(
        profile.facts.length === 1 && /^\d{4}-\d{2}-\d{2}$/.test(profile.facts[0]),
        `the profile shows only the creation date (${JSON.stringify(profile)})`,
    );
    for (const tab of ["", "/settings", "/recon"]) {
        await open(`/organizations/101${tab}`);
        await wait(`!!document.querySelector('[data-organization-tab] [data-bands] > *')`, `the section ${tab || "/"}`);
        // A ruled stack starts with its first band's 1px rule; a card stack (the overview and recon) with its first card,
        // a filled surface without a border
        const start = await evaluate(`(()=>{
            const first=document.querySelector('[data-organization-tab] [data-bands] > *');
            if(!first.closest('[data-bands="cards"]'))return getComputedStyle(first).borderTopWidth;
            const s=getComputedStyle(first.matches('[data-band-columns]')?first.firstElementChild:first);
            return s.borderTopWidth==='0px'&&s.backgroundColor!=='rgba(0, 0, 0, 0)'?'card':'not a card';
        })()`);
        expect(
            start === (tab === "/settings" ? "1px" : "card"),
            `the section ${tab || "/"} starts its bands with ${tab === "/settings" ? "one 1px rule" : "a filled card"} (got ${start})`,
        );
    }
    // A ledger section has no readouts: the root page's header (its title and search on one row) over the ledger
    for (const tab of ["/networks", "/hosts", "/findings", "/resources"]) {
        await open(`/organizations/101${tab}`);
        await wait(`!!document.querySelector('[data-organization-tab] [data-page-header] h1')`, `the section ${tab}`);
        const head = await evaluate(`(()=>{
                const s=document.querySelector('[data-organization-tab]');
                const mid=(r)=>(r.top+r.bottom)/2;
                const form=s.querySelector('[data-page-header] form[aria-label]');
                return {readouts:s.querySelectorAll('[data-readout],[data-bands]').length,titles:s.querySelectorAll('h1').length,
                    offset:form?Math.abs(mid(s.querySelector('h1').getBoundingClientRect())-mid(form.getBoundingClientRect())):-1};
            })()`);
        expect(
            head.readouts === 0 && head.titles === 1 && head.offset >= 0 && head.offset < 4,
            `the section ${tab} is the root page's header over its ledger (${JSON.stringify(head)})`,
        );
    }
    // The back pill goes up to the page's parent, never sideways back to the page before (no parent/child ping-pong):
    // an asset opened from a finding goes up to Assets, and the pill says so.
    await open("/findings/501");
    await wait(`!!document.querySelector('[data-main-surface] a[href="/assets/9001"]')`, "the finding's assets");
    await click('[data-main-surface] a[href="/assets/9001"]')();
    await wait(
        `location.pathname==="/assets/9001"&&document.querySelector('[data-main-surface] header')?.textContent.includes("shop.example.test:443")`,
        "asset 9001",
    );
    const pillLabel = await evaluate(`${pill}.textContent.trim()`);
    expect(pillLabel === "Assets", `the back pill names the parent it goes to (got ${JSON.stringify(pillLabel)})`);
    await relation(
        "the back pill of a page entered sideways",
        click("[data-main-surface] header button:has(.lucide-arrow-left)"),
        `location.pathname==="/assets"||location.pathname==="/findings/501"`,
        "drill-out",
    );
    expect(
        (await evaluate(`location.pathname`)) === "/assets",
        `the back pill goes up to the parent, not back to the page before (at ${await evaluate(`location.pathname`)})`,
    );
    await open("/resources");
    await relation(
        "opening a resource from the resources list",
        click('[data-main-surface] a[href="/resources/701"]'),
        `location.pathname==="/resources/701"&&!!document.querySelector('[data-detail-facts]')`,
        "drill-in",
    );
    await relation(
        "the resource page's back button",
        click("[data-main-surface] header button:has(.lucide-arrow-left)"),
        `location.pathname==="/resources"`,
        "drill-out",
    );
    // A filter whose options come from another table searches them as you type (q and limit), never listing the whole table.
    await evaluate(
        `document.querySelector('[data-main-surface] [role="combobox"][aria-label="Organization"]').click()`,
    );
    await wait(`!!document.querySelector('[cmdk-input]')`, "the organization filter opens a search box");
    await evaluate(`(document.querySelector('[cmdk-input]').focus(),document.execCommand("insertText",false,"zz"))`);
    await wait(
        `[...document.querySelectorAll('[cmdk-list] [role="status"]')].some((e)=>e.textContent==="No matches")`,
        "a search with no match says so",
    );
    await evaluate(
        `(()=>{const el=document.querySelector('[cmdk-input]');el.select();document.execCommand("insertText",false,"space a")})()`,
    );
    await wait(
        `[...document.querySelectorAll('[cmdk-item]')].some((e)=>e.textContent==="Workspace A")`,
        "the organization filter lists the organizations that match the search",
    );
    assert.ok(
        organizationSearches.some((s) => s.includes("q=space+a") && s.includes("limit=20")),
        `the filter asks the server with q and limit: ${JSON.stringify(organizationSearches)}`,
    );
    await evaluate(`[...document.querySelectorAll('[cmdk-item]')].find((e)=>e.textContent==="Workspace A").click()`);
    await wait(
        `document.querySelector('[data-main-surface] [role="combobox"][aria-label="Organization"]')?.textContent==="Workspace A"&&!document.querySelector('[cmdk-input]')`,
        "picking an organization closes the search and shows its name",
    );
    await open(`${WS}/sessions/1012`);
    await wait(`!!document.querySelector('[data-child-session-back]')`, "child session view");
    await relation(
        "a child session's back button",
        click("[data-child-session-back]"),
        `location.pathname==="/organizations/101/sessions/1011"`,
        "drill-out",
    );
    await relation(
        "switching sessions in the sessions sub-page's sidebar",
        click("[data-left-sidebar] [data-team-roster] [data-session-row] button"),
        `/^\\/organizations\\/101\\/sessions\\/\\d+$/.test(location.pathname)&&location.pathname!=="/organizations/101/sessions/1011"`,
        null,
    );
    // The sessions sub-page sits under its organization as /sessions under the console: its back pill goes up to the
    // organization, the organization sidebar's Sessions › drills back in
    await relation(
        "the sessions sub-page's back pill",
        click("[data-workspace-back]"),
        `location.pathname==="/organizations/101"&&location.search===""`,
        "drill-out",
    );
    await relation(
        "the organization sidebar's Sessions",
        click('[data-left-sidebar] a[href="/organizations/101/sessions"]'),
        `/^\\/organizations\\/101\\/sessions\\/\\d+$/.test(location.pathname)`,
        "drill-in",
    );
    assert.deepEqual(misses, [], "page hierarchy: org-pages");
}
