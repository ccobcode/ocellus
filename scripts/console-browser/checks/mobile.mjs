// - on a phone (390px) no page is wider than the screen and the breadcrumb keeps its last two levels;
// - its rows of links show the page they are on, however far along, and its search takes the full width;
// - the navigation lists every page of the console once, in blocks, each under a small title but the first;
// - it opens there as one layer over the whole viewport (not a half-width panel with a scrim); its
//   close button and Esc both fold it, Esc closes a menu opened inside it first, and Esc on a settings page folds the
//   navigation and stays on the page;
// - a ledger's switches (its tabs) are always in view, each a full row; only its dropdown filters fold behind one Filters
//   button (out of view by default) and, unfolded, take a full row each; a ledger without a dropdown filter has no Filters
//   button, and no page has more than one;
// - a ledger's selection (its start button, then the actions of the chosen records) is neither: it stays in view while the
//   dropdown filters are folded;
// - the session offers its terminal and its side pane, and the pane its files, source control and browsers.
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { BLOCKS } from "../navigation.mjs";

export default async function ({ evaluate, wait, open, resize, press, WS }) {
    const shown = `(e)=>e.getClientRects().length>0`;
    const drawer = `document.querySelector('[data-sidebar-drawer][data-open]')`;
    const click = (selector) =>
        evaluate(`[...document.querySelectorAll(${JSON.stringify(selector)})].find(${shown}).click()`);
    const openNav = async (what) => {
        await click('button[aria-label="Open navigation"]');
        await wait(`!!${drawer}`, `the navigation of ${what}`);
        await sleep(400);
    };
    const folded = (what) => wait(`!${drawer}`, `the navigation folds (${what})`);

    await resize(390, 844, true);

    // Every page fits the phone's width, and the breadcrumb keeps the last two levels with one slash between them
    const spilling = [];
    for (const route of [
        "/overview",
        "/organizations",
        "/findings",
        "/networks",
        "/hosts",
        "/assets",
        "/paths",
        "/resources",
        "/surveys",
        "/probes",
        "/exclusions",
        "/fingerprints",
        "/probe-rules",
        "/expkit",
        "/fingerprints/intakes",
        "/expkit/intakes",
        "/nodes",
        "/bridges",
        "/browser-sessions",
        "/docker",
        "/usage",
        "/settings/appearance",
        "/settings/providers",
        WS,
        `${WS}/recon`,
        `${WS}/settings`,
        `${WS}/findings/501`,
        `${WS}/hosts/203.0.113.10`,
        `${WS}/resources/701`,
        `${WS}/browser-sessions/41`,
        `${WS}/sessions/1011`,
        `${WS}/sessions/1011?side=${WS}/findings/501`,
    ]) {
        await open(route);
        const got =
            await evaluate(`(()=>{const d=document.scrollingElement;const li=[...document.querySelectorAll('[data-breadcrumb] li')].filter(${shown});
                return {over:d.scrollWidth-d.clientWidth,levels:li.length,slashes:[...document.querySelectorAll('[data-breadcrumb] li > span[aria-hidden]')].filter(${shown}).map((e)=>li.indexOf(e.parentElement))}})()`);
        if (got.over > 0 || got.levels > 2 || JSON.stringify(got.slashes) !== JSON.stringify(got.levels > 1 ? [1] : []))
            spilling.push(`${route} ${JSON.stringify(got)}`);
    }
    assert.deepEqual(spilling, [], "every page fits a phone, its breadcrumb the last two levels");

    // The settings' row of tabs scrolls to the page it is on; the search is as wide as the page's text
    await open("/settings/bug-reports");
    await wait(
        `(()=>{const r=document.querySelector('[data-frame-tabs] a[aria-current="page"]')?.getBoundingClientRect();return !!r&&r.left>=0&&r.right<=innerWidth})()`,
        "/settings/bug-reports: the current tab is in view",
    );
    await open("/expkit/intakes");
    const search = await evaluate(
        `(()=>{const r=document.querySelector('[data-main-surface] [data-page-header] form').getBoundingClientRect();return [r.left,innerWidth-r.right]})()`,
    );
    assert.deepEqual(search, [20, 20], "a phone's search spans the page");

    // The navigation covers the viewport exactly, and its close button and Esc fold it
    await open("/overview");
    await openNav("the overview");
    const covered = await evaluate(
        `(()=>{const r=${drawer}.getBoundingClientRect();return {left:r.left,top:r.top,width:r.width,height:r.height,view:[innerWidth,innerHeight]}})()`,
    );
    assert.deepEqual(
        [covered.left, covered.top, covered.width, covered.height],
        [0, 0, ...covered.view],
        `the navigation covers the whole viewport (${JSON.stringify(covered)})`,
    );
    assert.deepEqual(
        await evaluate(
            `[...${drawer}.querySelectorAll('[data-nav-block]')].map((b)=>[b.querySelector('[data-nav-label]')?.textContent??null,...[...b.querySelectorAll('a')].map((a)=>a.getAttribute('href').slice(1))])`,
        ),
        [
            [null, "overview", "sessions", "findings", "organizations"],
            ["Assets", ...BLOCKS.assets],
            ["Jobs", ...BLOCKS.jobs],
            ["Rules", ...BLOCKS.rules],
            ["Infrastructure", ...BLOCKS.infrastructure],
            ["Manage", ...BLOCKS.system],
        ],
        "the navigation lists every page of the console once, in blocks",
    );
    await click('[data-sidebar-drawer][data-open] button[aria-label="Close navigation"]');
    await folded("its close button");
    await openNav("the overview");
    await press("Escape", "Escape", 27);
    await folded("Esc");

    // Taller than the screen, the navigation opens at the page it is on, an organization's too
    for (const route of ["/docker", `${WS}/settings`]) {
        await open(route);
        await openNav(route);
        await wait(
            `(()=>{const a=${drawer}.querySelector('a[aria-current="page"]');if(!a)return false;const r=a.getBoundingClientRect(),v=a.closest('nav').parentElement.getBoundingClientRect();return a.getAttribute('href')==="${route}"&&r.top>=v.top&&r.bottom<=v.bottom})()`,
            `the navigation opens with ${route} in view`,
        );
        await press("Escape", "Escape", 27);
        await folded(`Esc on ${route}`);
    }

    // A menu opened inside the navigation takes the first Esc, the navigation the second
    await openNav("the overview");
    await evaluate(
        `${drawer}.querySelector('[aria-haspopup=menu]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}))`,
    );
    await wait(`!![...document.querySelectorAll('[role=menu]')].find(${shown})`, "the user menu inside the navigation");
    await press("Escape", "Escape", 27);
    await wait(`![...document.querySelectorAll('[role=menu]')].some(${shown})`, "the user menu closes on Esc");
    assert.ok(await evaluate(`!!${drawer}`), "the first Esc closes the menu and leaves the navigation open");
    await press("Escape", "Escape", 27);
    await folded("the second Esc");

    // The user menu leads from an organization to the global settings, and the navigation folds behind it
    await open(`${WS}/hosts`);
    await openNav("an organization");
    await evaluate(
        `${drawer}.querySelector('[aria-haspopup=menu]').dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}))`,
    );
    const settings = `[...document.querySelectorAll('[role=menu] a[href="/settings"]')].find(${shown})`;
    await wait(`!!${settings}`, "the global settings in the user menu");
    await evaluate(`${settings}.click()`);
    await wait(`location.pathname.startsWith("/settings/")`, "the user menu opens the global settings");
    await folded("the way to the settings");

    // On a settings page Esc folds the open navigation and stays on the page
    await open("/settings/appearance");
    await openNav("settings");
    await press("Escape", "Escape", 27);
    await folded("Esc in settings");
    assert.equal(
        await evaluate(`location.pathname`),
        "/settings/appearance",
        "Esc with the navigation open folds it and stays on the settings page",
    );

    // Switches stay in view, a full row each; the Filters button is there for a page with dropdown filters, one per page
    const probe = `(()=>{
        const shown=${shown};
        const rows=[...document.querySelectorAll('[data-main-surface] [data-filter-row]')].filter(shown);
        const box=(e)=>{const r=e.getBoundingClientRect();return {left:r.left,width:r.width,top:r.top}};
        return {
            toggles:[...document.querySelectorAll('[data-filter-toggle]')].filter(shown).length,
            rows:rows.map((row)=>{
                const at=box(row);
                const items=[...row.querySelectorAll('[data-filter-row-items] fieldset,[data-filter-row-items] [role=combobox]')];
                const tabs=[...row.querySelectorAll('[data-filter-row-start] fieldset')];
                const toggle=row.querySelector('[data-filter-toggle]');
                const full=(e)=>{const r=box(e);return Math.abs(r.left-at.left)<=1&&Math.abs(r.width-at.width)<=1};
                return {
                    toggle:!!toggle&&shown(toggle),expanded:toggle?.getAttribute('aria-expanded')??null,
                    items:items.length,itemsShown:items.filter(shown).length,itemsFull:items.every(full),
                    tabs:tabs.length,tabsShown:tabs.filter(shown).length,tabsFull:tabs.every(full),
                    tops:[...tabs,...items].filter(shown).map((e)=>Math.round(box(e).top)),
                };
            }),
        };
    })()`;
    const ledgers = [
        "/resources",
        "/hosts",
        "/findings",
        "/paths",
        "/exclusions",
        "/docker",
        "/probes",
        "/usage?view=tools",
        "/organizations/101/usage?view=skills",
        "/expkit/intakes",
        "/settings/roles",
        "/settings/sessions",
        "/settings/memories",
        "/settings/bug-reports",
    ];
    const seen = {};
    for (const route of ledgers) {
        await open(route);
        await wait(
            `!![...document.querySelectorAll('[data-main-surface] [data-filter-row]')].find(${shown})`,
            `${route}'s filter row`,
        );
        const page = await evaluate(probe);
        seen[route] = page;
        assert.ok(page.toggles <= 1, `${route} has at most one Filters button (${page.toggles})`);
        for (const row of page.rows) {
            assert.ok(
                row.tabsShown === row.tabs && row.tabsFull,
                `${route}: the switches are always in view, a full row each (${JSON.stringify(row)})`,
            );
            assert.equal(
                row.toggle,
                row.items > 0,
                `${route}: the Filters button is there for dropdown filters only (${JSON.stringify(row)})`,
            );
            if (row.toggle)
                assert.ok(
                    row.expanded === "false" && row.itemsShown === 0,
                    `${route}: the dropdown filters start folded (${JSON.stringify(row)})`,
                );
        }
    }
    assert.ok(
        ledgers.some((route) => seen[route].toggles === 1) && ledgers.some((route) => seen[route].toggles === 0),
        "the sweep holds pages with and without a Filters button",
    );
    // The usage page has two switch rows and four dropdowns and still one button: the tools' own Show switches have no dropdown of theirs
    await open("/usage?view=tools");
    await wait(`${probe}.toggles===1`, "the usage page's one Filters button");
    await click("[data-main-surface] [data-filter-toggle]");
    await sleep(200);
    const unfolded = (await evaluate(probe)).rows.find((r) => r.toggle);
    assert.equal(unfolded.expanded, "true", "the Filters button unfolds the dropdown filters");
    assert.ok(
        unfolded.items >= 3 && unfolded.itemsShown === unfolded.items && unfolded.itemsFull,
        `every dropdown filter takes a full row once unfolded (${JSON.stringify(unfolded)})`,
    );
    assert.deepEqual(
        unfolded.tops,
        unfolded.tops.toSorted((a, b) => a - b),
        "the switches and filters stack in reading order",
    );
    assert.equal(new Set(unfolded.tops).size, unfolded.tops.length, "each switch and filter has a row of its own");
    await click("[data-main-surface] [data-filter-toggle]");
    await sleep(200);
    assert.equal(
        (await evaluate(probe)).rows.find((r) => r.toggle).itemsShown,
        0,
        "the Filters button folds the dropdown filters again",
    );
    const filterRow = `[...document.querySelectorAll('[data-main-surface] [data-filter-row]')].find(${shown})`;

    // The selection stays in view with the dropdown filters folded: its start button and the actions of the chosen records
    const inRow = () =>
        `[...${filterRow}.querySelectorAll('[data-ledger-slot=selection] button')].filter(${shown}).map((b)=>b.textContent.trim())`;
    await open("/settings/sessions");
    await wait(`!!${filterRow}`, "the archived sessions' filter row");
    await wait(`(${inRow()}).includes("Select")`, "the Select button");
    await click("[data-main-surface] [data-ledger-slot=selection] button");
    await wait(`(${inRow()}).includes("Done")`, "the selection's actions");
    const bar = await evaluate(
        `(()=>{const row=${filterRow};const s=row.querySelector('[data-ledger-slot=selection]');
            const row0=row.getBoundingClientRect(),parts=[...s.querySelectorAll('button,span')].filter(${shown}).map((e)=>e.getBoundingClientRect());
            return {toggle:!!row.querySelector('[data-filter-toggle]'),
                inside:parts.every((r)=>r.left>=row0.left-1&&r.right<=row0.right+1),
                shown:[...s.querySelectorAll('button')].filter(${shown}).map((b)=>b.textContent.trim()),
                text:s.textContent}})()`,
    );
    assert.equal(bar.toggle, false, "a ledger with switches only has no Filters button, its selection bar has the row");
    assert.ok(bar.inside, `the selection's actions sit inside the filter row's width (${JSON.stringify(bar)})`);
    assert.ok(
        /0 selected/.test(bar.text) && bar.shown.includes("Select all"),
        `the selection's count and actions show (${JSON.stringify(bar)})`,
    );
    await evaluate(
        `[...${filterRow}.querySelectorAll('[data-ledger-slot=selection] button')].find((b)=>b.textContent.trim()==="Done").click()`,
    );
    await wait(`(${inRow()}).includes("Select")`, "the Select button again after Done");
    await open("/resources");
    await wait(`!!${filterRow}`, "the resources ledger again");
    await wait(
        `!![...document.querySelectorAll('[data-main-surface] tbody [role=checkbox]')].find(${shown})`,
        "the resource rows",
    );
    await click("[data-main-surface] tbody [role=checkbox]:not([aria-disabled=true]):not([disabled])");
    await wait(`(${inRow()}).some((t)=>t.startsWith("Probe ("))`, "the batch probe beside the folded filters");
    assert.equal(
        await evaluate(`${filterRow}.querySelector('[data-filter-toggle]').getAttribute('aria-expanded')`),
        "false",
        "the dropdown filters stay folded while resources are chosen",
    );
    assert.equal((await evaluate(probe)).rows[0].itemsShown, 0, "no dropdown filter shows while the batch probe does");

    // The session: its header offers the terminal and the side pane, and on a phone too the pane has its views
    const toggles = (at) =>
        `[...document.querySelectorAll('${at} button[aria-pressed][aria-label]')].filter(${shown}).map((b)=>b.getAttribute('aria-label'))`;
    await resize(390, 844, true);
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);
    await open(`${WS}/sessions/1011`);
    await wait(`(${toggles("[data-session-header]")}).length===2`, "the session header's toggles");
    assert.deepEqual(
        (await evaluate(toggles("[data-session-header]"))).map((l) => /terminal|side pane/i.exec(l)?.[0].toLowerCase()),
        ["terminal", "side pane"],
        "the session header offers the terminal and the side pane",
    );
    await evaluate(`document.querySelector('[data-session-header] button[aria-label="Show the side pane"]').click()`);
    await wait(
        `[...document.querySelectorAll('[data-side-view=files] span')].filter(${shown}).some((e)=>e.textContent.trim()==="package.json")`,
        "with nothing open yet the pane shows the files",
    );
    const views = await evaluate(toggles("[data-side-pane]"));
    assert.deepEqual(
        ["files", "source control", "browsers"].filter((v) => !views.some((l) => l.toLowerCase().includes(v))),
        [],
        `the pane offers files, source control and browsers (${views})`,
    );
    assert.deepEqual(
        await evaluate(
            `(()=>{const r=document.querySelector('[data-side-pane]').getBoundingClientRect();return [r.left,r.right]})()`,
        ),
        [0, 390],
        "and covers the session",
    );
    await resize(1440, 900);
}
