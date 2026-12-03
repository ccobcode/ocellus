// - the hosts ledger has a List / Derivation view switch (kept in the address as view=derivation); the derivation view
//   draws the organization's hosts growing from its seeds, one generation per column, and drops the filters that would cut
//   the tree (kind, source, network);
// - a click selects a host without moving anything: the card names it, the way it came (organization, seed, ..., the host)
//   and its other sources; a ring opens its group in place; the header search reveals the hosts it finds; the root ledger
//   hangs every organization under one root.
import assert from "node:assert/strict";
import { errors } from "../chrome.mjs";

export default async function ({ evaluate, wait, open }) {
    const errorsBefore = errors.length;
    const view = `document.querySelector('[data-host-derivation]')`;
    const card = `${view}?.querySelector('[data-derivation-card]')`;
    const nodes = `[...document.querySelectorAll('[data-derivation-node]')].map((b)=>b.getAttribute('data-derivation-node'))`;
    const pick = (key) => evaluate(`document.querySelector('[data-derivation-node="${key}"]').click()`);

    await open("/organizations/101/hosts");
    await wait(
        `[...document.querySelectorAll('[data-main-surface] button,[data-main-surface] [role=radio]')].some((b)=>b.textContent.trim()==="Derivation")`,
        "the hosts ledger's view switch",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button,[data-main-surface] [role=radio]')].find((b)=>b.textContent.trim()==="Derivation").click()`,
    );
    await wait(`new URLSearchParams(location.search).get("view")==="derivation"&&!!${card}`, "the derivation view");
    const filters = await evaluate(
        `[...document.querySelectorAll('[data-main-surface] [data-ledger-slot]')].map((e)=>e.textContent.trim()).join("|")`,
    );
    assert.ok(
        !/\bIP\b/.test(filters) && !filters.includes("Source"),
        `the tree drops the kind and source filters (${filters})`,
    );
    assert.deepEqual(
        (await evaluate(nodes)).sort(),
        [
            "o:101",
            "h:101:931",
            "h:101:932",
            "h:101:912",
            ...Array.from({ length: 8 }, (_, i) => `h:101:${940 + i}`),
            "ring:h:101:931",
            "ring:o:101",
        ].sort(),
        "the seeds that led somewhere, what they led to (eight at first, by name), a ring for the rest and one for the idle seeds",
    );
    assert.equal(
        await evaluate(`${card}.getAttribute('data-derivation-card')`),
        "o:101",
        "nothing selected: the root's card",
    );

    // A click selects: the card names the host, the way it came and its other source; the address stays
    const before = await evaluate(`location.href`);
    await pick("h:101:912");
    await wait(`${card}?.getAttribute('data-derivation-card')==="h:101:912"`, "selecting a derived host");
    const chosen = await evaluate(`(()=>{const c=${card};const sec=(i)=>[...c.querySelectorAll('section')][i];
        return {sections:[...c.querySelectorAll('section h3')].map((h)=>h.textContent.trim()),
            lineage:[...sec(0).querySelectorAll('button')].map((b)=>b.textContent.trim()),
            also:[...sec(1).querySelectorAll('button')].map((b)=>b.textContent.trim())}})()`);
    assert.deepEqual(
        chosen,
        {
            sections: ["Came from", "Also from1"],
            lineage: ["Workspace A", "shop.example.test", "203.0.113.10a"],
            also: ["www.example.test"],
        },
        "the card: the way the host came (each step with its relation) and its other source",
    );
    assert.equal(await evaluate(`location.href`), before, "selecting changes nothing but the card");

    // A ring opens its group in place
    await pick("ring:h:101:931");
    await wait(
        `!(${nodes}).includes("ring:h:101:931")&&(${nodes}).includes("h:101:949")&&(${nodes}).includes("h:101:933")`,
        "the ring opening in place",
    );

    // The header search reveals what it finds, folded or not
    await evaluate(`(()=>{const f=document.querySelector('[data-main-surface] form[aria-label]');const i=f.querySelector('input');
        i.focus();document.execCommand("insertText",false,"idle-two");f.requestSubmit()})()`);
    await wait(
        `(${nodes}).includes("h:101:935")&&!(${nodes}).includes("ring:o:101")`,
        "the search revealing an idle seed",
    );

    // Back to the list: the table, and the address forgets the view
    await evaluate(
        `[...document.querySelectorAll('[data-main-surface] button,[data-main-surface] [role=radio]')].find((b)=>b.textContent.trim()==="List").click()`,
    );
    await wait(
        `!${view}&&!new URLSearchParams(location.search).has("view")&&!!document.querySelector('[data-main-surface] table')`,
        "the list again",
    );

    // The root ledger: every organization under one root
    await open("/hosts?view=derivation");
    await wait(`!!${card}`, "the root ledger's derivation");
    const roots = await evaluate(`${nodes}.filter((k)=>!k.startsWith("h:")&&!k.startsWith("ring:"))`);
    assert.deepEqual(roots.sort(), ["all", "o:101", "o:102"], "the root ledger hangs each organization under one root");
    assert.deepEqual(errors.slice(errorsBefore), [], "the derivation view throws nothing");
}
