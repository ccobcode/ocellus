// - a fingerprint rule's own detail page (syntax highlighted) and the two-gate intake workflow, whose ledger searches and
//   counts its tabs on the server;
import assert from "node:assert/strict";
import { intakeAsks } from "../fixtures/rules.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // Fingerprint rule detail subpage with syntax highlighting and the two-gate intake workflow
    const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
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
            `!![...document.querySelectorAll('[data-left-sidebar] a[href="/exclusions"]')].find((e)=>e.getClientRects().length>0&&e.getAttribute("aria-current")==="page")`,
        ),
        true,
        "fingerprint detail subpage keeps Rules highlighted in the left sidebar",
    );
    await wait(
        `!!${main}?.querySelector('[data-fingerprint-dsl] [data-highlighted="true"] span[class*="text-syn-"]')`,
        "fingerprint rule DSL renders syntax-highlighted tokens on the detail subpage",
    );
    await evaluate(`${main}?.querySelector('header button:has(.lucide-arrow-left)')?.click()`);
    await wait(
        `location.pathname === "/fingerprints" && !!${main}?.querySelector('[data-fingerprints-view="rules"]')`,
        "fingerprint detail back button returns to /fingerprints",
    );

    // Open the fingerprint intakes from the Fingerprints header, approve intake #901, verify highlighted diff & collision
    // guard, allow the override and install the reviewed sha256
    await evaluate(`${main}?.querySelector('header a[href="/learning/fingerprints"]')?.click()`);
    await wait(
        `location.pathname === "/learning/fingerprints" && ${main}?.querySelector('[data-fingerprints-view]')?.getAttribute('data-fingerprints-view') === 'intakes' && ${main}?.querySelectorAll('[data-fp-intake-row]').length === 1`,
        "Fingerprints header entry opens /learning/fingerprints with the pending intake",
    );
    assert.equal(
        await evaluate(
            `!![...document.querySelectorAll('[data-left-sidebar] a[href="/learning/fingerprints"]')].find((e)=>e.getClientRects().length>0&&e.getAttribute("aria-current")==="page") && !${main}?.querySelector('header button:has(.lucide-arrow-left)')`,
        ),
        true,
        "/learning/fingerprints is the first page of the sidebar's Learning: Learning highlighted, no back pill",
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
}
