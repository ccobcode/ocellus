// - every picker of another table's records (in toolbars and in forms, Motive's among them) opens a search box and asks
//   the server with q and a limit as you type, one row per picker in a table;
// - a select, a search picker and a menu open the same surface: 4px off the trigger, the same corners, edge and row height,
//   an option's text under the trigger's text, and the open trigger is outlined in the brand colour;
// - a text field in focus is outlined the same way: a field, a text area and a search box alike;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { fixture, optionSearches } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open, press, near }) {
    // Every picker whose options come from another table（organizations、planes、nodes、resources、hosts、bridges、Roles，
    // Automators，teams，Motive's goals）is a search box（@docs/internals/console.md、视觉）：opening it shows a search input，
    // and typing asks the server with q and a limit of at most 20, never listing the whole table. One row per picker, in
    // toolbars and in forms: the page，the header button opening its dialog（or a step reaching it），its aria-label and the
    // list it searches. A new picker of that kind adds a row here.
    const ORG = "/organizations/101";
    const hop = (ups) => async () => {
        // the hop's kind is a plain select (a closed set): open it from the keyboard, step up from Proxy, take it
        await evaluate(`document.querySelector('[role="dialog"] [aria-label="Hop Chain"]').focus()`);
        await press("Enter", "Enter", 13);
        for (let i = 0; i < ups; i++) await press("ArrowUp", "ArrowUp", 38);
        await press("Enter", "Enter", 13);
    };
    // The network merge wizard opens from the organization's header More menu
    const openOrgMerge = () =>
        evaluate(`(async()=>{
                const more=()=>document.querySelector('[data-organization-tab="networks"] [data-page-header] [data-ledger-slot="menu"] button[aria-label="More"]');
                for(let i=0;i<80&&!more();i++)await new Promise((r)=>setTimeout(r,25));
                more().dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
                const merge=()=>[...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Merge");
                for(let i=0;i<80&&!merge();i++)await new Promise((r)=>setTimeout(r,25));
                merge().click();
            })()`);
    const pickers = [
        { page: "/findings", button: "Record Finding", label: "Organization", path: "/api/v1/organizations" },
        { page: "/paths", button: "Register Path", label: "Organization", path: "/api/v1/organizations" },
        { page: `${ORG}/hosts`, button: "Register Host", label: "Organization", path: "/api/v1/organizations" },
        { page: `${ORG}/hosts`, button: "Register Host", label: "Network", path: "/api/v1/networks" },
        { page: `${ORG}/hosts`, label: "Network", path: "/api/v1/networks" },
        { page: "/assets", button: "Register Asset", label: "Organization", path: "/api/v1/organizations" },
        { page: "/surveys", button: "New Survey", label: "Organization", path: "/api/v1/organizations" },
        {
            page: "/resources",
            button: "Register Resource",
            label: "Organization",
            path: "/api/v1/organizations",
        },
        { page: "/resources", button: "Register Resource", label: "Anchor Host", path: "/api/v1/hosts" },
        { page: "/resources", button: "Register Resource", label: "Network", path: "/api/v1/networks" },
        { page: "/resources", button: "Register Resource", label: "Reachable Route", path: "/api/v1/bridges" },
        {
            page: "/resources/701",
            view: async () => {
                // the reachable route sits in the Reachability tab of the resource's detail (a Radix tab selects on mousedown)
                const tab = `[...document.querySelectorAll('[data-detail-sections] [role=tab]')].find((t)=>t.textContent.includes("Reachability"))`;
                await wait(`!!${tab}`, "the Reachability tab");
                await evaluate(`${tab}.dispatchEvent(new MouseEvent("mousedown",{bubbles:true,button:0}))`);
            },
            label: "Copy from a bridge",
            path: "/api/v1/bridges",
        },
        {
            page: "/resources",
            reach: async () => {
                await evaluate(
                    `[...document.querySelectorAll('[data-main-surface] tbody [role=checkbox]')].find((c)=>!c.disabled).click()`,
                );
                await wait(
                    `[...document.querySelectorAll('[data-main-surface] button')].some((b)=>b.textContent.trim()==="Probe (1)")`,
                    "the batch probe button",
                );
                await evaluate(
                    `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>b.textContent.trim()==="Probe (1)").click()`,
                );
            },
            label: "Bridge",
            path: "/api/v1/bridges",
        },
        { page: "/bridges", button: "New Bridge", label: "Scope", path: "/api/v1/organizations" },
        { page: `${ORG}/bridges`, button: "New Bridge", step: hop(2), label: "Select node", path: "/api/v1/nodes" },
        {
            page: `${ORG}/bridges`,
            button: "New Bridge",
            step: hop(1),
            label: "Select valid SSH resource",
            path: "/api/v1/resources",
        },
        { page: "/nodes", button: "New Node", label: "Network", path: "/api/v1/networks" },
        { page: "/networks", button: "New Network", label: "Organization", path: "/api/v1/organizations" },
        {
            page: `${ORG}/networks`,
            reach: openOrgMerge,
            label: "Source network",
            path: "/api/v1/networks",
        },
        {
            page: `${ORG}/networks`,
            reach: openOrgMerge,
            label: "Target network",
            path: "/api/v1/networks",
        },
        {
            page: "/browser-sessions",
            button: "Open Browser Session",
            label: "Organization",
            path: "/api/v1/organizations",
        },
        { page: "/browser-sessions", button: "Open Browser Session", label: "Bridge", path: "/api/v1/bridges" },
        { page: "/usage?view=tools", label: "Role", path: "/api/v1/agent/roles" },
        { page: "/usage?view=tools", label: "Automator", path: "/api/v1/agent/automators" },
        { page: "/settings/failed-requests", label: "Role", path: "/api/v1/agent/roles" },
        { page: "/resources", label: "Organization", path: "/api/v1/organizations" },
        {
            page: ORG,
            motive: true,
            button: "New goal",
            label: "Team",
            path: "/api/v1/agent/workspaces/101/teams",
        },
        {
            page: ORG,
            motive: true,
            button: "New goal",
            label: "Parent goal",
            path: "/api/v1/plugins/motive/workspaces/101/goals",
        },
    ];
    const missed = [];
    for (const p of pickers) {
        const name = `${p.page} ${p.button ?? ""} ${p.label}`;
        fixture.realMotive = Boolean(p.motive);
        await open(p.page);
        const inDialog = Boolean(p.button || p.reach);
        if (p.button) {
            const button = `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>b.textContent.trim()===${JSON.stringify(p.button)})`;
            await wait(`!!${button}`, `${name}: the ${p.button} button`);
            await evaluate(`${button}.click()`);
        }
        if (p.reach) await p.reach();
        if (p.view) await p.view();
        if (inDialog) await wait(`!!document.querySelector('[role="dialog"]')`, `${name}: its dialog`);
        if (p.step) await p.step();
        const scope = inDialog ? '[role="dialog"]' : "[data-main-surface]";
        const trigger = `[...document.querySelectorAll('${scope} [role="combobox"]')].find((e)=>e.getAttribute("aria-label")===${JSON.stringify(p.label)})`;
        await wait(`!!${trigger}`, `${name}: the picker`);
        if (!(await evaluate(`${trigger}.hasAttribute("data-search-select")`))) {
            missed.push(`${name}: a plain select, not a search picker`);
            await press("Escape", "Escape", 27);
            continue;
        }
        await evaluate(`${trigger}.click()`);
        await wait(`!!document.querySelector('[cmdk-input]')`, `${name}: opening it shows a search box`);
        const from = optionSearches.length;
        await evaluate(
            `(document.querySelector('[cmdk-input]').focus(),document.execCommand("insertText",false,"zq"))`,
        );
        let asked = false;
        for (let i = 0; i < 30 && !asked; i++) {
            await sleep(100);
            asked = optionSearches
                .slice(from)
                .some((s) => s.path === p.path && s.q === "zq" && s.limit > 0 && s.limit <= 20);
        }
        if (!asked)
            missed.push(
                `${name}: typing asks ${p.path} with q and a limit of at most 20 (${JSON.stringify(optionSearches.slice(from))})`,
            );
        await press("Escape", "Escape", 27);
        if (inDialog) await press("Escape", "Escape", 27);
    }
    fixture.realMotive = false;
    assert.deepEqual(missed, [], "every picker of another table's records searches the server as you type");

    const surface = async (label, slot, trigger) => {
        await wait(`!!${trigger}`, `${label}: its trigger`);
        // a search picker's trigger is a plain button, which a synthetic key does not press
        if (slot === "popover-content") await evaluate(`${trigger}.click()`);
        else {
            await evaluate(`${trigger}.focus()`);
            await press("Enter", "Enter", 13);
        }
        const row = `document.querySelector('[data-slot="${slot}"] :is([role=option],[role=menuitem])')`;
        await wait(`!!${row}`, `${label}: its rows`);
        await sleep(200); // the trigger's border colour eases in
        const got = await evaluate(`(()=>{
            const trigger=${trigger},row=${row},panel=row.closest('[data-slot="${slot}"]');
            const box=(el)=>el.getBoundingClientRect(),style=(el)=>getComputedStyle(el);
            const brand=document.body.appendChild(document.createElement("i"));brand.style.color="var(--accent)";
            const accent=style(brand).color;brand.remove();
            const text=(el)=>{const n=document.createTreeWalker(el,NodeFilter.SHOW_TEXT).nextNode();if(!n)return null;const r=document.createRange();r.selectNode(n);return r.getBoundingClientRect().left};
            return {shared:{gap:box(panel).top-box(trigger).bottom,radius:style(panel).borderRadius,edge:style(panel).borderColor,
                    row:box(row).height,rowRadius:style(row).borderRadius,inset:box(row).left-box(panel).left},
                shift:text(row)-text(trigger),outlined:style(trigger).borderColor===accent};
        })()`);
        await press("Escape", "Escape", 27);
        return got;
    };
    const named = (name) => `document.querySelector('[data-main-surface] [role="combobox"][aria-label="${name}"]')`;
    await open("/findings");
    const select = await surface("select", "select-content", named("Category"));
    const search = await surface("search picker", "popover-content", named("Organization"));
    await open(`${ORG}/networks`);
    const menu = await surface(
        "menu",
        "dropdown-menu-content",
        `document.querySelector('[data-organization-tab="networks"] [data-page-header] button[aria-label="More"]')`,
    );
    assert.equal(select.shared.gap, 4, "a select opens 4px off its trigger");
    assert.equal(select.shared.row, 32, "an option is as tall as the trigger");
    assert.deepEqual(search.shared, select.shared, "a search picker opens the same surface as a select");
    assert.deepEqual(menu.shared, select.shared, "a menu opens the same surface as a select");
    for (const [name, got] of Object.entries({ select, search })) {
        near(got.shift, 0, `${name}: an option's text sits under the trigger's text`);
        assert.ok(got.outlined, `${name}: the open trigger is outlined in the brand colour`);
    }

    const outline = async (label, field, frame = field) => {
        await wait(`!!${field}`, `${label}: the field`);
        await evaluate(`document.activeElement?.blur()`);
        await sleep(200);
        const read = `(()=>{
            const brand=document.body.appendChild(document.createElement("i"));brand.style.color="var(--accent)";
            const accent=getComputedStyle(brand).color;brand.remove();
            return getComputedStyle(${frame}).borderColor===accent;
        })()`;
        assert.ok(!(await evaluate(read)), `${label}: a field at rest keeps the grey edge`);
        await evaluate(`${field}.focus()`);
        await sleep(200);
        assert.ok(await evaluate(read), `${label}: a field in focus is outlined in the brand colour`);
    };
    await open("/findings");
    const searchBox = `document.querySelector('[data-main-surface] header form input')`;
    await outline("page search", searchBox, `${searchBox}.closest("form")`);
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>b.textContent.trim()==="Record Finding").click()`,
    );
    await outline("input", `document.querySelector('[role="dialog"] [data-slot="input"]')`);
    await outline("textarea", `document.querySelector('[role="dialog"] [data-slot="textarea"]')`);
}
