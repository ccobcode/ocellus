// - a dialog whose result stays in it (a bridge's connectivity test) gives its button back when the action ends;
// - a dialog's box never follows its content: the result comes into the pane the dialog kept for it from the start, the
//   box keeps its width and height;
// - an organization without a description offers an AI draft from its row: the draft comes into a box that keeps its size,
//   Regenerate replaces it, and only Save writes the edited text to the organization;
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
}
