// - a fingerprint rule's own detail page (syntax highlighted) and the two-gate intake workflow, whose ledger searches and
//   counts its tabs on the server;
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { intakeAsks } from "../fixtures/rules.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // Fingerprint rule detail subpage with syntax highlighting and the two-gate intake workflow
    const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
    fixture.openIntakes = true;
    await open("/fingerprints");
    await wait(
        `${main}?.querySelectorAll('tbody tr').length === 1 && !!${main}?.querySelector('tbody a[href="/fingerprints/301"]')`,
        "fingerprints list links to rule detail subpage",
    );
    await evaluate(`${main}?.querySelector('tbody a[href="/fingerprints/301"]')?.click()`);
    await wait(
        `location.pathname === "/fingerprints/301" && !!${main}?.querySelector('[data-fingerprint-detail="301"]')`,
        "clicking fingerprint name drills into dedicated detail subpage",
    );
    assert.equal(
        await evaluate(
            `!![...document.querySelectorAll('[data-left-sidebar] a[href="/fingerprints"]')].find((e)=>e.getClientRects().length>0&&e.getAttribute("aria-current")==="page")`,
        ),
        true,
        "fingerprint detail subpage keeps Fingerprints highlighted in the left sidebar",
    );
    await wait(
        `!!${main}?.querySelector('[data-fingerprint-dsl] [data-highlighted="true"] span[class*="text-syn-"]')`,
        "fingerprint rule DSL renders syntax-highlighted tokens on the detail subpage",
    );
    await evaluate(`document.querySelector('[data-breadcrumb] a[href="/fingerprints"]').click()`);
    await wait(
        `location.pathname === "/fingerprints" && !!${main}?.querySelector('[data-fingerprints-view="rules"]')`,
        "the breadcrumb returns to /fingerprints",
    );

    // Open the fingerprint intakes from the catalog's tab, approve intake #901, verify highlighted diff & collision
    // guard, allow the override and install the reviewed sha256
    const ruleTabs = `[...document.querySelectorAll('[data-frame-tabs] a')].map((a)=>[a.getAttribute("href"),a.getAttribute("aria-current")==="page",a.querySelector('[data-slot="badge"]')?.title??null])`;
    await wait(`!!document.querySelector('[data-frame-tabs] [data-slot="badge"]')`, "the count of open intakes");
    assert.deepEqual(
        await evaluate(ruleTabs),
        [
            ["/fingerprints", true, null],
            ["/fingerprints/intakes", false, "1 intake open"],
        ],
        "the catalog has its intakes on the tab beside it, the open ones counted",
    );
    await evaluate(`document.querySelector('[data-frame-tabs] a[href="/fingerprints/intakes"]').click()`);
    await wait(
        `location.pathname === "/fingerprints/intakes" && ${main}?.querySelector('[data-fingerprints-view]')?.getAttribute('data-fingerprints-view') === 'intakes' && ${main}?.querySelectorAll('[data-fp-intake-row]').length === 1`,
        "the tab opens /fingerprints/intakes with the pending intake",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-page-tabs] a[href^="/fingerprints"]')].filter((e)=>e.getClientRects().length>0).map((e)=>[e.getAttribute("href"),e.getAttribute("aria-current"),e.querySelector('[data-nav-badge]')?.title??null])`,
        ),
        [["/fingerprints", "page", "1 intake open"]],
        "the intakes belong to Fingerprints, the one tab among the rules, which counts the open ones",
    );
    // The ledger's search and tab counts are the server's: a keyword nothing matches empties the list (the open tab asked with
    // that keyword), and searching again for one the row matches brings it back
    const searchFor = (text) =>
        evaluate(
            `(()=>{const input=${main}.querySelector('header form input');input.focus();input.select();document.execCommand("insertText",false,${JSON.stringify(text)});input.form.requestSubmit()})()`,
        );
    await searchFor("zzznothing");
    await wait(
        `${main}.querySelectorAll('[data-fp-intake-row]').length === 0`,
        "a keyword nothing matches empties the intake ledger",
    );
    const asked = (what) =>
        intakeAsks
            .filter((a) => a.what === what)
            .map((a) => Object.fromEntries(new URLSearchParams(a.query)))
            .find((a) => a.q === "zzznothing");
    assert.equal(
        asked("list")?.status,
        "pending,authoring",
        "the open tab asks the server for its list with the keyword",
    );
    assert.ok(
        asked("counts") && !asked("counts").status,
        "the tab counts ask the server with the keyword and no status",
    );
    await searchFor("sampleapp");
    await wait(
        `${main}.querySelectorAll('[data-fp-intake-row]').length === 1`,
        "a keyword the intake matches brings it back",
    );
    await evaluate(`${main}?.querySelector('[data-fp-intake-row="901"] [data-title]')?.click()`);
    await wait(
        `!!document.querySelector('[data-fp-intake-review="901"][data-fp-intake-status="pending"]')`,
        "clicking a fingerprint intake opens the Gate 1 approval dialog",
    );
    writes.length = 0;
    await evaluate(`document.querySelector('[data-fp-intake-approve]')?.click()`);
    await wait(
        `!!document.querySelector('[data-fp-intake-review="901"][data-fp-intake-status="authoring"]') && !!document.querySelector('[data-fp-intake-collision]') && !!document.querySelector('[data-fp-intake-review="901"] [data-highlighted="true"]')`,
        "approving the fingerprint intake loads the Fingerprint Author snapshot, highlights the DSL diff, and surfaces the name collision",
    );
    assert.equal(
        await evaluate(`document.querySelector('[data-fp-intake-install]')?.disabled`),
        true,
        "fingerprint install button stays disabled while collision is unresolved",
    );
    await evaluate(`document.querySelector('[data-fp-intake-override]')?.click()`);
    await wait(
        `document.querySelector('[data-fp-intake-install]')?.disabled === false`,
        "allowing the fingerprint override enables installation",
    );
    await evaluate(`document.querySelector('[data-fp-intake-install]')?.click()`);
    await wait(
        `location.pathname === "/fingerprints/301" && !!${main}?.querySelector('[data-fingerprint-detail="301"]')`,
        "confirming fingerprint install navigates to the rule it overwrote",
    );
    const fpInstallCall = writes.find(
        (w) => w.method === "POST" && w.path === "/api/v1/fingerprints/intakes/901/install",
    );
    assert.deepEqual(
        fpInstallCall?.body,
        { sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", allow_override: true },
        "fingerprint install pins the reviewed snapshot by its sha256 and carries the override",
    );
    fixture.openIntakes = false;
}
