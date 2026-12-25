// - a dialog whose result stays in it (a bridge's connectivity test) gives its button back when the action ends;
// - a dialog's box never follows its content: the result comes into the pane the dialog kept for it from the start, the
//   box keeps its width and height;
// - an organization without a description offers an AI draft from its row: the draft comes into a box that keeps its size,
//   Regenerate replaces it, and only Save writes the edited text to the organization;
// - deleting an organization says what goes with it before it asks: a count per kind it holds (none for a kind it does not),
//   what is kept, and a box that moves by less than a row when the counts come in;
// - a bridge's hops are one line each, whatever their kind: every row is as tall as the form's other fields and flush with
//   them on both sides, its segments share their columns with the other rows, and a node stays the first hop; a phone gives
//   the value a line of its own;
import assert from "node:assert/strict";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, press, resize }) {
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

    // A bridge's hop chain: a node, an SSH resource (with its address override) and a proxy, one line each
    const inDialog = (text) =>
        `[...document.querySelectorAll('[role=dialog] button')].find((e)=>e.textContent.trim()===${JSON.stringify(text)})`;
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button')].find((e)=>e.textContent.trim()==="New Bridge").click()`,
    );
    await wait(`!!${inDialog("Add Hop")}`, "the bridge form");
    assert.equal(await evaluate(`!!${inDialog("Use Tor preset")}`), false, "a global bridge has no Tor preset");
    for (let i = 0; i < 2; i++) await evaluate(`${inDialog("Add Hop")}.click()`);
    const setKind = async (row, ups) => {
        await evaluate(`document.querySelectorAll('[role=dialog] [aria-label="Hop Chain"]')[${row}].focus()`);
        await press("Enter", "Enter", 13);
        for (let i = 0; i < ups; i++) await press("ArrowUp", "ArrowUp", 38);
        await press("Enter", "Enter", 13);
        await wait(`!document.querySelector('[role=listbox]')`, `hop ${row + 1} takes its kind`);
    };
    await setKind(0, 2);
    await setKind(1, 1);
    const hops = () =>
        evaluate(`(()=>{
            const box=(e)=>{const r=e.getBoundingClientRect();return [r.left,r.right,r.height].map(Math.round)};
            const dialog=document.querySelector('[role=dialog]');
            return {
                name:box(dialog.querySelector('input[placeholder="corp-vpc"]')),
                rows:[...dialog.querySelectorAll('[data-bridge-hop]')].map((row)=>{
                    const kind=row.querySelector('[aria-label="Hop Chain"]'),label=kind.querySelector('span');
                    return {box:box(row),kind:box(kind).slice(0,2),kindText:label.textContent,
                        kindCut:label.scrollWidth>label.clientWidth,value:box(row.querySelector('[data-bridge-hop-value]')),
                        spill:row.scrollWidth-row.clientWidth,
                        keys:[...row.querySelectorAll('button[title]')].map((b)=>[b.title,Math.round(b.getBoundingClientRect().right),b.disabled])};
                }),
                spill:dialog.scrollWidth-dialog.clientWidth};
        })()`);
    const chain = await hops();
    assert.deepEqual(
        chain.rows.map((r) => [r.kindText, r.kindCut, r.spill]),
        [
            ["Node", false, 0],
            ["Resource (SSH)", false, 0],
            ["Proxy", false, 0],
        ],
        "each hop shows its kind whole and keeps its content inside its line",
    );
    for (const [i, row] of chain.rows.entries()) {
        assert.deepEqual(row.box, chain.name, `hop ${i + 1} is one line, flush with the name field on both sides`);
        assert.deepEqual(row.kind, chain.rows[0].kind, `hop ${i + 1}'s kind stands in the column of the others`);
        assert.deepEqual(
            row.value.slice(0, 2),
            chain.rows[0].value.slice(0, 2),
            `hop ${i + 1}'s value stands in the column of the others`,
        );
    }
    assert.deepEqual(
        chain.rows.map((r) => r.keys.map(([title, , disabled]) => [title, disabled])),
        [
            [
                ["Move up", true],
                ["Move down", true],
                ["Remove hop", false],
            ],
            [
                ["Move up", true],
                ["Move down", false],
                ["Remove hop", false],
            ],
            [
                ["Move up", false],
                ["Move down", true],
                ["Remove hop", false],
            ],
        ],
        "a node stays the first hop",
    );
    assert.equal(new Set(chain.rows.map((r) => r.keys.map(([, right]) => right).join())).size, 1, "the keys line up");
    await resize(375, 812, true);
    const phone = await hops();
    assert.ok(
        phone.spill === 0 && phone.rows.every((r) => r.spill === 0 && r.value[1] - r.value[0] > 250),
        `a phone gives a hop's value a line of its own (${JSON.stringify(phone.rows)})`,
    );
    await resize(1440, 900);
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role=dialog]')`, "Escape closes the bridge form");

    // An organization's bridge form offers a Tor preset: its own SOCKS username, default and strict; the global form does not
    await open("/organizations/101/bridges");
    const create = `[...document.querySelectorAll('[data-main-surface] button')].find((e)=>e.textContent.trim()==="New Bridge")`;
    await wait(`!!${create}`, "the organization's bridges");
    await evaluate(`${create}.click()`);
    await wait(`!!${inDialog("Use Tor preset")}`, "the Tor preset");
    await evaluate(`${inDialog("Use Tor preset")}.click()`);
    assert.deepEqual(
        await evaluate(`(()=>{const d=document.querySelector('[role=dialog]');return {
            proxy:[...d.querySelectorAll('[data-bridge-hop] input')].map((e)=>e.value),
            on:[...d.querySelectorAll('[role=switch]')].map((e)=>e.getAttribute("aria-checked"))}})()`),
        { proxy: ["socks5h://org101:x@127.0.0.1:9050"], on: ["true", "true", "false"] },
        "the preset fills the proxy hop and turns on default and strict",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role=dialog]')`, "Escape closes the organization's bridge form");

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
