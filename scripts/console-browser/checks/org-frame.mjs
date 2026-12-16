// - the Ocellus frame's left sidebar groups by role, each group in order: top [Overview, Organizations, Findings, Usage,
//   Sessions], Assets [Networks, Hosts, Assets, Resources], Jobs [Surveys, Probes, Rules, Learning], then [Infrastructure,
//   Settings]; a merged item (Assets: assets and paths; Rules: exclusions, fingerprints, probe rules, ExpKit; Learning: the
//   fingerprint and Expkit intakes; Infrastructure: nodes,
//   bridges, browsers, Docker) opens its first page and stays highlighted on every one of them, whose page header holds
//   their tabs in the title's place; the probe rules are their own ledger page (/probe-rules), the probes page is the jobs
//   ledger only;
// - an organization opens in its own sub-frame (left sidebar grouped like the console's, the organization's items only: top
//   Overview, Findings and Usage, Assets [Networks, Hosts, Assets, Resources], Jobs [Recon, Surveys, Probes, Rules (the
//   organization's exclusions only, no tabs)], then [Infrastructure, Settings], a group per plugin named after it [Motive:
//   Goals, Blackboard, Graph], live Team
//   rosters and user Sessions, each folding from its head to the current session's row, remembered across a reload): Overview
//   heads with its profile and open risks/latest findings; Settings holds Directory, Skills, each team's role models (a preset
//   is a PATCH of role_overrides in the foreground ink, clearing it follows the Role), Edit and Delete Organization;
//   left-sidebar sections switch at one depth: Findings, Hosts, Resources
//   and Exclusions are the root ledgers without their organization column or scope (deleting from a row asks first);
//   what a section opens sits under the organization and its back pill goes up to that section;
import assert from "node:assert/strict";
import { findings, fixture } from "../fixtures/ocellus.mjs";
import { navigation, recordTransitions, windowTabs } from "../navigation.mjs";

