// - a dialog whose result stays in it (a bridge's connectivity test) gives its button back when the action ends;
// - a dialog's box never follows its content: the result comes into the pane the dialog kept for it from the start, the
//   box keeps its width and height;
// - an organization without a description offers an AI draft from its row: the draft comes into a box that keeps its size,
//   Regenerate replaces it, and only Save writes the edited text to the organization;
// - deleting an organization says what goes with it before it asks: a count per kind it holds (none for a kind it does not),
//   what is kept, and a box that moves by less than a row when the counts come in;
import assert from "node:assert/strict";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // A dialog whose result stays in it (a bridge's connectivity test) gives its button back when the action ends: the result
    // shows, the button reads Run Test again and the test runs again without reopening
    await open("/bridges");
    const more = `[...document.querySelectorAll('[data-row-actions] button[aria-label="More"]')].find((e)=>e.getClientRects().length>0)`;
    await wait(`!!${more}`, "the bridges ledger");
    await evaluate(`(async()=>{
            ${more}.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            [...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Test Connectivity").click();
        })()`);
    const submit = `document.querySelector('[role=dialog] button[type="submit"]')`;
    await wait(`!!${submit}`, "the bridge test dialog");
    const box = `(()=>{const r=document.querySelector('[role=dialog]').getBoundingClientRect();return [r.width,r.height]})()`;
    const opened = await evaluate(box);
    writes.length = 0;
    const tests = () => writes.filter((w) => w.method === "POST" && w.path === "/api/v1/bridges/1/test").length;
    for (const round of [1, 2]) {
        await evaluate(`${submit}.click()`);
        for (let i = 0; i < 200 && tests() < round; i++) await new Promise((r) => setTimeout(r, 25));
        assert.equal(tests(), round, `the bridge test ran ${round} time(s)`);
        await wait(
            `${submit}.textContent.trim()==="Run Test"&&!${submit}.disabled&&document.querySelector('[role=dialog]').textContent.includes("Connected")`,
            `the bridge test (round ${round}) shows its result and gives the button back`,
        );
    }
    assert.deepEqual(await evaluate(box), opened, "the bridge test dialog keeps its box while its result comes in");
    assert.ok(
        await evaluate(`(()=>{const p=document.querySelector('[role=dialog] [data-dialog-pane]');
            return p.textContent.includes("Connected")&&p.scrollHeight<=p.clientHeight})()`),
        "the result shows whole in the pane the dialog kept for it",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role=dialog]')`, "Escape closes the bridge test dialog");

    // An organization without a description offers an AI draft from its row; drafting writes nothing, Save writes the edited text
    await open("/organizations");
    const generate = `[...document.querySelectorAll('[data-organization-describe]')].find((e)=>e.getClientRects().length>0)`;
    await wait(`${generate}?.textContent.trim()==="Generate with AI"`, "the empty description cell offers an AI draft");
    writes.length = 0;
    const describes = () =>
        writes.filter((w) => w.method === "POST" && w.path === "/api/v1/organizations/101/describe");
    const saves = () => writes.filter((w) => w.method === "PUT" && w.path === "/api/v1/organizations/101");
    await evaluate(`${generate}.click()`);
    const text = `document.querySelector('[role=dialog] [data-organization-describe-text]')`;
    await wait(`!!${text}&&${text}.disabled`, "the description dialog drafts as it opens");
    const drafting = await evaluate(box);
    await wait(
        `!${text}.disabled&&${text}.value==="Workspace A runs a storefront (draft 1)"`,
        "the first draft fills the text box",
    );
    assert.deepEqual(await evaluate(box), drafting, "the description dialog keeps its box when the draft comes in");
    await evaluate(
        `[...document.querySelectorAll('[role=dialog] button')].find((e)=>e.textContent.trim()==="Regenerate").click()`,
    );
    await wait(
        `!${text}.disabled&&${text}.value==="Workspace A runs a storefront (draft 2)"`,
        "Regenerate replaces the draft",
    );
    assert.equal(describes().length, 2, "each draft asks the server once");
    assert.equal(saves().length, 0, "a draft writes nothing to the organization");
    await evaluate(`(()=>{const el=${text};
            Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,"value").set.call(el,"Workspace A, edited");
            el.dispatchEvent(new Event("input",{bubbles:true}))})()`);
    await evaluate(`document.querySelector('[role=dialog] button[type="submit"]').click()`);
    await wait(`!document.querySelector('[role=dialog]')`, "Save closes the description dialog");
    assert.deepEqual(
        saves().map((w) => w.body),
        [{ description: "Workspace A, edited" }],
        "Save writes the edited description and nothing else",
    );

    // Deleting an organization counts what goes with it, leaves out what it does not hold and says what is kept
    await open("/organizations");
    await wait(`!!${more}`, "the organizations ledger");
    writes.length = 0;
    const preview = `document.querySelector('[role=dialog] [data-delete-preview]')`;
    const loadingBox = await evaluate(`(async()=>{
            ${more}.dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            const fetched=window.fetch;
            window.fetch=async(...a)=>{if(String(a[0]?.url??a[0]).includes("/delete-preview"))await new Promise((r)=>setTimeout(r,600));return fetched(...a)};
            [...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Delete").click();
            for(let i=0;i<40&&!document.querySelector('[role=dialog] [aria-busy=true]');i++)await new Promise((r)=>setTimeout(r,10));
            const d=document.querySelector('[role=dialog]');
            return document.querySelector('[role=dialog] [aria-busy=true]')?[d.offsetWidth,d.offsetHeight]:null;
        })()`);
    assert.ok(loadingBox, "the delete dialog opens before its counts are in");
    await wait(`!!${preview}`, "the counts of what deleting the organization takes with it");
    const shown = await evaluate(`(()=>{const d=document.querySelector('[role=dialog]');return {
            groups:[...d.querySelectorAll('[data-delete-preview-group]')].map((e)=>e.dataset.deletePreviewGroup),
            counts:[...d.querySelectorAll('dl > div')].map((e)=>[...e.children].map((c)=>c.textContent)),
            named:d.textContent.includes("Workspace A"),network:d.textContent.includes("private:office"),
            clipped:[...d.querySelectorAll('dt,dd')].filter((e)=>e.scrollWidth>e.clientWidth+1).map((e)=>e.textContent),
            box:[d.offsetWidth,d.offsetHeight]}})()`);
    assert.deepEqual(shown.groups, ["removed", "stays"], "a group with nothing in it is left out");
    assert.deepEqual(
        shown.counts,
        [
            ["Resources", "1"],
            ["Findings", "4"],
            ["Paths", "14"],
            ["Host memberships", "45"],
            ["Exclusion rules", "1,253"],
        ],
        "each kind the organization holds has its count",
    );
    assert.ok(shown.named && shown.network, "the dialog names the organization and the network left without an owner");
    assert.deepEqual(shown.clipped, [], "labels and counts show whole");
    assert.equal(shown.box[0], loadingBox[0], "the delete dialog keeps its width when the counts come in");
    assert.ok(
        Math.abs(shown.box[1] - loadingBox[1]) <= 32,
        `the delete dialog moves by less than a row when the counts come in (${loadingBox[1]} → ${shown.box[1]})`,
    );
    assert.equal(writes.length, 0, "nothing is deleted before the confirmation");
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role=dialog]')`, "Escape closes the delete dialog");
}
