// - outside an organization the site's frame is one and the same on every page: the sidebar is a narrow column of icons
//   over short names, the first four pages an item each and every other block of pages one item, the item the page
//   belongs to lit and in view; an organization chosen at its top narrows it to that one (org-frame.mjs);
// - the top bar says whose pages these are and where one is: on a page of a block the block's pages as tabs, on a record
//   the path to it instead, and nothing on a page of its own; Settings and a rule catalog with its intakes have a row of
//   tabs of their own under it; the tab title names the page, its organization and the site;
// - a block's item leads back to the page of it one was last on;
// - a page has one address: a record belongs under its organization, an address outside moves there without a step to go
//   back through; Back returns to the list as it was left, its filter and its place; a link can open in a new tab;
// - input that arrives while a page is opening goes on to where it leads; an address with no page says so; opening a dialog
//   on a scrolled page moves nothing;
// - the organizations ledger says per organization whether it is working (sessions or jobs running) and its last
//   activity, the working ones first;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { findings } from "../fixtures/ocellus.mjs";
import { BLOCKS, navigation } from "../navigation.mjs";

export default async function ({ evaluate, wait, open, press, resize, WS }) {
    // Misses are collected and reported together
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { go, click, page } = navigation({ evaluate, wait });
    const frame = `(()=>{
            const shown=(e)=>e.getClientRects().length>0;
            const side=[...document.querySelectorAll('[data-left-sidebar]')].find(shown),bar=document.querySelector('[data-topbar]');
            const items=[...side.querySelectorAll('nav [data-nav-block]:not([data-nav-block="pending"]) a')];
            const nav=side.querySelector('nav'),view=nav.getBoundingClientRect();
            const lit=(a)=>a.getAttribute('aria-current')==='page';
            return {
                items:items.map((a)=>[a.querySelector('.truncate').textContent.trim(),a.getAttribute('href'),Math.round(a.getBoundingClientRect().top)]),
                hidden:items.filter(lit).filter((a)=>{const r=a.getBoundingClientRect();return r.top<view.top||r.bottom>view.bottom}).length,
                on:items.filter(lit).map((a)=>a.getAttribute('href')),
                box:[side,bar].map((e)=>{const r=e.getBoundingClientRect();return [r.left,r.top,r.width]}),
                crumbs:[...bar.querySelectorAll('[data-breadcrumb] li')].filter(shown).map((li)=>li.querySelector('a,button,[aria-current]')).map((e)=>[e.textContent.trim(),e.getAttribute('href')]),
                pages:[...bar.querySelectorAll('[data-page-tabs] a')].filter(shown).map((a)=>[a.getAttribute('href'),lit(a)]),
                tabs:[...bar.querySelectorAll('[data-frame-tabs] a')].map((a)=>[[...a.childNodes].find((n)=>n.nodeType===3).data,lit(a)]),
                title:document.title,
            };
        })()`;
    // The sidebar's items and where each leads when no page of its block has been opened yet
    const ITEMS = [
        ["Overview", "/overview"],
        ["Sessions", "/sessions"],
        ["Findings", "/findings"],
        ["Orgs", "/organizations"],
        ["Assets", "/networks"],
        ["Jobs", "/surveys"],
        ["Rules", "/fingerprints"],
        ["Infra", "/nodes"],
        ["Manage", "/usage"],
    ];
    const NAME = "Workspace A";
    const finding = findings[0].title.trim();
    // [address, what the page shows once it is there, the page the sidebar and the tabs light, the path to a record, the
    // lit tab of the row under the top bar, title]
    const pages = [
        ["/overview", "", "/overview", null, null, "Overview · Ocellus"],
        ["/organizations", "table", "/organizations", null, null, "Organizations · Ocellus"],
        [WS, "[data-organization-profile]", WS, null, null, `${NAME} · Ocellus`],
        [`${WS}/findings`, "table", `${WS}/findings`, null, null, `Findings · ${NAME} · Ocellus`],
        [
            `${WS}/findings/501`,
            "[data-detail-facts]",
            `${WS}/findings`,
            [
                ["Findings", `${WS}/findings`],
                [finding, null],
            ],
            null,
            `${finding} · ${NAME} · Ocellus`,
        ],
        [
            `${WS}/sessions/1011`,
            "[data-feed-scroll]",
            `${WS}/sessions`,
            [
                ["Sessions", `${WS}/sessions`],
                ["Console checks", null],
            ],
            null,
            `Console checks · ${NAME} · Ocellus`,
        ],
        ["/hosts", "table", "/hosts", null, null, "Hosts · Ocellus"],
        [
            "/graph",
            "canvas",
            "/hosts",
            [
                ["Hosts", "/hosts"],
                ["Asset Graph", null],
            ],
            null,
            "Asset Graph · Ocellus",
        ],
        ["/probe-rules", "table", "/probe-rules", null, null, "Probe Rules · Ocellus"],
        ["/fingerprints/intakes", "table", "/fingerprints", null, "Intakes", "Fingerprint Intake · Ocellus"],
        ["/expkit", "table", "/expkit", null, "Rules", "ExpKit · Ocellus"],
        ["/expkit/intakes", "table", "/expkit", null, "Intakes", "Expkit Intake · Ocellus"],
        ["/docker", "[data-page-header] h1", "/docker", null, null, "Docker · Ocellus"],
        ["/settings/appearance", "[data-page-header] h1", "/settings", null, "Appearance", "Appearance · Ocellus"],
        ["/no-such-page", "[data-page-missing]", null, null, null, "Page not found · Ocellus"],
    ];
    let first = null;
    for (const [route, shows, lit, crumbs, tab, title] of pages) {
        await open(route);
        await wait(
            `document.title===${JSON.stringify(title)}&&!!document.querySelector('[data-left-sidebar] nav a')&&${shows ? `!!document.querySelector(${JSON.stringify(`[data-main-surface] ${shows}`)})` : "true"}`,
            `${route} titled ${title}`,
        );
        const got = await evaluate(frame);
        first ??= got;
        const own = lit?.startsWith(WS) ? WS : "";
        const block = Object.values(BLOCKS)
            .find((pages) => lit && pages.includes(lit.split("/").at(-1)))
            ?.filter((page) => !own || !["nodes", "docker"].includes(page))
            .map((page) => `${own}/${page}`);
        expect(
            JSON.stringify([got.box, got.items.map(([, , top]) => top)]) ===
                JSON.stringify([first.box, first.items.map(([, , top]) => top)]) &&
                (route.startsWith(WS) ||
                    JSON.stringify(got.items.map(([label, href]) => [label, href])) ===
                        JSON.stringify(ITEMS.map(([label, href]) => [label, block?.includes(href) ? lit : href]))),
            `${route}: the sidebar's items and the top bar keep their place (${JSON.stringify([got.items, got.box])})`,
        );
        expect(
            JSON.stringify(got.on) === JSON.stringify(lit ? [lit] : []) && got.hidden === 0,
            `${route}: the sidebar lights ${lit ?? "nothing"}, in view (got ${JSON.stringify([got.on, got.hidden])})`,
        );
        expect(
            JSON.stringify(got.crumbs) === JSON.stringify(crumbs ?? []),
            `${route}: the path to a record, nothing on a page (got ${JSON.stringify(got.crumbs)})`,
        );
        const pagesShown = crumbs || !block ? [] : block.map((href) => [href, href === lit]);
        expect(
            JSON.stringify(got.pages) === JSON.stringify(pagesShown),
            `${route}: the pages of its block as tabs, but not on a record (got ${JSON.stringify(got.pages)})`,
        );
        expect(
            JSON.stringify(got.tabs.filter(([, on]) => on).map(([label]) => label)) ===
                JSON.stringify(tab ? [tab] : []) && got.tabs.length > 0 === (tab !== null),
            `${route}: the row of tabs lights ${tab ?? "nothing"} (got ${JSON.stringify(got.tabs)})`,
        );
    }
    expect(
        await evaluate(`document.querySelector('[data-main-surface]').textContent.includes("Page not found")`),
        "an address with no page says the page was not found",
    );
    await open("/overview");
    await go(
        "a sidebar item",
        click('[data-left-sidebar] a[href="/organizations"]'),
        `location.pathname==="/organizations"&&!!document.querySelector('[data-main-surface] a[href="/organizations/101"]')`,
    );
    // A block's item goes back to the page of the block one was last on
    await go("the hosts", page("/hosts"), `location.pathname==="/hosts"`);
    await go("the jobs", click('[data-nav-block="jobs"] a'), `location.pathname==="/surveys"`);
    await go(
        "the assets' item, back on the hosts",
        click('[data-nav-block="assets"] a'),
        `location.pathname==="/hosts"`,
    );
    await go(
        "the organizations again",
        click('[data-left-sidebar] a[href="/organizations"]'),
        `location.pathname==="/organizations"&&!!document.querySelector('[data-main-surface] a[href="/organizations/101"]')`,
    );
    // The organizations ledger gives the description its own column; the title cell is the name alone, with no line under it.
    // Each organization says whether it is working (sessions or jobs running) and when it last had activity; rows keep the
    // catalog order and only the cells change.
    await wait(
        `!!document.querySelector('[data-main-surface] [data-organization-status="working"]')`,
        "the organization at work",
    );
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
    // Posture is a bar cut by severity over a legend of the levels present: one segment per level, as wide as its count
    await wait(
        `!!document.querySelector('[data-main-surface] [data-severity-bar] i')`,
        "the posture bar of the organization",
    );
    const posture =
        await evaluate(`(()=>{const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const bar=main.querySelector('[data-severity-bar]');
            return {widths:[...bar.children].map((e)=>e.getBoundingClientRect().width),
                counts:[...main.querySelectorAll('[data-severity-legend] > span')].map((e)=>Number(e.lastChild.textContent)),
                inside:bar.getBoundingClientRect().right<=bar.closest('td').getBoundingClientRect().right}})()`);
    const perFinding = posture.widths.map((w, i) => w / posture.counts[i]);
    expect(
        posture.widths.length > 0 &&
            posture.widths.length === posture.counts.length &&
            Math.max(...perFinding) - Math.min(...perFinding) <= 1 &&
            posture.inside,
        `/organizations: the posture bar has one segment per severity, as wide as its count (${JSON.stringify(posture)})`,
    );
    // A title with no facts line centres on its lead
    expect(
        organizationsLedger.centred.length > 0 && organizationsLedger.centred.every((d) => d <= 1),
        `/organizations: each name centres on its mark (${JSON.stringify(organizationsLedger.centred)})`,
    );
    await go(
        "an organization from the ledger",
        click('[data-main-surface] a[href="/organizations/101"]'),
        `location.pathname==="${WS}"&&!!document.querySelector('[data-left-sidebar] [data-scope="101"]')`,
    );
    await go(
        "the organization's findings",
        click(`[data-left-sidebar] a[href="${WS}/findings"]`),
        `location.pathname==="${WS}/findings"&&!!document.querySelector('[data-organization-tab="findings"] a[href="${WS}/findings/501"]')`,
    );
    await go(
        "a finding from the list",
        click(`[data-main-surface] a[href="${WS}/findings/501"]`),
        `location.pathname==="${WS}/findings/501"&&!!document.querySelector('[data-detail-facts]')`,
    );
    await go(
        "the finding's list in the breadcrumb",
        click(`[data-breadcrumb] a[href="${WS}/findings"]`),
        `location.pathname==="${WS}/findings"&&!!document.querySelector('[data-organization-tab="findings"] a[href="${WS}/findings/501"]')`,
    );

    // Back returns to the list as it was left: the filter in the address, the rows it kept and the place in the page
    await resize(1440, 420);
    await open("/findings?q=a");
    const row = `[...document.querySelectorAll('[data-main-surface] tbody a[href*="/findings/50"]')].at(-1)`;
    await wait(`!!${row}`, "the findings under a filter");
    const rows = `document.querySelectorAll('[data-main-surface] tbody tr').length`;
    const kept = await evaluate(rows);
    await evaluate(`${row}.scrollIntoView({block:"center"})`);
    await sleep(200);
    const place = `Math.round(document.querySelector('[data-main-surface] [data-table-frame]')?.scrollTop??-1)`;
    const at = await evaluate(place);
    expect(at > 0, `the list scrolls in its own box (${at})`);
    await evaluate(`${row}.click()`);
    await wait(
        `/^\\/organizations\\/101\\/findings\\/50\\d$/.test(location.pathname)&&!!document.querySelector('[data-detail-facts]')`,
        "a finding below the fold",
    );
    expect((await evaluate(`window.scrollY`)) === 0, "a page opens at its top");
    await evaluate(`history.back()`);
    await wait(`location.pathname==="/findings"&&${rows}===${kept}`, "Back returns to the filtered list");
    await wait(`Math.abs(${place}-${at})<=2`, `Back returns to the place in the list (${at}px)`);
    expect(
        (await evaluate(
            `location.search+" "+document.querySelector('[data-main-surface] [data-page-header] input').value`,
        )) === "?q=a a",
        "Back restores the list's filter",
    );

    // Opening a dialog on a scrolled page: the page behind keeps its place, its width and its frame. A list scrolls in its
    // own box, the settings with the window
    const still = `JSON.stringify([window.scrollY,document.documentElement.clientWidth,...['[data-left-sidebar]','[data-topbar]','[data-main-surface] table, [data-main-surface] [data-band]'].map((s)=>{const r=document.querySelector(s).getBoundingClientRect();return [r.left,r.top,r.width]})])`;
    const dialog = `!!document.querySelector('[role="alertdialog"],[role="dialog"]')`;
    const seen = [];
    await open("/organizations/101/findings");
    await wait(`${rows}>3`, "the findings list");
    await evaluate(`document.querySelector('[data-main-surface] [data-table-frame]').scrollTop=60`);
    expect((await evaluate(place)) === 60, "the list under the menu is scrolled");
    seen.push(await evaluate(still));
    await evaluate(
        `document.querySelector('[data-main-surface] tbody [data-row-actions] button[aria-label="More"]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}))`,
    );
    await wait(`!!document.querySelector('[role=menu]')`, "a row's menu");
    seen.push(await evaluate(still));
    await evaluate(
        `[...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Delete").click()`,
    );
    await wait(dialog, "a dialog on the scrolled list");
    await sleep(300);
    seen.push(await evaluate(still));
    await press("Escape", "Escape", 27);
    await wait(`!(${dialog})`, "the dialog closes");
    seen.push(await evaluate(still));
    expect(
        seen.every((s) => s === seen[0]),
        `a menu and a dialog on a scrolled list move nothing (${JSON.stringify(seen)})`,
    );
    await open("/organizations/101/settings");
    const remove = `[...document.querySelectorAll('[data-main-surface] [data-band] button')].find((e)=>e.textContent.trim()==="Delete"&&e.dataset.variant==="destructive")`;
    await wait(`!!${remove}`, "the organization's settings");
    await evaluate(`window.scrollTo(0,60)`);
    const settings = [await evaluate(still)];
    expect((await evaluate(`window.scrollY`)) === 60, "the settings scroll with the page");
    await evaluate(`${remove}.click()`);
    await wait(dialog, "a dialog on the scrolled page");
    await sleep(300);
    settings.push(await evaluate(still));
    await press("Escape", "Escape", 27);
    await wait(`!(${dialog})`, "the page's dialog closes");
    settings.push(await evaluate(still));
    expect(
        settings.every((s) => s === settings[0]),
        `a dialog on a scrolled page moves nothing (${JSON.stringify(settings)})`,
    );
    await resize(1440, 900);

    // A record's old address, and one outside its organization, moves to its own, and Back does not come round to it
    await open("/overview");
    await evaluate(
        `(history.pushState(null,"","/findings/501"),window.dispatchEvent(new PopStateEvent("popstate")),0)`,
    );
    await wait(
        `location.pathname==="${WS}/findings/501"&&!!document.querySelector('[data-detail-facts]')`,
        "a finding's address outside its organization moves under it",
    );
    await evaluate(`history.back()`);
    await wait(`location.pathname==="/overview"`, "Back from a moved address goes to the page before");

    // A link is the browser's to open: with ⌘ or Ctrl held, or the middle button, the page stays
    const left = await evaluate(`(()=>{
            const link=[...document.querySelectorAll('[data-left-sidebar] a[href="/findings"]')].find((e)=>e.getClientRects().length>0);
            const out=[];
            const stop=(e)=>{out.push(e.defaultPrevented);e.preventDefault()};
            window.addEventListener("click",stop);
            for(const held of [{metaKey:true},{ctrlKey:true},{shiftKey:true}])
                link.dispatchEvent(new MouseEvent("click",{bubbles:true,cancelable:true,button:0,...held}));
            window.removeEventListener("click",stop);
            return [out,location.pathname];
        })()`);
    expect(
        JSON.stringify(left) === JSON.stringify([[false, false, false], "/overview"]),
        `a link clicked with ⌘, Ctrl or Shift is left to the browser (${JSON.stringify(left)})`,
    );

    // A click elsewhere the moment a finding opens goes on to that page in the same document
    await open("/findings");
    await wait(`!!document.querySelector('[data-main-surface] a[href="${WS}/findings/501"]')`, "the findings list");
    await go(
        "a sidebar click while a finding opens",
        () =>
            evaluate(`(()=>{const visible=(s)=>[...document.querySelectorAll(s)].find((e)=>e.getClientRects().length>0);
                visible('[data-main-surface] a[href="${WS}/findings/501"]').click();
                visible('[data-left-sidebar] a[href="/organizations"]').click();
            })()`),
        `location.pathname==="/organizations"&&!!document.querySelector('[data-main-surface] table')`,
    );
    assert.deepEqual(misses, [], "page hierarchy: frames");
}
