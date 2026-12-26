// - the networks section and the root networks ledger, the organization's profile, a ledger section's header, the
//   organization's settings, filters that search as you type and clear at once, the organization switch and the
//   keyboard focus, and an organization's sessions; settings not saved are asked about before any way off the page;
import assert from "node:assert/strict";
import { organization, organizationSearches } from "../fixtures/ocellus.mjs";
import { motiveConfig, workspaceEnv, workspaceEnvironment } from "../fixtures/runtime.mjs";
import { writes } from "../server.mjs";
import { navigation } from "../navigation.mjs";

export default async function ({ evaluate, wait, open, press, resize, WS }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { go, click, section, orgLedger } = navigation({ evaluate, wait });
    await open("/organizations/101");
    // The networks section: the planes ledger (the root ledger without its organization column); a plane's title opens
    // the asset Graph centered on it
    await section("networks");
    await wait(`!!document.querySelector('[data-organization-tab] tbody [data-title]')`, "its networks");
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
            orgPlanes.nested === 0 &&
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
                create: ["New Network"],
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
    for (const tab of ["", "/recon"]) {
        await open(`/organizations/101${tab}`);
        await wait(`!!document.querySelector('[data-organization-tab] [data-bands] > *')`, `the section ${tab || "/"}`);
        // The overview and recon stack cards: each a filled surface without a border
        const start = await evaluate(`(()=>{
            const first=document.querySelector('[data-organization-tab] [data-bands] > *');
            if(!first.closest('[data-bands="cards"]'))return getComputedStyle(first).borderTopWidth;
            const s=getComputedStyle(first.matches('[data-band-columns]')?first.firstElementChild:first);
            return s.borderTopWidth==='0px'&&s.backgroundColor!=='rgba(0, 0, 0, 0)'?'card':'not a card';
        })()`);
        expect(start === "card", `the section ${tab || "/"} starts its bands with a filled card (got ${start})`);
    }
    // The settings section is laid out like the console's own settings: a centered column, names on the left edge, controls in one column on
    // the right, single-line controls of one height, and every section's action on the same right edge
    const settingsLayout = () =>
        evaluate(`(()=>{
            const root=document.querySelector('[data-organization-tab="settings"]');
            const column=root.querySelector('[data-setting-row]').getBoundingClientRect();
            const x=(n)=>Math.round(n*2)/2,shown=(e)=>e.getClientRects().length>0,uniq=(v)=>[...new Set(v)];
            const rows=[...root.querySelectorAll('[data-setting-row]')].filter(shown),main=document.querySelector('[data-main-surface]').getBoundingClientRect();
            const controls=rows.map((r)=>[...r.lastElementChild.querySelectorAll('[data-slot="input-group"],[role="combobox"],[data-role-preset],textarea,input')].find(shown));
            return {
                rows:rows.length,
                off:Math.round(main.right-column.right-(column.left-main.left)),
                names:uniq([...rows.map((r)=>r.querySelector('p')),...root.querySelectorAll('[data-band-head] h2')].map((e)=>x(e.getBoundingClientRect().left-column.left))),
                starts:uniq(controls.map((c)=>x(c.getBoundingClientRect().left))).length,
                ends:uniq(controls.map((c)=>x(column.right-c.getBoundingClientRect().right))),
                heights:uniq(controls.filter((c)=>!c.matches('textarea')).map((c)=>c.offsetHeight)),
                actions:uniq([...root.querySelectorAll('[data-band-head] > div')].map((e)=>x(column.right-e.lastElementChild.getBoundingClientRect().right))),
                spill:document.documentElement.scrollWidth-document.documentElement.clientWidth};
        })()`);
    const loaded = `!!document.querySelector('[data-task-concurrency]')&&!!document.querySelector('[data-role-preset]')&&!!document.querySelector('[aria-label="Run mode"]')&&!!document.querySelector('[aria-label="Name"]')&&document.querySelectorAll('[data-organization-tab="settings"] [data-list-line]').length===2`;
    for (const [width, height, mobile] of [
        [1440, 900, false],
        [390, 844, true],
    ]) {
        await resize(width, height, mobile);
        await open("/organizations/101/settings");
        await wait(loaded, "the organization's settings");
        const got = await settingsLayout();
        expect(
            got.rows >= 7 &&
                JSON.stringify({ ...got, rows: 0 }) ===
                    JSON.stringify({
                        rows: 0,
                        off: 0,
                        names: [0],
                        starts: 1,
                        ends: [0],
                        heights: [32],
                        actions: [0],
                        spill: 0,
                    }),
            `the settings are centered and keep one left edge, one column of controls and one height at ${width}px (${JSON.stringify(got)})`,
        );
    }
    await resize(1440, 900);
    // A section is edited in place: a change brings up Discard and Save under it, nothing above moves, and what the
    // server took is no longer a change
    await open("/organizations/101/usage");
    await section("settings");
    await wait(loaded, "the organization's settings");
    const control = (name) => `document.querySelector('[data-organization-tab="settings"] [aria-label="${name}"]')`;
    const type = (name, value) =>
        evaluate(`(()=>{const el=${control(name)};
            Object.getOwnPropertyDescriptor(el.constructor.prototype,"value").set.call(el,${JSON.stringify(value)});
            el.dispatchEvent(new Event("input",{bubbles:true}))})()`);
    const saveRow = (name) => `${control(name)}.closest('form').querySelector('[data-setting-save]')`;
    const save = (name) => evaluate(`${saveRow(name)}.querySelector('[type="submit"]').click()`);
    const canSave = (name) => evaluate(`!${saveRow(name)}.querySelector('[type="submit"]').disabled`);
    const place = (name) =>
        evaluate(
            `(()=>{const el=${control(name)},r=(el.closest('[data-slot="input-group"]')??el).getBoundingClientRect();return [r.left,r.top,r.width].join()})()`,
        );
    const sent = () => writes.map((w) => [w.method, w.path.replace(/^.*\/(organizations|workspaces)\//, ""), w.body]);
    expect(
        (await evaluate(`document.querySelectorAll('[data-setting-save]').length`)) === 0,
        "unchanged settings offer no Save",
    );
    writes.length = 0;
    const at = await place("Task Concurrency");
    await type("Task Concurrency", "0");
    await wait(`!!${saveRow("Task Concurrency")}`, "a changed task limit offers Save");
    const unit = `${control("Task Concurrency")}.closest('[data-slot="input-group"]').querySelector('[data-slot="input-group-addon"]').textContent`;
    const now = [await evaluate(unit), await place("Task Concurrency")];
    expect(
        JSON.stringify(now) === JSON.stringify(["No limit", at]),
        `0 reads as no limit and the field stays in place (${JSON.stringify([now, at])})`,
    );
    await type("Task Concurrency", "");
    expect(!(await canSave("Task Concurrency")), "an emptied task limit cannot be saved");
    await type("Task Concurrency", "12");
    await wait(`!${saveRow("Task Concurrency")}`, "typing the saved value back is no change");
    await type("Task Concurrency", "30");
    await wait(`!!${saveRow("Task Concurrency")}`, "a changed task limit offers Save again");
    await save("Task Concurrency");
    await wait(`!${saveRow("Task Concurrency")}&&${control("Task Concurrency")}.value==="30"`, "the task limit saved");
    await type("Name", "");
    await wait(`!!${saveRow("Name")}`, "an emptied name is a change");
    expect(!(await canSave("Name")), "an organization without a name cannot be saved");
    await evaluate(`${saveRow("Name")}.querySelector('[type="button"]').click()`);
    await wait(`${control("Name")}.value==="Workspace A"&&!${saveRow("Name")}`, "Discard puts the name back");
    // Leaving the page with a change not saved is asked about by the browser; nothing to save, nothing asked
    const asks = `!window.dispatchEvent(new Event("beforeunload",{cancelable:true}))`;
    expect(!(await evaluate(asks)), "with everything saved the page closes without a question");
    // The blanks around a name are not part of it: once saved it counts as saved
    await type("Name", "Workspace B ");
    await wait(`!!${saveRow("Name")}`, "a new name offers Save");
    expect(await evaluate(asks), "closing the page over an unsaved change is asked about");
    // Going to another page inside the console is asked about too, by a link or by the browser's Back: Cancel stays with
    // the change, leaving drops it, and a page with nothing unsaved is left without a question
    const question = `document.querySelector('[role=dialog]')`;
    const answer = (text) =>
        evaluate(
            `[...${question}.querySelectorAll("button")].find((b)=>b.textContent.trim()===${JSON.stringify(text)}).click()`,
        );
    const kept = `location.pathname==="/organizations/101/settings"&&${control("Name")}.value==="Workspace B "`;
    for (const [how, leave] of [
        ["a link", click('[data-left-sidebar] a[href="/organizations/101/findings"]')],
        ["Back", () => evaluate("history.back()")],
    ]) {
        await leave();
        await wait(`${question}?.textContent.includes("unsaved changes")&&${kept}`, `${how} stops at the question`);
        await answer("Cancel");
        await wait(`!${question}&&${kept}`, `Cancel keeps the page and the change after ${how}`);
    }
    await evaluate("history.back()");
    await wait(`!!${question}`, "Back asks again");
    await answer("Discard and leave");
    await wait(
        `!${question}&&location.pathname==="/organizations/101/usage"&&!!document.querySelector('[data-organization-tab="usage"]')`,
        "leaving goes back to the page before",
    );
    await evaluate("history.forward()");
    await wait(`${loaded}&&${control("Name")}?.value==="Workspace A"`, "the dropped change is gone");
    await type("Name", "Workspace B ");
    await wait(`!!${saveRow("Name")}`, "the new name offers Save again");
    await save("Name");
    await wait(
        `!${saveRow("Name")}&&document.querySelector('[data-topbar] [data-scope] .truncate').textContent==="Workspace B"&&document.title.includes("Workspace B")`,
        "the saved name shows in the top bar and the tab's title",
    );
    // The environment: a line that isn't NAME=value is refused in the section, the rest of the draft stays
    await evaluate(`${control("Environment variables")}.focus()`);
    await press("Enter", "Enter", 13);
    await press("ArrowDown", "ArrowDown", 40);
    await press("Enter", "Enter", 13);
    await wait(`!!${control("Variables")}`, "its own environment variables");
    await type("Workspace instructions", "Stay in scope");
    await type("Variables", "TOKEN");
    await save("Variables");
    await wait(
        `${saveRow("Variables")}?.querySelector('[role="alert"]')?.textContent==="Line 1 of the environment variables isn't NAME=value"`,
        "a line that isn't NAME=value is refused",
    );
    expect(
        await evaluate(
            `[...document.querySelectorAll('[data-organization-tab="settings"] button')].find((b)=>b.textContent.trim()==="Rebuild sandbox").disabled`,
        ),
        "the sandbox is not rebuilt from unsaved settings",
    );
    await type("Variables", "TOKEN=1");
    await save("Variables");
    await wait(`!${saveRow("Variables")}&&${control("Variables")}.value==="TOKEN=1"`, "the environment saved");
    expect(
        JSON.stringify(sent()) ===
            JSON.stringify([
                ["PUT", "101/config", { max_task_concurrency: 30 }],
                ["PUT", "101", { name: "Workspace B", description: "" }],
                ["PUT", "101/env", { env: "TOKEN=1" }],
                ["PUT", "101/environment", { mode: null, image: null, prompt: "Stay in scope" }],
            ]),
        `each section saves only its own changes (${JSON.stringify(sent())})`,
    );
    organization.name = "Workspace A";
    motiveConfig.max_task_concurrency = 12;
    workspaceEnv.env = null;
    workspaceEnvironment.environment.prompt = null;
    // A ledger section has no readouts: the root page's header (its title block and search on one row) over the ledger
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
    await open("/resources");
    await wait(
        `!!document.querySelector('[data-main-surface] tbody a[href$="/resources/701"]')`,
        "the resources ledger",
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
    // Several filters stand in the address together, and one click clears them all in one step
    await evaluate(`(()=>{const input=document.querySelector('[data-main-surface] [data-page-header] input');
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(input,"nothing matches this");
            input.dispatchEvent(new Event("input",{bubbles:true}));input.form.requestSubmit()})()`);
    const clear = `[...document.querySelectorAll('[data-main-surface] button')].find((b)=>b.getClientRects().length>0&&b.textContent.trim()==="Clear filters")`;
    await wait(
        `(()=>{const q=new URLSearchParams(location.search);return q.get("q")==="nothing matches this"&&q.get("organization_id")==="101"})()&&!!${clear}`,
        "both filters in the address and a way to clear them",
    );
    await evaluate(`${clear}.click()`);
    await wait(
        `location.search===""&&!!document.querySelector('[data-main-surface] tbody a[href$="/resources/701"]')&&document.querySelector('[data-main-surface] [data-page-header] input').value===""`,
        "clearing the filters empties the address and lists everything again",
    );
    // The switch at the start of the top bar takes the focus and gives it back
    await open(`${WS}/findings`);
    await evaluate(`(()=>{const b=document.querySelector('[data-topbar] [data-scope]');b.focus();b.click()})()`);
    await wait(
        `document.activeElement===document.querySelector('[cmdk-input]')&&!!document.activeElement`,
        "the organization switch opens on its search box",
    );
    await press("Escape", "Escape", 27);
    await wait(
        `!document.querySelector('[cmdk-input]')&&document.activeElement?.hasAttribute("data-scope")`,
        "the organization switch closes and has the focus again",
    );
    // An organization's sessions, by its sidebar, and from one session to another by the list beside it
    await go(
        "an organization's sessions",
        click(`[data-left-sidebar] a[href="${WS}/sessions"]`),
        `location.pathname.startsWith("${WS}/sessions")&&!!document.querySelector('[data-session-list] [data-session-row]')`,
    );
    await open(`${WS}/sessions/1011`);
    await wait(`!!document.querySelector('[data-session-list] [data-team-roster] [data-session-row] a')`, "the roster");
    await go(
        "another session from the list",
        click("[data-session-list] [data-team-roster] [data-session-row] a"),
        `/^\\/organizations\\/101\\/sessions\\/\\d+$/.test(location.pathname)&&location.pathname!=="${WS}/sessions/1011"`,
    );
    assert.deepEqual(misses, [], "page hierarchy: org-pages");
}
