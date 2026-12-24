// - a toast floats in the window's bottom right corner (16px in from its bottom and from the page's right edge), clear of the page header's actions, never in the page's flow;
// - an organization's overview heads with Recon and New Goal, neither waiting for hosts; New Goal is one button and dialog
//   (the goal's type as tiles, Custom a whole row starting from the preset chosen before) shared by the overview and the
//   goals ledger, a plugin header action (Motive's goal-new) the console mounts by name;
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // Organization overview head: Recon and New Goal, neither waiting for hosts; New Goal (Motive's goal-new header action) picks
    // the goal's type from tiles and is the goals ledger's own button and dialog; there is no audit toggle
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
            const root=document.documentElement;
            return {fixed:getComputedStyle(region).position==="fixed",corner:[Math.round(innerHeight-r.bottom),Math.round(root.clientWidth-r.right)],
                grown:root.scrollHeight>innerHeight||root.scrollWidth>innerWidth}})()`);
    assert.deepEqual(
        toastPlace,
        { fixed: true, corner: [16, 16], grown: false },
        "a toast floats in the window's bottom right corner and does not grow the page",
    );
    // The goals ledger's New Goal is the same button and dialog
    await open("/organizations/101/plugins/motive/goals");
    const ledgerGoal = `document.querySelector('[data-goal-new]')`;
    await wait(`!!${ledgerGoal}`, "the goals ledger's New Goal");
    await evaluate(`${ledgerGoal}.click()`);
    await wait(`!!${types}`, "the goals ledger's goal dialog");
    assert.deepEqual(
        (await evaluate(typeTiles)).map(([v, on]) => [v, on]),
        [
            ["full", true],
            ["server", false],
            ["admin", false],
            ["data", false],
            ["custom", false],
        ],
        "the goals ledger's New Goal is the overview's dialog",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}))`);
    await wait(`!document.querySelector('[role=dialog]')`, "Escape closes the goal dialog");
    await open("/organizations/101");
    await wait(`!!document.querySelector('[data-overview-recon]')`, "the overview's Recon");
    await evaluate(`document.querySelector('[data-overview-recon]')?.click()`);
    await wait(`location.pathname === "/organizations/101/recon"`, "the overview's Recon goes to the recon section");
    fixture.noOrgHosts = false;
    fixture.realMotive = false;
}
