// - a root ledger offers the row actions an organization's tab offers: a host's More menu on /hosts removes it from each
//   organization that holds it, asking first;
import assert from "node:assert/strict";
import { alignment, rows } from "../alignment.mjs";

export default async function ({ evaluate, wait, open }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { column, show } = alignment({ evaluate, wait }, expect);
    // The root ledger offers what an organization's hosts tab offers: a row's More menu removes the host from each
    // organization that holds it, and a host in none has no menu
    const hostActions = await evaluate(`(async()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const out={};
            for(const row of main.querySelectorAll('[data-table] tbody tr')){
                const host=row.querySelector('td a').textContent.trim();
                const more=row.querySelector('[data-row-actions] button[aria-label="More"]');
                if(!more){out[host]=[];continue}
                more.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                out[host]=[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim());
                document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            }
            return out;
        })()`);
    expect(
        JSON.stringify(hostActions) ===
            JSON.stringify({
                "www.example.test": ["Remove from Workspace A"],
                "203.0.113.10": ["Remove from Workspace A"],
                "198.51.100.7": [],
            }),
        `/hosts: each row's More menu removes the host from the organizations that hold it (${JSON.stringify(hostActions)})`,
    );
    const removeAsks = await evaluate(`(async()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            main.querySelector('[data-table] tbody tr [data-row-actions] button[aria-label="More"]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            document.querySelector('[role=menu] [role=menuitem]').click();
            for(let i=0;i<40&&!document.querySelector('[role=alertdialog],[role=dialog]');i++)await new Promise((r)=>setTimeout(r,25));
            const text=document.querySelector('[role=alertdialog],[role=dialog]')?.textContent??"";
            document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
            for(let i=0;i<40&&document.querySelector('[role=alertdialog],[role=dialog]');i++)await new Promise((r)=>setTimeout(r,25));
            return text;
        })()`);
    expect(
        removeAsks.includes("Workspace A"),
        `/hosts: removing from the ledger asks first, naming the organization (${removeAsks})`,
    );
    // Each ledger's actions column: the inline action is the row's next step in its state, the More menu holds the rest
    // with Delete last; an outside address opens in a new tab
    // Each call also measures the actions column: every inline action and the More button shows whole inside its cell, in
    // the longest label the ledger's language gives it (a column sized for More alone cuts "Sessions" off on the left)
    const rowActionsOf = async () => {
        const { page, rows, clipped } = await evaluate(`(async()=>{
                const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                const out=[];
                const clipped=[];
                for(const row of main.querySelectorAll('[data-table] tbody tr')){
                    const cell=row.querySelector('[data-row-actions]');
                    if(!cell)continue;
                    const box=cell.closest('td').getBoundingClientRect();
                    for(const c of cell.querySelectorAll('a,button')){
                        const r=c.getBoundingClientRect();
                        if(r.left<box.left-0.5||r.right>box.right+0.5||c.scrollWidth>c.clientWidth+1)
                            clipped.push(c.getAttribute("aria-label")||c.textContent.trim());
                    }
                    const inline=[...cell.querySelectorAll('a,button:not([aria-label="More"])')].map((b)=>({
                        text:b.textContent.trim(),href:b.getAttribute("href")??"",blank:b.getAttribute("target")==="_blank"}));
                    const more=cell.querySelector('button[aria-label="More"]');
                    let menu=[];
                    if(more){
                        more.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                        for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                        menu=[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim());
                        document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                        for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
                    }
                    out.push({inline,menu});
                }
                return {page:location.pathname,rows:out,clipped};
            })()`);
        expect(
            clipped.length === 0,
            `${page}: each row action shows whole inside the actions column (cut off: ${JSON.stringify(clipped)})`,
        );
        return rows;
    };
    // The sidebar's badges only flag what needs someone, what is running and what is broken, never a stock total:
    // with nothing pending or running, only Infrastructure carries one (Docker's engine is down)
    const navBadges = await evaluate(`[...document.querySelectorAll('[data-left-sidebar] [data-nav-badge]')]
            .filter((b)=>b.getClientRects().length>0)
            .map((b)=>({href:b.closest('a').getAttribute('href'),tone:b.dataset.navBadge,value:b.querySelector('[aria-hidden]').textContent,hint:b.title}))`);
    expect(
        JSON.stringify(navBadges) ===
            JSON.stringify([{ href: "/nodes", tone: "danger", value: "!", hint: "Docker Engine unavailable" }]),
        `sidebar: only what needs attention, runs or is broken carries a badge (${JSON.stringify(navBadges)})`,
    );
    const hostRowActions = await rowActionsOf();
    expect(
        hostRowActions.length === 3 && hostRowActions.every((r) => r.inline.map((a) => a.text).join() === "Survey"),
        `/hosts: a host not being surveyed offers Survey inline (${JSON.stringify(hostRowActions)})`,
    );
    await open("/organizations");
    await show("Workspace A", "the organizations");
    const orgRowActions = await rowActionsOf();
    expect(
        JSON.stringify(orgRowActions) ===
            JSON.stringify([
                {
                    inline: [{ text: "Sessions", href: "/organizations/101/sessions", blank: false }],
                    menu: ["Edit", "Delete"],
                },
            ]),
        `/organizations: a row opens its organization's sessions inline and edits or deletes it from the More menu (${JSON.stringify(orgRowActions)})`,
    );
    await open("/findings");
    await show("Finding 2", "the findings");
    const findingRowActions = await rowActionsOf();
    expect(
        findingRowActions.length > 0 &&
            findingRowActions.every((r) => r.inline.length === 0 && r.menu.join() === "Edit,Delete"),
        `/findings: a row that is not a draft has no inline action, Edit and Delete are in its More menu (${JSON.stringify(findingRowActions)})`,
    );
    await open("/assets");
    await show("Under maintenance", "the assets");
    const assetRowActions = await rowActionsOf();
    const visits = assetRowActions.flatMap((r) =>
        r.inline.filter((a) => a.text === "Visit" && a.blank).map((a) => a.href),
    );
    expect(
        assetRowActions.every((r) => r.menu.join() === "Delete") &&
            JSON.stringify(visits.sort()) ===
                JSON.stringify([
                    "http://legacy.example.test/",
                    "https://203.0.113.10:8443/",
                    "https://www.example.test/",
                ]),
        `/assets: a web asset is visited in a new tab, others offer only Delete (${JSON.stringify(assetRowActions)})`,
    );
    await open("/expkit");
    await show("sample-builtin-check", "the Expkit rules");
    const ruleRowActions = await rowActionsOf();
    expect(
        ruleRowActions.length > 0 &&
            ruleRowActions.every((r) => r.menu.join() === (r.inline[0]?.href.includes("SampleApp") ? "" : "Delete")) &&
            ruleRowActions.every(
                (r) =>
                    r.inline.length === 1 &&
                    r.inline[0].text === "Match assets" &&
                    r.inline[0].href.startsWith("/assets?q="),
            ),
        `/expkit: a rule with a fingerprint matches its assets inline, an installed rule is deleted from its More menu and the built-in one has none (${JSON.stringify(ruleRowActions)})`,
    );
    await open("/surveys");
    await show("shop.example.test", "the surveys");
    const surveyRowActions = await rowActionsOf();
    expect(
        JSON.stringify(surveyRowActions) ===
            JSON.stringify([
                {
                    inline: [{ text: "Open Host", href: "/organizations/101/hosts/shop.example.test", blank: false }],
                    menu: [],
                },
            ]),
        `/surveys: a survey opens its host inline (${JSON.stringify(surveyRowActions)})`,
    );
    await open("/probes");
    await show("Shop deploy key", "the probes");
    const probeRowActions = await rowActionsOf();
    expect(
        JSON.stringify(probeRowActions) === JSON.stringify([{ inline: [], menu: ["Probe Again", "Open Resource"] }]),
        `/probes: a finished probe is run again or opens its resource from the More menu (${JSON.stringify(probeRowActions)})`,
    );
    // The probes page is the jobs ledger only; the probe rules are their own ledger, a page of the sidebar's Jobs
    const probeTabs = await evaluate(
        `[...document.querySelectorAll('[data-main-surface] [data-filter-row] fieldset button')].filter((b)=>b.getClientRects().length>0).map((b)=>b.textContent.trim())`,
    );
    expect(
        !probeTabs.includes("Rules") && probeTabs.includes("Succeeded"),
        `/probes: the filter row switches the jobs' stage, not to the rules (${JSON.stringify(probeTabs)})`,
    );
    await open("/probe-rules");
    await show("User tables", "the probe rules");
    const probeRuleRowActions = await rowActionsOf();
    // The sidebar highlights Rules (its first page is the fingerprints), the page header's links the probe rules
    const probeRulesNav = await evaluate(
        `[...document.querySelectorAll('[data-left-sidebar] a[aria-current="page"], [data-main-surface] [data-section-tabs] a[aria-current="page"]')].filter((e)=>e.getClientRects().length>0).map((e)=>e.getAttribute('href'))`,
    );
    expect(
        JSON.stringify(probeRuleRowActions) ===
            JSON.stringify([{ inline: [{ text: "Edit", href: "", blank: false }], menu: ["Disable", "Delete"] }]) &&
            JSON.stringify(probeRulesNav) === JSON.stringify(["/fingerprints", "/probe-rules"]),
        `/probe-rules: the rules ledger, each rule edited inline and disabled or deleted from its More menu (${JSON.stringify(probeRuleRowActions)}, ${JSON.stringify(probeRulesNav)})`,
    );
    await open("/nodes");
    await show("retired-runner", "the nodes");
    const nodeRowActions = await rowActionsOf();
    expect(
        JSON.stringify(nodeRowActions) === JSON.stringify([{ inline: [], menu: ["View in Graph", "Delete"] }]),
        `/nodes: a revoked node is deleted from its More menu (${JSON.stringify(nodeRowActions)})`,
    );
    // An asset's detail page deletes it from its header, like its ledger row
    await open("/assets/9103");
    await wait(
        `[...document.querySelectorAll('[data-main-surface] header button')].some((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Delete")`,
        "the asset detail header's Delete",
    );
    await open("/hosts");
    await show("mail.example.test", "the hosts");
    await column("/hosts", rows, ["edge.cdn.example.net", "origin.example.test", "mail.example.test"], "Related Host");
    assert.deepEqual(misses, [], "one value per column: row-actions");
}