export default async function ({ sessionId, evaluate, wait, open }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { relation, click, orgLedger } = navigation({ evaluate, wait }, expect);
    await recordTransitions(sessionId);
    // The Ocellus frame's left sidebar groups by role, each group in order; Infrastructure and Settings close it
    await open("/overview");
    await wait(`!!document.querySelector('[data-left-sidebar] nav a[href="/settings"]')`, "the console sidebar");
    const consoleMenu = await evaluate(`(()=>{
            const sb=[...document.querySelectorAll('[data-left-sidebar]')].find((e)=>e.getClientRects().length>0);
            const nav=sb.querySelector('nav');
            return {
                groups:[...nav.children].map((g)=>[...g.querySelectorAll('a .truncate')].map((e)=>e.textContent.trim())),
                heads:[...new Set([...nav.querySelectorAll(':scope > section > div:first-child:not(:has(a))')].map((h)=>h.className))],
            };
        })()`);
    expect(
        JSON.stringify({ groups: consoleMenu.groups }) ===
            JSON.stringify({
                groups: [
                    ["Overview", "Organizations", "Findings", "Usage", "Sessions"],
                    ["Networks", "Hosts", "Assets", "Resources"],
                    ["Surveys", "Probes", "Rules", "Learning"],
                    ["Infrastructure", "Settings"],
                ],
            }),
        `the console sidebar groups by role, Infrastructure and Settings last (${JSON.stringify(consoleMenu)})`,
    );
    // An organization's sub-frame groups its left sidebar like the console's, the organization's items only: top
    // Overview, Findings, Usage and Sessions › (as in the console's), Assets (Assets merged with Paths, as in the console's),
    // Jobs (Recon before Surveys and Probes, then Rules: the exclusions, the only rules an organization owns), an unnamed
    // group with Infrastructure (Bridges and Browsers merged) and Settings, and a group per plugin named after it (Motive:
    // Goals, Blackboard, Graph). Team rosters and sessions are not in it: they are the sessions sub-page's sidebar.
    await open("/organizations/101");
    await wait(`!!document.querySelector('[data-left-sidebar] section[aria-label="Motive"]')`, "merged sidebar");
    // Every item and group head is the console sidebar's own (one item renderer, one group head): the items share one
    // style and the group heads are the console's
    const sidebarMenu = await evaluate(`(()=>{
            const sb=[...document.querySelectorAll('[data-left-sidebar]')].find((e)=>e.getClientRects().length>0);
            const nav=sb.querySelector('nav');
            return {
                groups:[...nav.children].map((g)=>[g.getAttribute('aria-label'),[...g.querySelectorAll('a .truncate')].map((e)=>e.textContent.trim())]),
                drill:[...nav.querySelectorAll('a')].filter((a)=>a.querySelector('.lucide-chevron-right')).map((a)=>a.getAttribute('href')),
                items:new Set([...nav.querySelectorAll('a')].filter((a)=>a.getAttribute('aria-current')!=='page').map((a)=>a.className)).size,
                heads:[...new Set([...nav.querySelectorAll(':scope > section > div:first-child:not(:has(a))')].map((h)=>h.className))],
                hasTeam:!!sb.querySelector('[data-team-roster]'),
                hasSessions:!!sb.querySelector('[data-session-row]'),
            };
        })()`);
    expect(
        JSON.stringify(sidebarMenu) ===
            JSON.stringify({
                groups: [
                    [null, ["Overview", "Findings", "Usage", "Sessions"]],
                    ["Assets", ["Networks", "Hosts", "Assets", "Resources"]],
                    ["Jobs", ["Recon", "Surveys", "Probes", "Rules"]],
                    [null, ["Infrastructure", "Settings"]],
                    ["Motive", ["Goals", "Blackboard", "Graph"]],
                ],
                drill: ["/organizations/101/sessions"],
                items: 1,
                heads: consoleMenu.heads,
                hasTeam: false,
                hasSessions: false,
            }),
        `the organization sidebar groups like the console's: top items ending in Sessions ›, Assets, Jobs, Infrastructure and Settings, a Motive group, one item style and the console's group head, no team or session rows (${JSON.stringify(sidebarMenu)})`,
    );
    // While sessions work in the organization (workers A and B running), its Sessions › counts them in a live badge and
    // its icon is the open eye, as on an organization at work; with none running it is the plain item
    const sessionsItem = `document.querySelector('[data-left-sidebar] a[href="/organizations/101/sessions"]')`;
    expect(
        await evaluate(
            `!${sessionsItem}.querySelector('[data-nav-badge]') && !!${sessionsItem}.querySelector('.lucide-message-square')`,
        ),
        "with no session running, the organization's Sessions › has no badge and its own icon",
    );
    fixture.advancing = true;
    await open("/organizations/101");
    await wait(`!!${sessionsItem}?.querySelector('[data-nav-badge="live"]')`, "the live badge on Sessions ›");
    const working = await evaluate(`(()=>{const b=${sessionsItem}.querySelector('[data-nav-badge]');
            return {value:b.querySelector('[aria-hidden]').textContent,hint:b.title,plainIcon:!!${sessionsItem}.querySelector('.lucide-message-square')}})()`);
    expect(
        JSON.stringify(working) === JSON.stringify({ value: "2", hint: "2 sessions working", plainIcon: false }),
        `the organization's Sessions › counts the sessions at work and shows the open eye (${JSON.stringify(working)})`,
    );
    fixture.advancing = false;
    // An organization's sections are the root ledgers without their organization column, each row opening its record
    // under the organization
    await relation(
        "an organization's findings section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/findings"]'),
        `location.pathname==="/organizations/101/findings"&&!!document.querySelector('[data-organization-tab] tbody a[href="/organizations/101/findings/501"]')`,
        null,
    );
    const orgFindings = await orgLedger("findings");
    expect(
        JSON.stringify(orgFindings.heads) ===
            JSON.stringify(["Title", "Severity", "Category", "Targets", "Status", "Updated", "Actions"]) &&
            orgFindings.orgs === 0 &&
            orgFindings.boxed &&
            ["501", "502", "503", "504"].every((id) => orgFindings.rows.includes(`/organizations/101/findings/${id}`)),
        `the findings section is the findings ledger without its organization column (${JSON.stringify(orgFindings)})`,
    );
    await evaluate(`(async()=>{
            document.querySelector('[data-organization-tab] tbody [data-row-actions] button[aria-label="More"]')
                .dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            [...document.querySelectorAll('[role=menu] [role=menuitem]')].find((e)=>e.textContent.trim()==="Delete").click();
        })()`);
    await wait(`!!document.querySelector('[role="alertdialog"],[role="dialog"]')`, "the delete confirmation");
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    // A sub-page of an organization opens in a new tab of its own, named after the record once it loads and without a
    // back pill; the view's tab stays on the section it came from, and opening the same sub-page again goes to the tab
    // already open
    const visibleFacts = `!![...document.querySelectorAll('[data-detail-facts]')].find((e)=>e.getClientRects().length>0)`;
    const findingTab = findings[0].title.trim();
    // The view passes through the sub-page's address before it returns to the section: settled once the view's tab
    // holds the findings ledger again (hidden behind the sub-page's tab)
    const settled = `location.pathname==="/organizations/101/findings"&&${visibleFacts}&&${windowTabs}.includes(${JSON.stringify(findingTab)})&&!!document.querySelector('[data-organization-tab] tbody a[href="/organizations/101/findings/501"]')`;
    await click('[data-organization-tab] tbody a[href="/organizations/101/findings/501"]')();
    await wait(settled, "a finding opening in its own tab");
    const subTabs = await evaluate(windowTabs);
    expect(
        subTabs.filter((s) => s === findingTab).length === 1 && subTabs.includes("Findings"),
        `the finding opens in a new tab beside the view's, named after the finding (${JSON.stringify(subTabs)})`,
    );
    expect(
        !(await evaluate(
            `[...document.querySelectorAll('[data-main-surface] header button:has(.lucide-arrow-left)')].some((e)=>e.getClientRects().length>0)`,
        )),
        "a sub-page in its own tab has no back pill",
    );
    await evaluate(
        `[...document.querySelectorAll('[data-window-titlebar] .window-tab [role=tab]')].find((e)=>e.textContent.trim()==="Findings").click()`,
    );
    await wait(
        `[...document.querySelectorAll('[data-organization-tab] tbody a[href="/organizations/101/findings/501"]')].some((e)=>e.getClientRects().length>0)`,
        "the view's tab still on the findings section",
    );
    await click('[data-organization-tab] tbody a[href="/organizations/101/findings/501"]')();
    await wait(settled, "the finding's tab again");
    const againTabs = await evaluate(windowTabs);
    expect(
        againTabs.filter((s) => s === findingTab).length === 1,
        `opening the same sub-page again goes to its open tab (${JSON.stringify(againTabs)})`,
    );
    // Close the sub-page's tab: the workspace's tabs are remembered, and later checks open its sessions
    await evaluate(
        `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].find((e)=>e.textContent.trim()===${JSON.stringify(findingTab)}).querySelector('button:not([role=tab])').click()`,
    );
    await wait(`!${windowTabs}.includes(${JSON.stringify(findingTab)})`, "closing the finding's tab");
    await relation(
        "an organization's hosts section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/hosts"]'),
        `location.pathname==="/organizations/101/hosts"&&!!document.querySelector('[data-organization-tab] tbody a[href^="/organizations/101/hosts/"]')`,
        null,
    );
    const orgHosts = await orgLedger("hosts");
    expect(
        orgHosts.heads[0] === "Host" && orgHosts.orgs === 0 && orgHosts.rows.length === 2 && orgHosts.boxed,
        `the hosts section is the hosts ledger, each host opening under the organization (${JSON.stringify(orgHosts)})`,
    );
    await relation(
        "an organization's resources section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/resources"]'),
        `location.pathname==="/organizations/101/resources"&&!!document.querySelector('[data-main-surface] a[href="/organizations/101/resources/701"]')`,
        null,
    );
    const orgResources = await orgLedger("resources");
    expect(
        JSON.stringify(orgResources.heads) ===
            JSON.stringify(["Username", "Type", "Address", "Title", "Status", "Updated", "Actions"]) &&
            orgResources.orgs === 0 &&
            orgResources.boxed &&
            JSON.stringify(orgResources.rows) ===
                JSON.stringify(["/organizations/101/resources/701", "/organizations/101/resources/702"]),
        `the resources section is the ledger without its organization column (${JSON.stringify(orgResources)})`,
    );
    assert.deepEqual(misses, [], "page hierarchy: org-frame");
}
