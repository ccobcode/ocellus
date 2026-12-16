// - the Expkit rule catalog, a rule's own detail page (syntax highlighted) and the two-gate intake workflow, whose ledger
//   searches and counts its tabs on the server;
// - the sessions frame (/sessions) and an organization's sessions sub-page (/organizations/<id>/sessions), both entered from
//   their sidebar's Sessions ›: the frame's sidebar lists the top-level sessions outside every organization (unlisted, such as
//   the Expkit Author's in the Rule Lab workspace; each row's hint names the workspace), the sub-page's the organization's team
//   rosters and its sessions, the main card the chosen session, the back pill goes up to the console or the organization;
//   the review's session link opens there in developer mode, an organization's session moves to its sub-page.
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { intakeAsks } from "../fixtures/rules.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open }) {
    // Expkit rule catalog, dedicated rule detail subpage with syntax highlighting, and the two-gate intake workflow
    const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
    await open("/expkit");
    await wait(`${main}?.querySelectorAll('tbody tr').length === 2`, "expkit lists built-in and custom rules");
    assert.equal(
        await evaluate(`${main}?.querySelector('[role=alert]')?.innerText.includes('bad-draft-rule')`),
        true,
        "broken rule validation notice is shown above the expkit table",
    );
    await evaluate(
        `[...(${main}?.querySelectorAll('fieldset button[aria-pressed]') ?? [])].find((b) => /Built-in|内置/.test(b.textContent))?.click()`,
    );
    await wait(
        `${main}?.querySelectorAll('tbody tr').length === 1`,
        "source filter narrows expkit table to built-in rules",
    );
    await evaluate(`${main}?.querySelector('tbody a[href="/expkit/sample-builtin-check"]')?.click()`);
    await wait(
        `location.pathname === "/expkit/sample-builtin-check" && !!${main}?.querySelector('[data-expkit-detail="sample-builtin-check"]') && ${main}?.innerText.includes('python3 /rule/main.py')`,
        "clicking rule ID drills into dedicated rule detail subpage",
    );
    assert.equal(
        await evaluate(
            `!![...document.querySelectorAll('[data-left-sidebar] a[href="/exclusions"]')].find((e)=>e.getClientRects().length>0&&e.getAttribute("aria-current")==="page")`,
        ),
        true,
        "rule detail subpage keeps Rules highlighted in the left sidebar",
    );
    assert.deepEqual(
        await evaluate(
            `(() => { const t = ${main}.innerText; return { fp: t.includes('http.body.title="SampleApp"'), env: t.includes('API_TOKEN'), port: t.includes('oob') }; })()`,
        ),
        { fp: true, env: true, port: true },
        "expkit detail subpage shows fingerprint DSL, env variables and OOB ports",
    );
    await wait(
        `!!${main}?.querySelector('[data-rule-source] [data-highlighted="true"] span[class*="text-syn-"]')`,
        "profile.yaml renders syntax-highlighted tokens on the rule detail subpage",
    );
    await evaluate(
        `[...(${main}?.querySelectorAll('[data-rule-source] [role="tab"]') ?? [])].find((b) => b.textContent.includes('main.py'))?.dispatchEvent(new MouseEvent("mousedown",{bubbles:true,button:0}))`,
    );
    await wait(
        `!!${main}?.querySelector('[data-rule-source] [data-highlighted="true"] .text-syn-keyword') && ${main}?.querySelector('[data-rule-source]')?.innerText.includes('+x')`,
        "switching to main.py renders Python keyword highlighting and executable badge",
    );
    await evaluate(`${main}?.querySelector('header button:has(.lucide-arrow-left)')?.click()`);
    await wait(
        `location.pathname === "/expkit" && !!${main}?.querySelector('[data-expkit-view="rules"]')`,
        "detail subpage back button returns to /expkit",
    );

    // Two-gate Expkit intake workflow: open the intakes from the Expkit header, approve intake #801, review
    // the server's snapshot (highlighted diff, built-in collision), allow the override and install the reviewed sha256; the
    // first install answers that the draft changed since review, so the console reads the snapshot again before the second
    // succeeds
    await evaluate(`${main}?.querySelector('header a[href="/learning/expkit"]')?.click()`);
    await wait(
        `location.pathname === "/learning/expkit" && ${main}?.querySelector('[data-expkit-view]')?.getAttribute('data-expkit-view') === 'intakes' && ${main}?.querySelectorAll('[data-intake-row]').length === 1`,
        "Expkit header entry opens /learning/expkit with the pending intake",
    );
    assert.equal(
        await evaluate(
            `!![...document.querySelectorAll('[data-left-sidebar] a[href="/learning/fingerprints"]')].find((e)=>e.getClientRects().length>0&&e.getAttribute("aria-current")==="page") && [...${main}.querySelectorAll('[data-section-tabs] a')].map((a)=>a.getAttribute('href')).join() === "/learning/fingerprints,/learning/expkit" && !${main}?.querySelector('header button:has(.lucide-arrow-left)')`,
        ),
        true,
        "/learning/expkit is a page of the sidebar's Learning: Learning highlighted, its two intakes the header's tabs, no back pill",
    );
    // The ledger's search and tab counts are the server's: a keyword nothing matches empties the list (the open tab asked with
    // that keyword), and searching again for one the row matches brings it back
    const searchFor = (text) =>
        evaluate(
            `(()=>{const input=${main}.querySelector('header form input');input.focus();input.select();document.execCommand("insertText",false,${JSON.stringify(text)});input.form.requestSubmit()})()`,
        );
    await searchFor("zzznothing");
    await wait(
        `${main}.querySelectorAll('[data-intake-row]').length === 0`,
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
        `${main}.querySelectorAll('[data-intake-row]').length === 1`,
        "a keyword the intake matches brings it back",
    );
    await evaluate(`${main}?.querySelector('[data-intake-row="801"] [data-title]')?.click()`);
    await wait(
        `!!document.querySelector('[data-intake-review="801"][data-intake-status="pending"]')`,
        "clicking an intake opens the Gate 1 approval dialog",
    );
    writes.length = 0;
    await evaluate(`document.querySelector('[data-intake-approve]')?.click()`);
    await wait(
        `!!document.querySelector('[data-intake-review="801"][data-intake-status="authoring"]') && !!document.querySelector('[data-intake-collision]') && !!document.querySelector('[data-intake-review="801"] [data-highlighted="true"]')`,
        "approving the intake loads the Expkit Author snapshot, highlights the diff, and surfaces the built-in rule collision",
    );
    assert.equal(
        await evaluate(`document.querySelector('[data-intake-install]')?.disabled`),
        true,
        "install button stays disabled while collision is unresolved",
    );
    assert.equal(
        await evaluate(`!document.querySelector('[data-intake-rename-input]')`),
        true,
        "the review installs the reviewed draft as it is: no renaming in the console",
    );
    await evaluate(`document.querySelector('[data-intake-override]')?.click()`);
    await wait(
        `document.querySelector('[data-intake-install]')?.disabled === false`,
        "allowing the override enables installation",
    );
    await evaluate(`document.querySelector('[data-intake-install]')?.click()`);
    await wait(
        `!!document.querySelector('[data-intake-review="801"] [data-intake-snapshot-changed]') && document.querySelector('[data-intake-install]')?.disabled === false`,
        "an install answered intake.snapshotChanged says the draft changed and offers the current snapshot for review",
    );
    await evaluate(`document.querySelector('[data-intake-install]')?.click()`);
    await wait(
        `location.pathname === "/expkit/sample-builtin-check" && !!${main}?.querySelector('[data-expkit-detail="sample-builtin-check"]')`,
        "confirming install writes rule and navigates to the installed rule's detail subpage",
    );
    const installCalls = writes.filter((w) => w.method === "POST" && w.path === "/api/v1/expkit/intakes/801/install");
    assert.equal(installCalls.length, 2, "the install was sent again after the snapshot was read again");
    assert.deepEqual(
        installCalls.at(-1)?.body,
        { sha256: "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789", allow_override: true },
        "install pins the reviewed snapshot by its sha256 and carries the override",
    );

    // The author session lives in the Rule Lab workspace, which no organization hosts: in developer mode the review links it
    // into the sessions frame (/sessions), shaped like an organization's: its sidebar lists every workspace's top-level sessions
    // (no organization grouping, each row's hint names its workspace), its main card the chosen session's timeline
    fixture.developer = true;
    await open("/learning/expkit");
    // Intake #801 is installed by now: the All tab (the last) lists it
    await evaluate(`${main}?.querySelector('[data-filter-row] fieldset button:last-of-type')?.click()`);
    await wait(
        `!!${main}?.querySelector('[data-intake-row="801"]')`,
        "the intakes' All tab lists the installed intake",
    );
    await evaluate(`${main}?.querySelector('[data-intake-row="801"] [data-title]')?.click()`);
    await wait(
        `!!document.querySelector('[role=dialog] a[data-intake-session][href="/sessions/1301"]')`,
        "in developer mode the review links the author session into the sessions frame",
    );
    await evaluate(`document.querySelector('[role=dialog] a[data-intake-session]').click()`);
    const shown = (id, text) =>
        `location.pathname === "/sessions/${id}" && document.querySelector('[data-sessions-shell] [data-session-id="${id}"] [data-feed-scroll]')?.innerText.includes(${JSON.stringify(text)})`;
    await wait(shown(1301, "Drafted and validated"), "the sessions frame shows the author session's timeline");
    const sidebarRows = `[...document.querySelectorAll('[data-sessions-shell] [data-left-sidebar] [data-session-row] button[title]')]`;
    assert.deepEqual(
        await evaluate(`${sidebarRows}.filter((b)=>!b.title.startsWith("Earlier"))
                .map((b)=>[b.title.split("\\n")[0],b.title.split("\\n")[1].split(" · ")[1],b.getAttribute("aria-current")==="page"]).sort()`),
        [["Author sample-builtin-check", "Rule Lab", true]],
        "the sessions sidebar lists the sessions outside organizations with their Role and workspace, the shown one current",
    );
    // The sidebar is the workspace sidebar's sessions group: its head, then the rows, at the same sizes
    assert.deepEqual(
        await evaluate(`(()=>{const nav=document.querySelector('[data-sessions-shell] [data-left-sidebar] nav');const sec=nav.querySelector('section');
                const head=sec.firstElementChild;const row=sec.querySelector('[data-session-row]');
                return {head:[head.getBoundingClientRect().height,getComputedStyle(head.firstElementChild).fontSize],row:row.getBoundingClientRect().height}})()`),
        { head: [24, "13px"], row: 32 },
        "the sessions sidebar's group head and rows have the workspace sidebar's sizes",
    );
    // Fifty rows come first; scrolling to the end loads the rest
    assert.equal(await evaluate(`${sidebarRows}.length`), 50, "the sessions sidebar loads its first batch of fifty");
    await evaluate(`document.querySelector('[data-sessions-shell] [data-sessions-more]').scrollIntoView()`);
    await wait(
        `${sidebarRows}.length === 61 && !document.querySelector('[data-sessions-shell] [data-sessions-more]')`,
        "scrolling the sessions sidebar to its end loads the next batch until all are there",
    );
    await evaluate(`${sidebarRows}.find((b)=>b.title.startsWith("Earlier session 1\\n")).click()`);
    await wait(
        `location.pathname === "/sessions/3001" && ${sidebarRows}.find((b)=>b.title.startsWith("Earlier session 1\\n"))?.getAttribute("aria-current") === "page"`,
        "a sidebar row shows its session in place",
    );
    await evaluate(`document.querySelector('[data-sessions-shell] [data-workspace-back]').click()`);
    // The intakes it came from are a console page, shallower than the sessions frame: Back returns there
    await wait(
        `location.pathname === "/learning/expkit"`,
        "the sessions frame's Back returns to the console page it came from",
    );
    await open("/sessions");
    await wait(
        `/^\\/sessions\\/\\d+$/.test(location.pathname) && !!document.querySelector('[data-sessions-shell] [data-left-sidebar] [data-session-row] button[aria-current="page"]')`,
        "/sessions opens the first session of its sidebar",
    );
    // An organization's session is not looked at here: the frame hands it to its organization's sessions sub-page
    await open("/sessions/1011");
    await wait(
        `location.pathname === "/organizations/101/sessions/1011" && location.search === ""`,
        "an organization's session opened in the sessions frame moves to its organization's sessions sub-page",
    );
    fixture.developer = false;
}
