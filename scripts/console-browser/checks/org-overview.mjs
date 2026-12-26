// - a toast floats in the window's bottom right corner (16px in from its bottom and from the page's right edge), clear of the page header's actions, never in the page's flow;
// - an organization's overview heads with Recon and New Goal, neither waiting for hosts; New Goal is a plugin header action
//   (Motive's goal-new) the console mounts by name: one button and dialog (the goal's type as tiles, Custom a whole row
//   starting from the preset chosen before);
// - its four readouts answer how large the scope is (hosts, how many never surveyed), what it exposes (assets), how far the
//   open findings reach (hosts they affect) and what access is in hand (valid resources), each leading to its ledger; one
//   whose read failed shows the placeholder, never a zero;
// - its goals are managed right there: Motive's goals band, a card as wide as the page between the readouts and the open
//   risk, filters and searches them, opens one and finishes it; they have no page of their own in the navigation, so an open
//   goal has the overview one step up in the breadcrumb and lit in the sidebar;
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { navigation } from "../navigation.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // Organization overview head: Recon and New Goal, neither waiting for hosts; New Goal (Motive's goal-new header action) picks
    // the goal's type from tiles; there is no audit toggle
    fixture.noOrgHosts = true;
    fixture.realMotive = true;
    const overviewGoal = `document.querySelector('[data-organization-tab="overview"] [data-goal-new]')`;
    await open("/organizations/101");
    await wait(`!!${overviewGoal}`, "the overview's New Goal from Motive");
    assert.deepEqual(
        await evaluate(
            `[${overviewGoal}.disabled,${overviewGoal}.textContent.trim(),!!document.querySelector('[data-audit-start],[data-audit-stop],[data-organization-audit]')]`,
        ),
        [false, "New goal", false],
        "the overview's New Goal needs no hosts and there is no audit toggle",
    );
    writes.length = 0;
    const types = `document.querySelector('[role=dialog] [role=radiogroup][data-choice-group="tiles"]')`;
    const typeTiles = `[...${types}.querySelectorAll('[data-choice]')].map((c)=>[c.getAttribute('data-choice'),c.querySelector('[role=radio]').getAttribute('aria-checked')==="true",Math.round(c.getBoundingClientRect().width/${types}.getBoundingClientRect().width*2)])`;
    await evaluate(`${overviewGoal}.click()`);
    await wait(`!!${types}`, "the goal dialog's type tiles");
    assert.deepEqual(
        await evaluate(typeTiles),
        [
            ["full", true, 1],
            ["server", false, 1],
            ["admin", false, 1],
            ["data", false, 1],
            ["custom", false, 2],
        ],
        "New Goal picks the goal's type from tiles: four presets two by two (Full audit by default), Custom a whole row",
    );
    await evaluate(`${types}.querySelector('[data-choice="custom"] [role=radio]').click()`);
    await wait(`!!${types}.querySelector('[data-choice="custom"] textarea')`, "Custom opens its goal box");
    assert.match(
        await evaluate(`${types}.querySelector('[data-choice="custom"] textarea').value`),
        /^Audit organization assets/,
        "Custom starts from the preset chosen before",
    );
    await evaluate(`(() => {
            const el = ${types}.querySelector('[data-choice="custom"] textarea');
            const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set;
            setter.call(el, 'Map the payment APIs');
            el.dispatchEvent(new Event('input', { bubbles: true }));
        })()`);
    await evaluate(`document.querySelector('[role=dialog] button[type="submit"]')?.click()`);
    await wait(`!document.querySelector('[role=dialog]')`, "creating the goal closes the dialog");
    assert.equal(
        writes.find((w) => w.method === "POST" && w.path === "/api/v1/plugins/motive/workspaces/101/goals")?.body
            ?.title,
        "Map the payment APIs",
        "the overview's New Goal creates the goal in Motive",
    );
    // The toast floats in the window's bottom right corner, 16px in from both edges of the page, clear of the page header's actions and out of the page's flow: the page does not grow
    await wait(`!!document.querySelector('.toast-region [data-sonner-toast]')`, "the created goal's toast");
    const toastPlace = await evaluate(`(()=>{const region=document.querySelector('.toast-region');
            const r=region.querySelector('[data-sonner-toast]').getBoundingClientRect();
            const root=document.documentElement,size=()=>[root.scrollWidth,root.scrollHeight].join();
            const shown=size();region.style.display="none";const without=size();region.style.display="";
            return {fixed:getComputedStyle(region).position==="fixed",corner:[Math.round(innerHeight-r.bottom),Math.round(root.clientWidth-r.right)],
                grown:shown!==without}})()`);
    assert.deepEqual(
        toastPlace,
        { fixed: true, corner: [16, 16], grown: false },
        "a toast floats in the window's bottom right corner and does not grow the page",
    );
    // The goals: a card the width of the page, right under the row of readouts and above the open risk
    const goals = `document.querySelector('[data-organization-tab="overview"] [data-goals]')`;
    const rows = `[...${goals}.querySelectorAll('tbody tr')]`;
    const GOAL = "00000000-0000-4000-8000-0000000000a1";
    await wait(`${goals}?.querySelectorAll('tbody tr').length===1`, "the overview's goals");
    assert.deepEqual(
        await evaluate(`(()=>{const band=${goals},bands=band.parentElement,at=[...bands.children].indexOf(band);
            const r=band.getBoundingClientRect(),all=bands.getBoundingClientRect(),table=band.querySelector('table');
            return {at,readouts:bands.children[0].querySelectorAll('[data-readout]').length,wide:[r.left-all.left,all.right-r.right],
                surface:getComputedStyle(table.querySelector('td')).backgroundColor===getComputedStyle(band).backgroundColor,
                open:table.querySelector('a').getAttribute('href'),
                pages:document.querySelectorAll('a[href$="/plugins/motive/goals"]').length}})()`),
        {
            at: 1,
            readouts: 4,
            wide: [0, 0],
            surface: true,
            open: `/organizations/101/plugins/motive/node/${GOAL}`,
            pages: 0,
        },
        "the goals are one full-width card under the readouts, a row opens its goal",
    );
    await evaluate(
        `[...${goals}.querySelectorAll('[data-segmented] button')].find((b)=>/^Met/.test(b.textContent)).click()`,
    );
    await wait(`!${goals}.querySelector('table')&&!!${goals}.querySelector('[data-band-empty]')`, "no goal is met");
    await evaluate(`${goals}.querySelector('[data-band-empty] button').click()`);
    await wait(`${goals}.querySelectorAll('tbody tr').length===1`, "clearing the filter brings the goal back");
    writes.length = 0;
    await evaluate(`[...${rows}[0].querySelectorAll('button')].find((b)=>b.textContent.trim()==="Finish").click()`);
    await wait(`!!document.querySelector('[role=dialog] textarea')`, "the goal's finish dialog");
    await evaluate(`(() => {
            const el = document.querySelector('[role=dialog] textarea');
            Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(el, 'Perimeter mapped');
            el.dispatchEvent(new Event('input', { bubbles: true }));
        })()`);
    await evaluate(`document.querySelector('[role=dialog] button[type="submit"]').click()`);
    await wait(`!document.querySelector('[role=dialog]')`, "finishing the goal closes the dialog");
    assert.equal(
        writes.find((w) => w.method === "POST" && w.path.endsWith(`/goals/${GOAL}/finish`))?.body?.summary,
        "Perimeter mapped",
        "a goal is finished from the overview",
    );
    const { go, click } = navigation({ evaluate, wait });
    await go(
        "the goal",
        click(`tbody a[href$="/node/${GOAL}"]`),
        `document.title.startsWith("Goal · Map the external")`,
    );
    assert.deepEqual(
        await evaluate(`[[...document.querySelectorAll('[data-breadcrumb] li')].filter((li)=>li.getClientRects().length>0).map((li)=>li.querySelector('a,[aria-current]')).map((e)=>[e.textContent,e.getAttribute('href')]),
            [...document.querySelectorAll('[data-left-sidebar] a[aria-current="page"]')].map((a)=>a.getAttribute('href'))]`),
        [
            [
                ["Overview", "/organizations/101"],
                ["Goal · Map the external perimeter", null],
            ],
            ["/organizations/101"],
        ],
        "an open goal belongs to the overview",
    );
    await go(
        "back to the overview",
        click('[data-breadcrumb] a[href="/organizations/101"]'),
        `!!document.querySelector('[data-organization-tab="overview"]')`,
    );
    await open("/organizations/101");
    await wait(`!!document.querySelector('[data-overview-recon]')`, "the overview's Recon");
    await evaluate(`document.querySelector('[data-overview-recon]')?.click()`);
    await wait(`location.pathname === "/organizations/101/recon"`, "the overview's Recon goes to the recon section");
    fixture.noOrgHosts = false;
    fixture.realMotive = false;
    await open("/organizations/101");
    const readouts = `[...document.querySelectorAll('[data-organization-tab="overview"] [data-readout]')]`;
    await wait(`${readouts}.length===4&&!${readouts}.some((r)=>r.querySelector('[aria-busy]'))`, "the readouts");
    assert.deepEqual(
        await evaluate(
            `${readouts}.map((r)=>[...[...r.children].map((c)=>c.textContent.trim()),r.getAttribute('href').split('/').pop()])`,
        ),
        [
            ["Hosts", "2", "·Domains 1·IPs 1·Not surveyed 2", "hosts"],
            ["Assets", "5", "·Endpoints 3·Sites 2", "assets"],
            ["Affected hosts", "2", "100% of hosts", "findings"],
            ["Valid resources", "1", "Invalid 1", "resources"],
        ],
        "the overview's four readouts",
    );
    fixture.failing = ["/api/v1/hosts", "/api/v1/assets", "/api/v1/findings/summary", "/api/v1/resources/groups"];
    await open("/organizations/101");
    await wait(`${readouts}.length===4&&!${readouts}.some((r)=>r.querySelector('[aria-busy]'))`, "the failed readouts");
    assert.deepEqual(
        await evaluate(`${readouts}.map((r)=>[r.children[0],r.children[1]].map((c)=>c.textContent.trim()))`),
        [
            ["Hosts", "—"],
            ["Assets", "—"],
            ["Affected hosts", "—"],
            ["Valid resources", "—"],
        ],
        "a readout whose read failed shows the placeholder, not a zero",
    );
    fixture.failing = [];
}
