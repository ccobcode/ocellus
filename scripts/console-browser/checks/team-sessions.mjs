// - the left sidebar's Team roster patrols between running team sessions (planner, resident, workers);
// - a failed team session's banner retries the round;
// - deleting a team session purges it (the team replaces it), it never goes to the trash;
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";
import { writes } from "../server.mjs";

export default async function ({ evaluate, wait, open, press, WS }) {
    // Running team sessions: the left sidebar Team roster patrols between planner, resident and workers.
    fixture.advancing = true;
    await open(`${WS}/sessions/1098`);
    // Left sidebar Team roster lists planner + resident + running workers for instant patrolling; StatusLine stays pure.
    await wait(
        `document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row]').length>=5 && !!document.querySelector('[data-session-id="1098"] [data-status-capsule]')`,
        "Team roster lists standing members and running workers live in the sidebar and planner session renders StatusLine",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row] button[aria-label]')].map(b=>b.getAttribute('aria-label'))`,
        ),
        [
            "Delete Background task run",
            "Delete Release readiness plan",
            "Delete Recon specialist",
            "Stop Worker B run",
            "Delete Worker B run",
            "Stop Worker A run",
            "Delete Worker A run",
            "Delete Failed audit worker",
            "Delete Paused audit run",
        ],
        "running team sessions offer Stop and Delete, the others Delete (never Archive)",
    );
    assert.equal(
        await evaluate(`document.querySelector('[data-session-id="1098"] button[aria-label="Rewrite and resend"]')`),
        null,
        "team sessions omit Rewrite and resend (rewriting would archive the session)",
    );
    assert.equal(
        await evaluate(`document.querySelector('[data-status-capsule] [data-status-tasks-count]')`),
        null,
        "StatusLine capsule does not render a team task counter",
    );
    await evaluate(`document.querySelector('[data-status-capsule]').click()`);
    await wait(`!!document.querySelector('[data-slot="popover-content"]')`, "StatusLine popover opens");
    assert.equal(
        await evaluate(`document.querySelector('[data-status-tasks]')`),
        null,
        "StatusLine popover stays focused on current session telemetry",
    );
    await press("Escape", "Escape", 27);
    await wait(`!document.querySelector('[data-slot="popover-content"]')`, "StatusLine popover closes");

    // Patrol directly between running workers from the left sidebar Team roster.
    await evaluate(
        `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row] button')].find(b=>b.textContent.includes("Worker A run"))?.click()`,
    );
    await wait(
        `location.pathname==="/organizations/101/sessions/1101"`,
        "clicking Worker A in sidebar Team roster opens execution session 1101",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row] button')].find(b=>b.textContent.includes("Worker B run"))?.click()`,
    );
    await wait(
        `location.pathname==="/organizations/101/sessions/1102"`,
        "clicking Worker B in sidebar Team roster switches straight to sibling worker 1102",
    );
    // Opening a failed team session lets FailureBanner retry the round directly via POST /sessions/1096/retry.
    writes.length = 0;
    await open(`${WS}/sessions/1096`);
    await wait(
        `[...document.querySelectorAll('[data-session-id="1096"] button')].some(b=>b.textContent.trim()==="Retry this round")`,
        "failed team session FailureBanner offers Retry this round",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-session-id="1096"] button')].find(b=>b.textContent.trim()==="Retry this round").click()`,
    );
    await wait(
        `![...document.querySelectorAll('[data-session-id="1096"] button')].some(b=>b.textContent.trim()==="Retry this round")`,
        "retrying failed team session 1096 clears its failure banner",
    );
    assert.ok(
        writes.some((w) => w.method === "POST" && w.path === "/api/v1/agent/sessions/1096/retry"),
        "FailureBanner on a failed team session calls POST /sessions/1096/retry",
    );
    // A team session is deleted for good once the undo window closes (the team replaces it), never trashed.
    writes.length = 0;
    await evaluate(`document.querySelector('[data-team-roster] button[aria-label="Delete Worker A run"]').click()`);
    await wait(
        `!document.querySelector('[data-team-roster] button[aria-label="Delete Worker A run"]')`,
        "the deleted team session leaves the roster at once",
    );
    for (let i = 0; i < 100 && !writes.some((w) => w.method === "DELETE"); i++)
        await new Promise((r) => setTimeout(r, 100));
    assert.deepEqual(
        writes.filter((w) => w.method === "DELETE").map((w) => w.path + w.search),
        ["/api/v1/agent/sessions/1101?purge=true"],
        "deleting a team session purges it after the undo window",
    );
    fixture.advancing = false;
}
