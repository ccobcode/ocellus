// - workspace sidebar separates the live Team roster (standing pinned members + active/attention sessions, grouped per
//   team, plus a temporary viewing row when inspecting a completed historical team run) from user Sessions;
// - standing team sessions omit the chat header back button while ephemeral team runs and child sessions keep it;
import assert from "node:assert/strict";
import { send } from "../chrome.mjs";

export default async function ({ sessionId, evaluate, wait, open, WS, settles }) {
    // Sidebar self-consistent Team roster vs pure user Sessions and standing vs ephemeral team session headers:
    // 1. User Sessions section holds only user conversations; Team roster holds standing pinned members (planner + resident),
    //    active/idle sessions, and attention sessions (paused + failed), grouped per team, excluding plain stopped ephemeral runs (1097).
    await send(
        "Emulation.setDeviceMetricsOverride",
        { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false },
        sessionId,
    );
    await open(`${WS}/sessions/1011`);
    await wait(
        `document.querySelector('[data-left-sidebar]')?.textContent.includes("Console checks") && !!document.querySelector('[data-left-sidebar] [data-team-roster]')`,
        "user session and live team roster in sidebar",
    );
    const sidebarText = await evaluate(`document.querySelector('[data-left-sidebar]')?.textContent ?? ""`);
    assert.ok(
        !sidebarText.includes("Finished audit run"),
        "plain stopped ephemeral team sessions stay out of the live sidebar roster",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] section[aria-label="Sessions"] [data-session-row]')].map(r=>r.textContent.includes("Release readiness plan")?"planner":r.textContent.includes("Console checks")?"user":"other")`,
        ),
        ["user"],
        "Sessions section contains only user conversations (no planner or background team sessions)",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row]')].map(r=>{
                const t=r.textContent;
                if(t.includes("Background task run"))return "active-worker";
                if(t.includes("Release readiness plan"))return "planner";
                if(t.includes("Recon specialist"))return "resident";
                if(t.includes("Paused audit run"))return "paused";
                if(t.includes("Failed audit worker"))return "failed";
                return "other";
            })`,
        ),
        ["active-worker", "planner", "resident", "failed", "paused"],
        "Team roster lists active workers, standing pinned members (planner + resident), and attention sessions (failed + paused)",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster]')].map(s=>s.getAttribute('aria-label'))`,
        ),
        ["Ops Runner", "Research Team"],
        "each active team renders as its own sidebar section titled by the team's name",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] section[aria-label="Sessions"] [data-session-row] button[aria-label]')].map(b=>b.getAttribute('aria-label'))`,
        ),
        ["Archive Console checks", "Delete Console checks"],
        "user sessions keep archive and delete row actions",
    );
    assert.deepEqual(
        await evaluate(
            `[...document.querySelectorAll('[data-left-sidebar] [data-team-roster] [data-session-row] button[aria-label]')].map(b=>b.getAttribute('aria-label'))`,
        ),
        [
            "Delete Background task run",
            "Delete Release readiness plan",
            "Delete Recon specialist",
            "Delete Failed audit worker",
            "Delete Paused audit run",
        ],
        "stopped team sessions offer only Delete (never Archive)",
    );
    assert.ok(!sidebarText.includes("Automator"), "Automator heading is not shown in the sidebar");
    assert.equal(
        await evaluate(
            `document.querySelector('[data-left-sidebar] section[aria-label="Sessions"] span')?.textContent?.trim()`,
        ),
        "Sessions",
        "workspace sidebar session heading is Sessions",
    );

    // A team group and Sessions fold from their heads: a folded group writes its row count after its name and keeps only the
    // row of the session on screen; the folds are remembered for the workspace across a reload, and clicking again opens them.
    const sidebarGroup = (label) =>
        `[...document.querySelectorAll('[data-left-sidebar] section[aria-label="${label}"]')].find((s)=>s.getClientRects().length>0)`;
    const groupFold = (label) =>
        evaluate(`(()=>{
            const s=${sidebarGroup(label)};
            const head=s?.firstElementChild?.querySelector('button[aria-expanded]');
            return s?{expanded:head?.getAttribute('aria-expanded')??null,
                count:head?.querySelector('[data-section-count]')?.textContent??null,
                rows:[...s.querySelectorAll('[data-session-row]')].map((r)=>r.querySelector('span[title]')?.title)}:null;
        })()`);
    const folds = async () => ({ team: await groupFold("Research Team"), sessions: await groupFold("Sessions") });
    const toggleFold = (label) =>
        evaluate(`${sidebarGroup(label)}.firstElementChild.querySelector('button[aria-expanded]').click()`);
    const unfolded = await folds();
    assert.deepEqual(
        [unfolded.team?.expanded, unfolded.team?.count, unfolded.team?.rows.length, unfolded.sessions],
        ["true", null, 4, { expanded: "true", count: null, rows: ["Console checks"] }],
        `a team group and Sessions start open, without a count (${JSON.stringify(unfolded)})`,
    );
    await open(`${WS}/sessions/1098`);
    await wait(
        `${sidebarGroup("Research Team")}?.querySelectorAll('[data-session-row]').length===4`,
        "the Research Team roster beside its planner's session",
    );
    await toggleFold("Research Team");
    await toggleFold("Sessions");
    const foldedOnPlanner = {
        team: { expanded: "false", count: "4", rows: ["Release readiness plan"] },
        sessions: { expanded: "false", count: "1", rows: [] },
    };
    await settles(
        folds,
        foldedOnPlanner,
        "folded, a team group keeps the row of the session on screen and Sessions none, each with its row count",
    );
    assert.ok(
        await evaluate(
            `!!${sidebarGroup("Research Team")}.querySelector('[data-session-row] button[aria-current="page"]')`,
        ),
        "the row a folded team group keeps is the current session's",
    );
    assert.equal((await groupFold("Ops Runner"))?.expanded, "true", "folding one group leaves the other teams open");
    await open(`${WS}/sessions/1098`);
    await wait(`!!${sidebarGroup("Research Team")}`, "the Research Team roster after a reload");
    await settles(folds, foldedOnPlanner, "the folds are kept across a reload");
    await open(`${WS}/sessions/1011`);
    await wait(`!!${sidebarGroup("Research Team")}`, "the Research Team roster beside a user session");
    await settles(
        folds,
        {
            team: { expanded: "false", count: "4", rows: [] },
            sessions: { expanded: "false", count: "1", rows: ["Console checks"] },
        },
        "folded Sessions keep the current user session's row, a folded team group without it keeps none",
    );
    await toggleFold("Research Team");
    await toggleFold("Sessions");
    await settles(folds, unfolded, "clicking a folded head again opens the group with all its rows");
    await open(`${WS}/sessions/1011`);
    await wait(`!!${sidebarGroup("Research Team")}`, "the Research Team roster after a reload");
    await settles(folds, unfolded, "opened groups stay open across a reload");

    // 2. Team sessions have no chat-area back button (the sessions sub-page's back pill is the one way out) and still show
    //    team · role facts; a historical ephemeral team session is a temporary viewing row that clears when another is chosen.
    for (const id of ["1098", "1095", "1097"]) {
        await open(`${WS}/sessions/${id}`);
        await wait(`!!document.querySelector('[data-session-id="${id}"] header h1')`, `team session ${id} header`);
        assert.equal(
            await evaluate(`document.querySelector('[data-team-session-back]')`),
            null,
            `team session ${id} has no chat header back button`,
        );
    }
    assert.ok(
        (await evaluate(`document.querySelector('[data-session-id="1097"] header')?.textContent ?? ""`)).includes(
            "Research Team",
        ),
        "a team session header shows team facts",
    );
    await wait(
        `!!document.querySelector('[data-left-sidebar] section[aria-label="Research Team"] [data-team-viewing] [aria-current="page"]')`,
        "historical team session appears as a temporary focused row under its owning team's section",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-left-sidebar] section[aria-label="Sessions"] [data-session-row] button')].find(b=>b.textContent.includes("Console checks")).click()`,
    );
    await wait(
        `location.pathname==="/organizations/101/sessions/1011" && !document.querySelector('[data-left-sidebar] [data-team-viewing]')`,
        "choosing another session removes the temporary viewing row from the sidebar",
    );

    // Leaving a child session by the sessions sub-page's back pill lands on a clean organization URL, never trapped in chat.
    await open(`${WS}/sessions/1012`);
    await wait(`!!document.querySelector('[data-child-session-back]')`, "child session view");
    await evaluate(
        `[...document.querySelectorAll('[data-workspace-back]')].find(b=>b.getClientRects().length>0).click()`,
    );
    await wait(
        `location.pathname==="/organizations/101" && location.search==="" && !document.querySelector('[data-left-sidebar] [data-session-row]')`,
        "the back pill from a child session goes up to the organization, whose sidebar lists no sessions",
    );

    // Independent content tab covering a session yields immediately when clicking the session in the left sidebar.
    await evaluate(`localStorage.setItem('ocellus-content-tabs',JSON.stringify({101:{
        tabs:[{kind:'file',path:'/project/tables.md'}],own:[0],main:0,side:null,hidden:false}}))`);
    await open(`${WS}/sessions/1011`);
    await wait(
        `!!document.querySelector('.md[data-md-size=sm] table[aria-label="Authored table"]')`,
        "independent content tab covering session",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-left-sidebar] section[aria-label="Sessions"] [role=button], [data-left-sidebar] section[aria-label="Sessions"] a, [data-left-sidebar] section[aria-label="Sessions"] button')].find(e=>e.getClientRects().length>0&&e.textContent.includes("Console checks")).click()`,
    );
    await wait(
        `[...document.querySelectorAll('[data-feed-scroll]')].some(e=>e.getClientRects().length>0)`,
        "clicking active session in sidebar dismisses covering content tab and shows session feed",
    );
    await evaluate(`localStorage.removeItem('ocellus-content-tabs')`);
}
