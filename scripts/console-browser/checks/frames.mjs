// - page hierarchy: the sidebar header is one band with the workspace's tab strip and one spec in every frame (the first entry
//   at one height); details, back buttons, the workspace and settings each carry their relation's transition, sidebar switches
//   within one level none; input that arrives while a page transition has yet to run its update lands on the updated page;
//   a back pill goes up to its page's parent and names it, never sideways back to the page before;
// - the organizations ledger says per organization whether it is working (sessions or jobs running) and its last
//   activity, the working ones first;
import assert from "node:assert/strict";
import { navigation, recordTransitions } from "../navigation.mjs";

export default async function ({ sessionId, evaluate, wait, open, mod, contentTabs, WS, routes }) {
    // Page hierarchy (@docs/internals/console.md#页面层级): the sidebar header is one band with the workspace's tab strip
    // (its pill and title on the tab labels' center line), one spec in every frame with the first entry at one height, and
    // every relation between two levels carries its own transition type, a switch within one level none. Misses are collected
    // and reported together.
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { relation, click } = navigation({ evaluate, wait }, expect);
    const frameTop = `(()=>{
            const shown=(el)=>!!el&&el.getClientRects().length>0&&el.getBoundingClientRect().width>0;
            const mid=(r)=>(r.top+r.bottom)/2;
            const textMid=(node)=>{const range=document.createRange();range.selectNodeContents(node);return mid(range.getBoundingClientRect())};
            const header=[...document.querySelectorAll('[data-sidebar-header]')].find(shown);
            const s=header&&getComputedStyle(header);
            const title=header&&header.querySelector('[data-sidebar-title]');
            const pill=header&&header.querySelector('[data-slot=button]');
            const item=[...document.querySelectorAll('[data-left-sidebar] nav :is(a,button)')].find(shown);
            const label=[...document.querySelectorAll('[data-window-titlebar] [role=tab] [data-tab-label]')].find(shown);
            const left=document.querySelector('[data-titlebar-region="left"]');
            let name=null;
            if(shown(left)){const walker=document.createTreeWalker(left,NodeFilter.SHOW_TEXT);for(let n;(n=walker.nextNode());)if(n.textContent.trim()&&!n.parentElement.closest('button'))name=n}
            const back=document.querySelector('[data-workspace-back]');
            return {
                header:header?{height:header.getBoundingClientRect().height,top:parseFloat(s.paddingTop),left:parseFloat(s.paddingLeft),
                    title:title?getComputedStyle(title).fontSize:null,
                    pill:pill?pill.getBoundingClientRect().height+'px '+getComputedStyle(pill).fontSize:null}:null,
                item:item?item.getBoundingClientRect().top:null,
                label:label?textMid(label):null,back:shown(back)?mid(back.getBoundingClientRect()):null,name:name?textMid(name):null,
            };
        })()`;
    const tops = {};
    for (const [page, route] of routes) {
        await open(route);
        if (page === "workspace") await wait(`${contentTabs}>0`, "the workspace tab title");
        tops[page] = await evaluate(frameTop);
    }
    const ws = tops.workspace;
    expect(
        Number.isFinite(ws.back) && Number.isFinite(ws.label) && Math.abs(ws.back - ws.label) <= 1,
        `workspace: the sidebar header's back pill sits on the tab labels' center line (${ws.back} vs ${ws.label})`,
    );
    expect(ws.name === null, `workspace: the sidebar header omits a duplicate organization title (${ws.name})`);
    expect(
        new Set(Object.values(tops).map((top) => top.item)).size === 1,
        `the first sidebar entry starts at one height in every frame (${JSON.stringify(Object.fromEntries(Object.entries(tops).map(([page, top]) => [page, top.item])))})`,
    );
    const heads = Object.entries(tops).map(([page, top]) => [page, top.header]);
    expect(
        heads.every(([, head]) => head),
        `every frame draws its sidebar header with the shared band (${heads.filter(([, head]) => !head).map(([page]) => page)} lack it)`,
    );
    for (const key of ["height", "top", "left", "title", "pill"]) {
        const values = new Set(heads.map(([, head]) => head?.[key]).filter((value) => value != null));
        expect(
            values.size <= 1,
            `the sidebar header's ${key} is one spec across frames (${JSON.stringify(Object.fromEntries(heads.map(([page, head]) => [page, head?.[key]])))})`,
        );
    }
    await recordTransitions(sessionId);
    await open("/overview");
    await relation(
        "switching top-level pages in the sidebar",
        click('[data-left-sidebar] a[href="/organizations"]'),
        `location.pathname==="/organizations"&&!!document.querySelector('[data-main-surface] a[href="/organizations/101"]')`,
        null,
    );
    // The organizations ledger gives the description its own column; the title cell is the name alone, with no line under it.
    // Each organization says whether it is working (sessions or jobs running) and when it last had activity; rows keep the
    // catalog order and only the cells change.
    const organizationsLedger =
        await evaluate(`(()=>{const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            return {heads:[...main.querySelectorAll('[data-table] thead th')].map((h)=>h.textContent.trim()),
                status:[...main.querySelectorAll('[data-table] tbody [data-organization-status]')].map((c)=>c.getAttribute('data-organization-status')+" "+c.textContent.trim()),
                facts:main.querySelectorAll('[data-table] tbody [data-title-cell] [data-title]+*').length,
                centred:[...main.querySelectorAll('[data-table] tbody [data-title-cell]')].map((c)=>{
                    const mid=(e)=>{const r=e.getBoundingClientRect();return (r.top+r.bottom)/2};
                    return Math.round(Math.abs(mid(c.firstElementChild)-mid(c.querySelector('[data-title]'))));
                })}})()`);
    expect(
        JSON.stringify(organizationsLedger.heads) ===
            JSON.stringify(["Organization", "Description", "Status", "Posture", "Last activity", "Actions"]) &&
            JSON.stringify(organizationsLedger.status) === JSON.stringify(["working Working"]) &&
            organizationsLedger.facts === 0,
        `/organizations: the description is its own column, the name has no line under it and the status says it is working (${JSON.stringify(organizationsLedger)})`,
    );
    // A title with no facts line centres on its lead
    expect(
        organizationsLedger.centred.length > 0 && organizationsLedger.centred.every((d) => d <= 1),
        `/organizations: each name centres on its mark (${JSON.stringify(organizationsLedger.centred)})`,
    );
    await relation(
        "entering an organization's sub-frame",
        click('[data-main-surface] a[href="/organizations/101"]'),
        `location.pathname==="${WS}"&&!!document.querySelector('[data-workspace-back]')`,
        "drill-in",
    );
    await relation(
        "the organization sub-frame's back pill",
        click("[data-workspace-back]"),
        `location.pathname==="/organizations"`,
        "drill-out",
    );
    await relation(
        "opening settings",
        () => mod(",", "Comma", 188),
        `location.pathname.startsWith("/settings/")`,
        "layer-open",
    );
    await relation(
        "closing settings",
        click('[data-left-sidebar] button[aria-label="Back"]'),
        `location.pathname==="/organizations"`,
        "layer-close",
    );
    await open("/findings");
    await wait(`!!document.querySelector('[data-main-surface] a[href="/findings/501"]')`, "the findings list");
    await relation(
        "opening a finding from the findings list",
        click('[data-main-surface] a[href="/findings/501"]'),
        `location.pathname==="/findings/501"&&!!document.querySelector('[data-detail-facts]')`,
        "drill-in",
    );
    await relation(
        "the finding page's back button",
        click("[data-main-surface] header button:has(.lucide-arrow-left)"),
        `location.pathname==="/findings"`,
        "drill-out",
    );
    // A sidebar click the moment opening a finding starts its page transition (the console has committed, the browser has
    // yet to run the update) goes on to that sidebar page in the same document
    await evaluate(`(window.__sameDocument=true,window.__onTransition=()=>{
        [...document.querySelectorAll('[data-left-sidebar] a[href="/hosts"]')].find(e=>e.getClientRects().length>0).click();
    },0)`);
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] a[href="/findings/501"]')].find(e=>e.getClientRects().length>0).click()`,
    );
    await wait(
        `location.pathname==="/hosts"&&window.__sameDocument===true`,
        "a sidebar click during the finding's page transition goes on to /hosts in the same document",
    );
    assert.deepEqual(misses, [], "page hierarchy: frames");
}
