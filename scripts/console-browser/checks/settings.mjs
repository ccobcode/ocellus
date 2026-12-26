// - settings has one level of navigation: every page is a tab under the top bar and writes its own title, and each switch is
//   one step of the browser's history; it lists the runtime's sections only, and Ocellus's infrastructure pages (nodes,
//   Docker) are pages of the console;
// - list-line rows across an organization's settings and Settings (Plugins, Teams, Providers) share one
//   primitive (data-list-line / data-list-line-row), whole-row interaction (data-list-line-trigger), and an 8px bleed that no
//   scroller cuts;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { fixture } from "../fixtures/ocellus.mjs";
import { runtimeSettings } from "../fixtures/runtime.mjs";
import { navigation } from "../navigation.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, mod, press, WS, settles }) {
    const { page } = navigation({ evaluate, wait });
    // Settings is a page of the console: the console's sidebar beside it, every settings page a tab of one row,
    // each switch is a step of the browser's history, and Back walks them down to the page it was opened from.
    const visibleNav = `[...document.querySelectorAll('[data-left-sidebar] nav a[href]')].filter((e)=>e.getClientRects().length>0).map((a)=>a.querySelector('.truncate').textContent).join()`;
    await open("/overview");
    const nav = await evaluate(visibleNav);
    await open(`${WS}/sessions/1011`);
    await mod(",", "Comma", 188);
    await wait(
        `location.pathname.startsWith("/settings/")&&!!document.querySelector('[data-frame-tabs] a[aria-current="page"]')`,
        "Settings opened with its shortcut",
    );
    const opened = await evaluate(`location.pathname`);
    assert.equal(await evaluate(visibleNav), nav, "Settings opened from an organization has the console's sidebar");
    const PAGES = [
        ...["appearance", "notifications", "shortcuts", "sessions", "providers", "runtime", "sandbox", "mcp-servers"],
        ...["plugins", "skills", "memories", "teams", "roles", "automators", "failed-requests", "bug-reports"],
    ];
    for (const page of ["teams", "automators", "mcp-servers", "skills"]) {
        await evaluate(`document.querySelector('[data-frame-tabs] a[href="/settings/${page}"]').click()`);
        await wait(
            `location.pathname==="/settings/${page}"&&!!document.querySelector('[data-page-header] h1')&&document.querySelector('[data-frame-tabs] a[aria-current="page"]')?.getAttribute("href")==="/settings/${page}"`,
            `${page} opens from its tab, the tab lit`,
        );
        assert.deepEqual(
            await evaluate(
                `[[...document.querySelectorAll('[data-frame-tabs] a')].map((a)=>a.getAttribute('href').replace("/settings/","")),document.querySelector('[data-page-header]').querySelectorAll('nav').length]`,
            ),
            [PAGES, 0],
            `${page}: the tabs are all the settings pages, with no second row of links`,
        );
        // Each tab has its icon, and the line slides under the one it opened, in that tab's color
        await wait(
            `(()=>{const row=document.querySelector('[data-frame-tabs]'),on=row.querySelector('[aria-current="page"]'),line=row.querySelector('[data-tab-line]');
                const [a,b]=[on,line].map((e)=>e.getBoundingClientRect()),color=(e)=>getComputedStyle(e).color;
                return Math.abs(a.left-b.left)<1&&Math.abs(a.width-b.width)<1&&Math.abs(a.bottom-b.bottom)<1
                    &&[...row.querySelectorAll('a')].every((e)=>e.querySelector('svg')&&(e===on)===(color(e)===color(on)))})()`,
            `${page}: its tab is lit and underlined`,
        );
    }
    // The row is longer than the window: the wheel scrolls it, and the side with more tabs fades out
    const row = `document.querySelector('[data-frame-tabs]')`;
    const turn = (by) =>
        evaluate(`${row}.dispatchEvent(new WheelEvent('wheel',{deltaY:${by},bubbles:true,cancelable:true}))`);
    for (const [by, ends] of [
        [-5000, [false, true]],
        [5000, [true, false]],
    ]) {
        await turn(by);
        await wait(
            `String([${row}.hasAttribute('data-more-start'),${row}.hasAttribute('data-more-end')])===${JSON.stringify(String(ends))}`,
            `the wheel scrolls the tabs to their ${by < 0 ? "start" : "end"}`,
        );
    }
    for (const at of [
        "/settings/mcp-servers",
        "/settings/automators",
        "/settings/teams",
        opened,
        `${WS}/sessions/1011`,
    ]) {
        await evaluate(`history.back()`);
        await wait(`location.pathname==="${at}"`, `Back returns to ${at}`);
    }

    // 3. Unified list-line primitive on Organization Settings and Settings.
    const checkListBleed = async (selector, label) => {
        const box = await evaluate(`(()=>{
            const list=document.querySelector(${JSON.stringify(selector)});
            const head=list?.querySelector('[data-list-line-head]');
            const trigger=list?.querySelector('[data-list-line-trigger]');
            if(!list||!head||!trigger)return null;
            const lr=list.getBoundingClientRect(),hr=head.getBoundingClientRect();
            // The bleed must stay visible: no scrolling or clipping ancestor cuts it (a scroller clips at its padding box, inside its scrollbar gutter)
            let clipL=0,clipR=0;
            for(let cur=head.parentElement;cur&&cur!==document.documentElement;cur=cur.parentElement){
                if(getComputedStyle(cur).overflowX==='visible')continue;
                const cr=cur.getBoundingClientRect(),inner=cr.left+cur.clientLeft;
                clipL=Math.max(clipL,Math.round(inner-hr.left));
                clipR=Math.max(clipR,Math.round(hr.right-(inner+cur.clientWidth)));
            }
            return {leftDiff:Math.round(lr.left-hr.left),rightDiff:Math.round(hr.right-lr.right),clipped:[clipL,clipR],hasTrigger:!!trigger};
        })()`);
        assert.ok(box && box.hasTrigger, `${label}: renders list-line with whole-row trigger`);
        assert.deepEqual([box.leftDiff, box.rightDiff], [8, 8], `${label}: row head bleeds 8px into each gutter`);
        assert.deepEqual(box.clipped, [0, 0], `${label}: no scroller or clipping ancestor cuts the row's 8px bleed`);
    };
    // One table for data lists (data-table.tsx): a header row, hairline rows, every row's first cell the shared title cell
    // (title control + facts line), and the table bleeds 8px into each gutter like the list-line.
    const checkTable = async (selector, label) => {
        const box = await evaluate(`(()=>{
            const wrap=document.querySelector(${JSON.stringify(selector)})?.querySelector('[data-table]');
            const table=wrap?.querySelector('table');
            if(!table)return null;
            const rows=[...table.querySelectorAll('tbody tr')];
            const w=wrap.getBoundingClientRect(),parent=wrap.parentElement,cs=getComputedStyle(parent),r=parent.getBoundingClientRect();
            const host={left:r.left+parseFloat(cs.paddingLeft),right:r.right-parseFloat(cs.paddingRight)};
            let clipL=0,clipR=0;
            for(let cur=parent;cur&&cur!==document.body;cur=cur.parentElement){
                const ocs=getComputedStyle(cur);
                if(ocs.overflowX!=='visible'){
                    const cr=cur.getBoundingClientRect();
                    clipL=Math.max(clipL,Math.round(cr.left-w.left));
                    clipR=Math.max(clipR,Math.round(w.right-cr.right));
                }
            }
            const td0=rows[0]?.cells[0],lead=td0?.querySelector('[data-title-cell] svg');
            const leadPad=lead&&td0?Math.round(lead.getBoundingClientRect().left-Math.max(td0.getBoundingClientRect().left,w.left+clipL)):null;
            return {
                head:table.querySelectorAll('thead th').length,
                rows:rows.length,
                titled:rows.every(r=>!!r.cells[0]?.querySelector('[data-title-cell] [data-title]')),
                lined:rows.every(r=>[...r.cells].every(c=>getComputedStyle(c).borderBottomWidth==='1px')),
                actions:(()=>{
                    const ths=[...table.querySelectorAll('thead th')];
                    const i=ths.findIndex(th=>th.textContent.trim()==="Actions");
                    if(i<0)return {ok:true};
                    const headed=!ths[i].querySelector('.sr-only')&&ths[i].innerText.trim()==="Actions";
                    const bad=rows.filter(r=>{
                        const c=r.cells[i];if(!c)return false;
                        const b=[...c.querySelectorAll('button,a')];
                        const more=b.filter(x=>x.getAttribute('aria-label')==="More");
                        const text=b.filter(x=>x.getAttribute('aria-label')!=="More");
                        return more.length>1||text.length>1||text.some(x=>x.querySelector('svg'))||c.scrollWidth>c.clientWidth+1;
                    }).length;
                    return {ok:headed&&bad===0,headed,bad};
                })(),
                bleed:[Math.round(host.left-w.left),Math.round(w.right-host.right)],
                clipped:[clipL,clipR],
                leadPad,
            };
        })()`);
        assert.ok(box && box.head > 1 && box.rows > 0, `${label}: a table with a header row and rows`);
        assert.ok(box.titled, `${label}: every row starts with the shared title cell`);
        assert.ok(box.lined, `${label}: rows are separated by hairlines`);
        assert.ok(
            box.actions.ok,
            `${label}: the Actions column is headed and each row fits at most one text button and the More menu (${JSON.stringify(box.actions)})`,
        );
        assert.deepEqual(box.bleed, [8, 8], `${label}: the table bleeds 8px into each gutter`);
        assert.deepEqual(box.clipped, [0, 0], `${label}: no ancestor clips the table's 8px gutter bleed`);
        if (box.leadPad !== null)
            assert.ok(box.leadPad >= 8, `${label}: leading icon keeps at least 8px clearance from hover left edge`);
    };

    await open(`${WS}/settings`);
    await wait(
        `!!document.querySelector('[data-organization-tab="settings"] [data-list-line]')`,
        "the organization's directories",
    );
    const wsSettingsText = await evaluate(`document.body.textContent ?? ""`);
    assert.ok(!wsSettingsText.includes("Add team"), "an organization's settings leave the teams to Settings");
    assert.ok(wsSettingsText.includes("Delete Organization"), "an organization is deleted from its settings");
    await checkListBleed('[data-organization-tab="settings"] [data-list-line]', "the directories");

    // New Organization is the one dialog: an organization that exists is edited on its settings page. Its pages are tabs (a
    // tab list under the title, the body the chosen page's panel), so the environment can be set before the first command;
    // the run mode is a choice whose options mean different things, so each card says what it does; the own environment
    // variables are a switch. The box fits the tallest page: every page shows whole, and switching pages keeps the box
    await open("/organizations");
    await wait(
        `[...document.querySelectorAll('button')].some((b)=>b.textContent.trim()==="New Organization")`,
        "the New Organization button",
    );
    await evaluate(
        `[...document.querySelectorAll('button')].find((b)=>b.textContent.trim()==="New Organization").click()`,
    );
    await wait(
        `!!document.querySelector('[role=dialog] #workspace-name')&&!!document.querySelector('[role=dialog] [data-switch-field]')`,
        "New Organization opens the workspace form",
    );
    const editBox = `(()=>{const d=document.querySelector('[role=dialog]'),r=d.getBoundingClientRect();
        const body=d.querySelector('[role=tabpanel][data-state=active]').closest('fieldset').parentElement;
        return [r.width,r.height,body.scrollHeight<=body.clientHeight]})()`;
    const showPage = (n) =>
        evaluate(
            `document.querySelectorAll('[role=dialog] [role=tablist] [role=tab]')[${n}].dispatchEvent(new MouseEvent("mousedown",{bubbles:true,button:0}))`,
        );
    const editBoxes = [await evaluate(editBox)];
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[role=dialog] [role=tablist] [role=tab]')].map((t)=>[t.textContent.trim(),t.getAttribute('aria-selected')])`,
        ),
        [
            ["Workspace", "true"],
            ["Environment variables", "false"],
            ["Environment", "false"],
        ],
        "the dialog's three pages are tabs, the first open",
    );
    await showPage(2);
    await wait(
        `document.querySelector('[role=dialog] [role=tabpanel][data-state=active] [role=radiogroup]')?.querySelectorAll('[role=radio]').length===3`,
        "the environment page's run mode as single-choice cards",
    );
    editBoxes.push(await evaluate(editBox));
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[role=dialog] [role=radiogroup] [role=radio]')].map((r)=>r.querySelectorAll(':scope > span:last-child > span').length)`,
        ),
        [2, 2, 2],
        "every run mode card says what the mode does",
    );
    await showPage(1);
    await wait(
        `!!document.querySelector('[role=dialog] [role=tabpanel][data-state=active] [data-switch-field] [role=switch]')`,
        "the environment variables page's own copy as a switch field",
    );
    editBoxes.push(await evaluate(editBox));
    assert.ok(
        editBoxes.every((b) => JSON.stringify(b) === JSON.stringify([...editBoxes[0].slice(0, 2), true])),
        `the dialog keeps one box that fits every page (${JSON.stringify(editBoxes)})`,
    );
    await press("Escape", "Escape", 27);

    // Team role models in the organization's Settings: a row per role, naming its team when there are several, with the model
    // and reasoning in effect (the Role's, or the default model), in the muted ink; a preset is a PATCH of the team's role_overrides, kept
    // across a reload and drawn in the foreground ink, and clearing it follows the Role again.
    fixture.teamModels = true;
    const rolePresets = (team) =>
        evaluate(`(()=>{
            const rows=[...document.querySelectorAll('[data-setting-row]')].filter((r)=>r.getClientRects().length>0&&r.querySelector('[data-role-preset]')&&r.querySelector('p').lastElementChild?.textContent===${JSON.stringify(team)});
            const tone=(el)=>getComputedStyle(el).color===getComputedStyle(el.closest('[data-setting-row]').querySelector('p')).color?"ink":"muted";
            return {
                rows:rows.map((r)=>{
                    const b=r.querySelector('[data-role-preset]');
                    const [model,reasoning]=b.children;
                    return {label:b.getAttribute('aria-label'),model:tone(model),
                        reasoning:[...reasoning.firstElementChild.children].filter((s)=>!s.hasAttribute('aria-hidden')).map((s)=>s.textContent),
                        reasoningInk:tone(reasoning)};
                })};
        })()`);
    const followingRoles = {
        rows: [
            {
                label: "planner model and reasoning: Deep model",
                model: "muted",
                reasoning: ["Thinking on", "High"],
                reasoningInk: "muted",
            },
            {
                label: "executor model and reasoning: House model",
                model: "muted",
                reasoning: ["Default"],
                reasoningInk: "muted",
            },
        ],
    };
    await open(`${WS}/settings`);
    await wait(`!!document.querySelector('[data-role-preset]')`, "the team role models");
    await settles(
        () => rolePresets("Research Team"),
        followingRoles,
        "each role of a team shows the model and reasoning its Role declares, or the default model, in the muted ink",
    );
    assert.deepEqual(
        (await rolePresets("Ops Runner"))?.rows.map((row) => row.label),
        ["worker model and reasoning: House model"],
        "every team with roles lists them",
    );
    const plannerPreset = `[...document.querySelectorAll('[data-role-preset]')].find((b)=>b.getClientRects().length>0&&b.getAttribute('aria-label').startsWith("planner model"))`;
    const teamWrites = () =>
        writes.filter((w) => w.path === "/api/v1/agent/workspaces/101/teams/2").map((w) => [w.method, w.body]);
    const writesReach = async (n) => {
        for (let i = 0; i < 30 && teamWrites().length < n; i++) await sleep(100);
    };
    writes.length = 0;
    await evaluate(`${plannerPreset}.click()`);
    await wait(
        `[...document.querySelectorAll('[role=dialog] [cmdk-item]')].some((i)=>i.textContent.includes("House model"))`,
        "the planner's model menu",
    );
    await evaluate(
        `[...document.querySelectorAll('[role=dialog] [cmdk-item]')].find((i)=>i.textContent.includes("House model")).click()`,
    );
    await writesReach(1);
    await evaluate(
        `[...[...document.querySelectorAll('[role=dialog] fieldset')].find((f)=>f.querySelector('legend')?.textContent==="Effort").querySelectorAll('button')].find((b)=>b.textContent==="Low").click()`,
    );
    await writesReach(2);
    assert.deepEqual(
        teamWrites(),
        [
            ["PATCH", { role_overrides: { "motive:planner": { model: "1:house-model" } } }],
            ["PATCH", { role_overrides: { "motive:planner": { model: "1:house-model", effort: "low" } } }],
        ],
        "picking a model and an effort for a role sends the team's role_overrides",
    );
    await press("Escape", "Escape", 27);
    const presetOnPlanner = {
        rows: [
            {
                label: "planner model and reasoning: House model",
                model: "ink",
                reasoning: ["Thinking on", "Low"],
                reasoningInk: "ink",
            },
            followingRoles.rows[1],
        ],
    };
    await settles(
        () => rolePresets("Research Team"),
        presetOnPlanner,
        "a role's preset shows in the foreground ink, the other roles keep following",
    );
    await open(`${WS}/settings`);
    await wait(`!!document.querySelector('[data-role-preset]')`, "the team role models after a reload");
    await settles(
        () => rolePresets("Research Team"),
        presetOnPlanner,
        "the preset is the team's, kept across a reload",
    );
    writes.length = 0;
    await evaluate(`${plannerPreset}.click()`);
    await wait(
        `[...document.querySelectorAll('[role=dialog] button')].some((b)=>b.textContent==="Clear preset, follow the Role")`,
        "the preset's clear button",
    );
    await evaluate(
        `[...document.querySelectorAll('[role=dialog] button')].find((b)=>b.textContent==="Clear preset, follow the Role").click()`,
    );
    await writesReach(1);
    assert.deepEqual(
        teamWrites(),
        [["PATCH", { role_overrides: {} }]],
        "clearing a preset sends the team's role_overrides without that role",
    );
    await press("Escape", "Escape", 27);
    await settles(
        () => rolePresets("Research Team"),
        followingRoles,
        "with its preset cleared the role follows its Role again, in the muted ink",
    );

    // The model priority on the providers page lists every model, its first entry marked as the default; dragging a model
    // replaces the whole stored order, and the first entry becomes the default model the team roles follow.
    const priorityRows = () =>
        evaluate(
            `[...document.querySelectorAll('[data-model-priority] [data-list-line-row]')].filter((r)=>r.getClientRects().length>0).map((r)=>r.textContent)`,
        );
    await open("/settings/providers");
    await settles(
        priorityRows,
        ["1House modelhouse-model·House providerDefault model", "2Deep modeldeep-model·House provider"],
        "the model priority lists every model in the configured order, the first marked as the default",
    );
    // A configuration section scrolls inside the settings shell: its provider rows still show their whole hover bleed
    await checkListBleed("[data-list-line]", "Settings providers");
    writes.length = 0;
    // Dragging by keyboard: the second model's handle picks it up with Space, ArrowUp moves it, Space drops it
    await evaluate(
        `[...document.querySelectorAll('[data-model-priority] button[aria-label="Reorder"]')].filter((b)=>b.getClientRects().length>0)[1].focus()`,
    );
    await press(" ", "Space", 32);
    await press("ArrowUp", "ArrowUp", 38);
    await press(" ", "Space", 32);
    await settles(
        priorityRows,
        ["1Deep modeldeep-model·House providerDefault model", "2House modelhouse-model·House provider"],
        "dragging a model up reorders the list",
    );
    await settles(
        () => evaluate(`[...document.querySelectorAll('[id^="DndLiveRegion"]')].map((e)=>e.textContent)`),
        ["Dropped Deep model at position 1 of 2"],
        "the drop is announced with the model's name and place, from the console's own words",
    );
    assert.deepEqual(
        writes.map((w) => [w.method, w.path, w.body]),
        [["PATCH", "/api/v1/agent/settings", { model: { priority: ["1:deep-model", "1:house-model"] } }]],
        "dropping a model saves the whole model priority",
    );

    // Duplicating a provider opens a new provider prefilled with its protocol, address and models but no API key; nothing is
    // written until it is created, and creating sends the copy without a key.
    const visibleButton = (text) =>
        `[...document.querySelectorAll('button')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()===${JSON.stringify(text)})`;
    await evaluate(
        `[...document.querySelectorAll('[data-list-line-trigger]')].find((b)=>b.getClientRects().length>0&&!b.closest('[data-model-priority]')&&b.textContent.includes("House provider")).click()`,
    );
    await wait(`!!${visibleButton("Duplicate")}`, "the provider's Duplicate");
    writes.length = 0;
    await evaluate(`${visibleButton("Duplicate")}.click()`);
    const draftRow = `[...document.querySelectorAll('input[aria-label="Name"]')].find((i)=>i.value==="House provider copy")?.closest('[data-list-line-row]')`;
    await wait(`!!${draftRow}`, "the duplicated provider's draft");
    assert.deepEqual(
        await evaluate(`(()=>{const row=${draftRow};return {
            models:[...row.querySelectorAll('input[aria-label="Model ID"]')].map((i)=>i.value),
            aliases:[...row.querySelectorAll('input[aria-label="Alias"]')].map((i)=>i.value),
            key:row.querySelector('input[aria-label="API Key"]').value}})()`),
        { models: ["house-model", "deep-model"], aliases: ["House model", "Deep model"], key: "" },
        "the duplicate carries the provider's models and no API key",
    );
    assert.deepEqual(writes, [], "duplicating a provider writes nothing until it is created");
    await evaluate(`${visibleButton("Create")}.click()`);
    for (let i = 0; i < 30 && !writes.length; i++) await sleep(100);
    assert.deepEqual(
        writes.map((w) => [
            w.method,
            w.path,
            w.body.name,
            w.body.kind,
            w.body.models.map((m) => m.id),
            "api_key" in w.body,
        ]),
        [["POST", "/api/v1/agent/providers", "House provider copy", "anthropic", ["house-model", "deep-model"], false]],
        "creating the duplicate posts a new provider with the copied models and no key",
    );
    await open(`${WS}/settings`);
    await wait(`!!document.querySelector('[data-role-preset]')`, "the team role models after the priority changed");
    assert.deepEqual(
        (await rolePresets("Ops Runner"))?.rows.map((row) => row.label),
        ["worker model and reasoning: Deep model"],
        "a role without a model of its own follows the first model in the priority",
    );
    delete runtimeSettings.model.priority;
    fixture.teamModels = false;

    // The assistant's name is a runtime setting: its own section heads the runtime page.
    await open("/settings/runtime");
    await wait(
        `document.querySelector('section#assistant input')?.value==="Sentinel"&&[...document.querySelectorAll('section[id]')].map(s=>s.id).join()==="assistant,model,session,tool,shell"`,
        "the runtime settings page opens on the assistant section with the stored name",
    );

    await open("/settings/plugins");
    await wait(`!!document.querySelector('[data-list-line]')`, "Settings plugins list-line");
    await checkListBleed("[data-list-line]", "Settings plugins");
    // Under its name a plugin says what it does (its plugin.json description), not a list of its panes and reference kinds
    assert.deepEqual(
        await evaluate(`(()=>{const t=document.querySelector('[data-list-line]').textContent;
            return {description:t.includes("Goal-driven teamwork for the AI"),inventory:/Panes:|References:/.test(t)}})()`),
        { description: true, inventory: false },
        "a plugin row says what the plugin does",
    );
    await evaluate(`document.querySelector('[data-list-line] [data-list-line-trigger]').click()`);
    await wait(
        `document.querySelector('[data-list-line-content]')?.textContent.includes("/plugins/motive")`,
        "clicking a plugin row expands its details and actions",
    );

    await open("/settings/automators");
    await wait(
        `!!document.querySelector('[data-list-line] a[data-list-line-trigger]')`,
        "Settings teams whole-row link",
    );
    const catalogText = await evaluate(`document.querySelector('[data-list-line]')?.textContent ?? ""`);
    assert.ok(
        catalogText.includes("Ops Runner") && catalogText.includes("Research Team"),
        "Settings teams catalog lists all always-on teams",
    );
    await checkListBleed("[data-list-line]", "Settings teams");
    const teamBadges = await evaluate(
        `[...document.querySelectorAll('[data-list-line] [data-slot="badge"]')].map(b=>{
            const br=b.getBoundingClientRect(),ir=b.firstElementChild.getBoundingClientRect();
            const range=document.createRange();
            const tn=[...b.querySelectorAll('*'),b].flatMap(el=>[...el.childNodes]).find(n=>n.nodeType===3&&n.textContent.trim());
            range.selectNodeContents(tn);
            const tr=range.getBoundingClientRect();
            return {
                variant:b.dataset.variant,
                title:b.getAttribute("title"),
                right:Math.round(br.right),
                dy:Math.abs(((tr.top+tr.bottom)/2)-((ir.top+ir.bottom)/2)),
                gap:tr.left-ir.right
            };
        })`,
    );
    assert.deepEqual(
        teamBadges.map(({ variant, title }) => ({ variant, title })),
        [
            { variant: "outline", title: "Plugin: ops" },
            { variant: "outline", title: "Plugin: motive" },
        ],
        "Settings teams catalog uses canonical SourceTag badges",
    );
    assert.ok(
        Math.abs(teamBadges[0].right - teamBadges[1].right) <= 1,
        `Settings teams trailing badges align on one right edge (${teamBadges[0].right} vs ${teamBadges[1].right})`,
    );
    for (const b of teamBadges) {
        assert.ok(
            b.dy <= 0.5 && b.gap >= 3.5,
            `Badge icon and text are vertically centered with breathing room: ${JSON.stringify(b)}`,
        );
    }
    // A switch between two whole-page sections keeps one Suspense boundary on screen through the switch: it shows the next
    // section once that section has loaded.
    for (const section of ["roles", "automators"]) {
        await evaluate(
            `[...document.querySelectorAll('a[href="/settings/${section}"]')].find(e=>e.getClientRects().length>0).click()`,
        );
        await wait(
            `[...document.querySelectorAll('a[aria-current="page"]')].some(e=>e.getClientRects().length>0&&e.getAttribute("href")==="/settings/${section}")`,
            `a switch between whole-page settings sections shows /settings/${section}`,
        );
    }
    // The jobs' and the infrastructure's pages each open from their block's item of the sidebar and their own tab
    await open("/overview");
    for (const route of ["/surveys", "/probes", "/nodes", "/docker"]) {
        await wait(`!!document.querySelector('[data-left-sidebar] nav a')`, "the sidebar");
        await page(route)();
        await wait(
            `location.pathname==="${route}"&&[...document.querySelectorAll('[data-left-sidebar] a[aria-current="page"]')].some(e=>e.getClientRects().length>0&&e.getAttribute("href")==="${route}")`,
            `${route} opens, its block's item lit`,
        );
    }
}
