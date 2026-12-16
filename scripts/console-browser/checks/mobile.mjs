// - on a phone (390px) the navigation opens as one layer over the whole viewport (not a half-width panel with a scrim); its
//   close button and Esc both fold it, Esc closes a menu opened inside it first, and Esc in the settings layer folds the
//   navigation instead of leaving the layer;
// - a ledger's filters sit folded behind one Filters button by default (the filter controls are out of view) and, unfolded,
//   every control takes a full row of the filter row's width;
// - a ledger's selection (its start button, then the actions of the chosen records) is not a filter: it stays in view while the
//   filters are folded;
// - the workspace offers its right-hand views (files, source control, browsers) only where the right region can open (lg up),
//   so a phone shows no toggle that does nothing, and keeps the terminal's.
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";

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
    await click('[data-sidebar-drawer][data-open] button[aria-label="Close navigation"]');
    await folded("its close button");
    await openNav("the overview");
    await press("Escape", "Escape", 27);
    await folded("Esc");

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

    // In the settings layer Esc folds the open navigation, it does not return to the page the layer was opened from
    await open("/settings/appearance");
    await openNav("settings");
    await press("Escape", "Escape", 27);
    await folded("Esc in settings");
    assert.equal(
        await evaluate(`location.pathname`),
        "/settings/appearance",
        "Esc with the navigation open folds it and stays in the settings layer",
    );

    // Filters: folded behind one button, a full row each once unfolded
    const filterRow = `[...document.querySelectorAll('[data-main-surface] [data-filter-row]')].find(${shown})`;
    const filters = (row) => `[...${row}.querySelectorAll('fieldset,[role=combobox]')]`;
    const probe = (row) =>
        `(()=>{
            const row=${row};
            const rect=row.getBoundingClientRect();
            const controls=${filters("row")};
            const toggle=row.querySelector('[data-filter-toggle]');
            return {
                toggle:!!toggle&&(${shown})(toggle),expanded:toggle?.getAttribute('aria-expanded'),
                row:{left:rect.left,width:rect.width},
                controls:controls.map((c)=>{const r=c.getBoundingClientRect();return {label:c.getAttribute('aria-label')||c.querySelector('legend')?.textContent||c.tagName,shown:(${shown})(c),left:r.left,width:r.width,top:r.top}}),
            };
        })()`;
    await open("/resources");
    await wait(`!!${filterRow}`, "the resources ledger's filter row");
    const closed = await evaluate(probe(filterRow));
    assert.ok(
        closed.toggle && closed.expanded === "false",
        `the filters start folded behind one button (${JSON.stringify(closed)})`,
    );
    assert.ok(closed.controls.length >= 2, `the filter row holds its controls, folded (${JSON.stringify(closed)})`);
    assert.deepEqual(
        closed.controls.filter((c) => c.shown),
        [],
        "no filter control shows while the filters are folded",
    );
    await click("[data-main-surface] [data-filter-toggle]");
    await sleep(200);
    const unfolded = await evaluate(probe(filterRow));
    assert.equal(unfolded.expanded, "true", "the filter button unfolds the filters");
    assert.ok(
        unfolded.controls.every((c) => c.shown),
        `every filter control shows once unfolded (${JSON.stringify(unfolded)})`,
    );
    for (const c of unfolded.controls)
        assert.ok(
            Math.abs(c.left - unfolded.row.left) <= 1 && Math.abs(c.width - unfolded.row.width) <= 1,
            `${c.label} takes a full row of the filter row (${JSON.stringify(c)} in ${JSON.stringify(unfolded.row)})`,
        );
    assert.deepEqual(
        unfolded.controls.map((c) => c.top),
        unfolded.controls.map((c) => c.top).toSorted((a, b) => a - b),
        "the controls stack in reading order",
    );
    assert.equal(
        new Set(unfolded.controls.map((c) => Math.round(c.top))).size,
        unfolded.controls.length,
        "each filter control has a row of its own",
    );
    await click("[data-main-surface] [data-filter-toggle]");
    await sleep(200);
    assert.deepEqual(
        (await evaluate(probe(filterRow))).controls.filter((c) => c.shown),
        [],
        "the filter button folds the filters again",
    );

    // The selection stays in view with the filters folded: its start button and the actions of the chosen records
    const inRow = () =>
        `[...${filterRow}.querySelectorAll('[data-ledger-slot=selection] button')].filter(${shown}).map((b)=>b.textContent.trim())`;
    await open("/settings/sessions");
    await wait(`!!${filterRow}`, "the archived sessions' filter row");
    await wait(`(${inRow()}).includes("Select")`, "the Select button beside the folded filters");
    await click("[data-main-surface] [data-ledger-slot=selection] button");
    await wait(`(${inRow()}).includes("Done")`, "the selection's actions beside the folded filters");
    const bar = await evaluate(
        `(()=>{const row=${filterRow};const s=row.querySelector('[data-ledger-slot=selection]');
            const row0=row.getBoundingClientRect(),parts=[...s.querySelectorAll('button,span')].filter(${shown}).map((e)=>e.getBoundingClientRect());
            return {folded:row.querySelector('[data-filter-toggle]').getAttribute('aria-expanded'),
                inside:parts.every((r)=>r.left>=row0.left-1&&r.right<=row0.right+1),
                shown:[...s.querySelectorAll('button')].filter(${shown}).map((b)=>b.textContent.trim()),
                text:s.textContent}})()`,
    );
    assert.equal(bar.folded, "false", "the filters stay folded while choosing");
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
        "the filters stay folded while resources are chosen",
    );

    // The workspace: no right-hand toggle on a phone (its region cannot open there), the terminal's stays
    const panelToggles = `[...document.querySelectorAll('button[aria-pressed][aria-label]')].filter(${shown}).map((b)=>b.getAttribute('aria-label'))`;
    const right = /\b(files|source control|browsers)\b/i;
    await resize(1440, 900);
    await open(`${WS}/sessions/1011`);
    await wait(`(${panelToggles}).some((l)=>/terminal/i.test(l))`, "the workspace's panel toggles");
    const wide = await evaluate(panelToggles);
    assert.equal(
        wide.filter((l) => right.test(l)).length,
        3,
        `a desktop workspace offers files, source control and browsers (${wide})`,
    );
    await resize(390, 844, true);
    await wait(`!(${panelToggles}).some((l)=>${right}.test(l))`, "the right-hand toggles leave a phone");
    const narrow = await evaluate(panelToggles);
    assert.deepEqual(
        narrow.filter((l) => right.test(l)),
        [],
        `a phone's workspace has no right-hand view toggle (${narrow})`,
    );
    assert.equal(
        narrow.filter((l) => /terminal/i.test(l)).length,
        1,
        `a phone's workspace keeps the terminal toggle (${narrow})`,
    );
    await resize(1440, 900);
}
