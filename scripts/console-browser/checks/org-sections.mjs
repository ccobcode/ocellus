// - an organization's sections (assets, surveys, probes, exclusions, paths, browsers) are the root ledgers scoped to it,
//   without its organization column; what a section opens is a sub-page of the organization in its own tab;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { pathRows, probeJob } from "../fixtures/ocellus.mjs";
import { navigation, recordTransitions, windowTabs } from "../navigation.mjs";

export default async function ({ sessionId, evaluate, wait }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { relation, click, orgLedger } = navigation({ evaluate, wait }, expect);
    await recordTransitions(sessionId);
    // Assets, surveys and probes are sections too: the root ledgers without their organization column and filter,
    // each row opening its record under the organization
    await relation(
        "an organization's assets section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/assets"]'),
        `location.pathname==="/organizations/101/assets"&&!!document.querySelector('[data-organization-tab] tbody a[href="/organizations/101/assets/9103"]')`,
        null,
    );
    const orgAssets = await orgLedger("assets");
    expect(
        orgAssets.orgs === 0 && orgAssets.boxed && orgAssets.rows.length === 5,
        `the assets section is the assets ledger, each asset opening under the organization (${JSON.stringify(orgAssets)})`,
    );
    await relation(
        "an organization's surveys section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/surveys"]'),
        `location.pathname==="/organizations/101/surveys"&&!!document.querySelector('[data-organization-tab="surveys"] [data-table]')`,
        null,
    );
    const orgSurveys = await orgLedger("surveys");
    const headActions = `[...document.querySelector('[data-organization-tab] [data-page-header]').querySelectorAll('[data-ledger-slot] [data-slot=button]')].map((b)=>b.textContent.trim())`;
    const orgSurveyActions = await evaluate(headActions);
    expect(
        !orgSurveys.heads.includes("Organization") &&
            orgSurveys.heads.includes("Actions") &&
            orgSurveys.boxed &&
            JSON.stringify(orgSurveyActions) === JSON.stringify(["Refresh", "Survey Derivation", "New Survey"]),
        `the surveys section is the surveys ledger without its organization column, its exclusions in their own section (${JSON.stringify(orgSurveys)}, ${JSON.stringify(orgSurveyActions)})`,
    );
    await relation(
        "an organization's probes section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/probes"]'),
        `location.pathname==="/organizations/101/probes"&&!!document.querySelector('[data-organization-tab] tbody a[href="/organizations/101/probes/7201"]')`,
        null,
    );
    const orgProbes = await orgLedger("probes");
    const orgProbeLinks = await evaluate(
        `[...document.querySelectorAll('[data-organization-tab] tbody a')].map((a)=>a.getAttribute('href'))`,
    );
    expect(
        !orgProbes.heads.includes("Organization") &&
            orgProbes.orgs === 0 &&
            orgProbes.boxed &&
            JSON.stringify(orgProbes.rows) === JSON.stringify(["/organizations/101/probes/7201"]),
        `the probes section is the probe jobs ledger without its organization column or the rules (${JSON.stringify(orgProbes)}, ${JSON.stringify(orgProbeLinks)})`,
    );
    // A probe opened from the section is a sub-page of the organization: its own tab named after the probe's resource,
    // its resource opened there too
    const probeTab = JSON.stringify(probeJob.resource_label);
    await click('[data-organization-tab] tbody a[href="/organizations/101/probes/7201"]')();
    await wait(
        `location.pathname==="/organizations/101/probes"&&[...document.querySelectorAll('[data-probe-detail="7201"]')].some((e)=>e.getClientRects().length>0)&&${windowTabs}.includes(${probeTab})&&${windowTabs}.includes("Probes")`,
        "a probe opening in its own tab under the organization",
    );
    const probeResource = await evaluate(
        `[...document.querySelectorAll('[data-probe-detail="7201"] header a')].filter((a)=>a.getClientRects().length>0).map((a)=>a.getAttribute('href'))`,
    );
    expect(
        probeResource.includes("/organizations/101/resources/701"),
        `the probe opened in the organization opens its resource there (${JSON.stringify(probeResource)})`,
    );
    // Closing the probe's tab goes back to the section; its drill-out plays out before the next check starts. The tab
    // settles first: a sub-page closed the moment it opened would leave its pending switch pointing at a closed tab
    await sleep(600);
    await evaluate(
        `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].find((e)=>e.textContent.trim()===${probeTab}).querySelector('button:not([role=tab])').click()`,
    );
    await wait(
        `!${windowTabs}.includes(${probeTab})&&[...document.querySelectorAll('[data-organization-tab] tbody a[href="/organizations/101/probes/7201"]')].some((e)=>e.getClientRects().length>0)`,
        "closing the probe's tab goes back to the probes section",
    );
    await sleep(600);
    // The exclusions are a section of the Rules group: the root ledger scoped to the organization, under the root page's
    // header (title, search, refresh, testing, the More menu with batch import and syncing the global rules, adding), no
    // scope select
    await relation(
        "an organization's exclusions section in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/exclusions"]'),
        `location.pathname==="/organizations/101/exclusions"&&document.querySelectorAll('[data-organization-tab="exclusions"] tbody tr').length===2`,
        null,
    );
    const orgExclusions = await evaluate(`(()=>{
            const pane=document.querySelector('[data-organization-tab="exclusions"]');
            const head=pane.querySelector('[data-page-header]');
            return {
                title:head.querySelector('h1')?.textContent.trim(),
                search:head.querySelectorAll('input').length,
                scope:[...pane.querySelectorAll('button')].some((b)=>b.textContent.includes('Rule Scope')),
                actions:[...head.querySelectorAll('[data-ledger-slot] [data-slot=button]')].map((b)=>b.textContent.trim()||b.getAttribute('aria-label')),
                patterns:[...pane.querySelectorAll('tbody tr td:first-child')].map((td)=>td.textContent.trim()),
                heads:[...pane.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                stops:[...pane.querySelectorAll('tbody tr')].map((tr)=>tr.children[3]?.textContent.trim()),
            };
        })()`);
    expect(
        JSON.stringify(orgExclusions) ===
            JSON.stringify({
                title: "Exclusions",
                search: 1,
                scope: false,
                actions: ["Refresh", "Test Target", "More", "New Rule"],
                patterns: ["*.gov", "*.aliyuncs.com"],
                heads: ["Rule", "Kind", "Category", "Stops", "Expires", "Status", "Updated", "Actions"],
                stops: ["Everything", "Surveys only"],
            }),
        `the exclusions section is the exclusions ledger scoped to the organization (${JSON.stringify(orgExclusions)})`,
    );
    const orgExclusionsMore = await evaluate(`(async()=>{
            document.querySelector('[data-organization-tab="exclusions"] [data-page-header] [data-ledger-slot="menu"] button[aria-label="More"]')
                .dispatchEvent(new PointerEvent("pointerdown",{bubbles:true,button:0,pointerType:"mouse"}));
            for(let i=0;i<40&&!document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            const items=[...document.querySelectorAll('[role=menu] [role=menuitem]')].map((e)=>e.textContent.trim());
            document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
            for(let i=0;i<40&&document.querySelector('[role=menu]');i++)await new Promise((r)=>setTimeout(r,25));
            return items;
        })()`);
    expect(
        JSON.stringify(orgExclusionsMore) === JSON.stringify(["Batch Import", "Sync Missing Global"]),
        `the exclusions section's More menu holds batch import and syncing the global rules (${JSON.stringify(orgExclusionsMore)})`,
    );
    // What a rule stops is single-choice tiles (everything, surveys only, probes only), each saying what it stops and leaves
    const exclusionActions = await evaluate(`(async()=>{
            [...document.querySelectorAll('[data-organization-tab="exclusions"] [data-page-header] [data-ledger-slot] [data-slot=button]')]
                .find((b)=>b.textContent.trim()==="New Rule").click();
            let group=null;
            for(let i=0;i<40&&!(group=document.querySelector('[role=dialog] [role=radiogroup][data-choice-group="tiles"]'));i++)await new Promise((r)=>setTimeout(r,25));
            const out={label:group?.getAttribute('aria-label'),
                tiles:[...(group?.querySelectorAll('[data-choice]')??[])].map((c)=>[c.getAttribute('data-choice'),c.querySelector('[role=radio]').getAttribute('aria-checked')==="true",!!c.querySelector('svg')])};
            document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
            for(let i=0;i<40&&document.querySelector('[role=dialog]');i++)await new Promise((r)=>setTimeout(r,25));
            return out;
        })()`);
    expect(
        JSON.stringify(exclusionActions) ===
            JSON.stringify({
                label: "What it stops",
                tiles: [
                    ["all", true, true],
                    ["survey", false, true],
                    ["probe", false, true],
                ],
            }),
        `a new exclusion picks what it stops from tiles, everything by default (${JSON.stringify(exclusionActions)})`,
    );
    // The paths section (the second tab of the sidebar's Assets) is the root paths ledger scoped to the organization: no
    // organization column, a path's host opening under the organization, and registering a path fixes the organization
    await relation(
        "an organization's merged Assets item in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/assets"]'),
        `location.pathname==="/organizations/101/assets"&&!!document.querySelector('[data-organization-tab="assets"] [data-section-tabs] a[href="/organizations/101/paths"]')`,
        null,
    );
    await relation(
        "an organization's paths tab next to its assets",
        click('[data-organization-tab="assets"] [data-section-tabs] a[href="/organizations/101/paths"]'),
        `location.pathname==="/organizations/101/paths"&&document.querySelectorAll('[data-organization-tab="paths"] tbody tr').length===${pathRows.length}`,
        null,
    );
    const orgPaths = await evaluate(`(()=>{
            const pane=document.querySelector('[data-organization-tab="paths"]');
            return {
                title:pane.querySelector('[data-page-header] h1')?.textContent.trim(),
                heads:[...pane.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                orgs:pane.querySelectorAll('[data-organization-cell]').length,
                hosts:[...new Set([...pane.querySelectorAll('tbody a[href*="/hosts/"]')].map((a)=>a.getAttribute('href')))],
            };
        })()`);
    expect(
        JSON.stringify(orgPaths) ===
            JSON.stringify({
                title: "Paths",
                heads: ["Path", "Method", "Host", "Description", "Updated", "Actions"],
                orgs: 0,
                hosts: ["/organizations/101/hosts/api.example.test"],
            }),
        `the paths section is the paths ledger scoped to the organization (${JSON.stringify(orgPaths)})`,
    );
    await evaluate(
        `[...document.querySelectorAll('[data-organization-tab="paths"] [data-page-header] button')].find((b)=>b.textContent.trim()==="Register Path").click()`,
    );
    await wait(`!!document.querySelector('[role="dialog"]')`, "the paths section's register dialog");
    expect(
        !(await evaluate(
            `[...document.querySelectorAll('[role="dialog"] [role="combobox"]')].some((e)=>e.getAttribute("aria-label")==="Organization")`,
        )),
        "registering a path in an organization's section fixes the organization (no organization picker)",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role="dialog"]')`, "closing the register path dialog");
    // The browsers section (the second tab of the sidebar's Infrastructure, after Bridges) is the root browser sessions
    // ledger scoped to the organization: no organization column, opening a session fixes the organization, and a takeover
    // opens in the workspace's browser tab (as from the right-side browsers panel), not the root takeover frame
    await relation(
        "an organization's merged Infrastructure item in the left sidebar",
        click('[data-left-sidebar] a[href="/organizations/101/bridges"]'),
        `location.pathname==="/organizations/101/bridges"&&!!document.querySelector('[data-organization-tab="bridges"] [data-section-tabs] a[href="/organizations/101/browser-sessions"]')`,
        null,
    );
    await relation(
        "an organization's browsers tab next to its bridges",
        click('[data-organization-tab="bridges"] [data-section-tabs] a[href="/organizations/101/browser-sessions"]'),
        `location.pathname==="/organizations/101/browser-sessions"&&document.querySelectorAll('[data-organization-tab="browser-sessions"] tbody tr').length===3`,
        null,
    );
    const orgBrowsers = await evaluate(`(()=>{
            const pane=document.querySelector('[data-organization-tab="browser-sessions"]');
            return {
                title:pane.querySelector('[data-page-header] h1')?.textContent.trim(),
                heads:[...pane.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                orgs:pane.querySelectorAll('[data-organization-cell]').length,
                rootTakeovers:pane.querySelectorAll('a[href^="/browser-sessions/"]').length,
                takeovers:[...pane.querySelectorAll('tbody [data-row-actions] button')].filter((b)=>b.textContent.trim()==="Take Over").length,
            };
        })()`);
    expect(
        JSON.stringify(orgBrowsers) ===
            JSON.stringify({
                title: "Browser Sessions",
                heads: ["Session", "Current Address", "Cookies", "Status", "Last Active", "Actions"],
                orgs: 0,
                rootTakeovers: 0,
                takeovers: 2,
            }),
        `the browsers section is the browser sessions ledger scoped to the organization (${JSON.stringify(orgBrowsers)})`,
    );
    await evaluate(
        `[...document.querySelectorAll('[data-organization-tab="browser-sessions"] [data-page-header] button')].find((b)=>b.textContent.trim()==="Open Browser Session").click()`,
    );
    await wait(`!!document.querySelector('[role="dialog"]')`, "the browsers section's open dialog");
    expect(
        !(await evaluate(
            `[...document.querySelectorAll('[role="dialog"] [role="combobox"]')].some((e)=>e.getAttribute("aria-label")==="Organization")`,
        )),
        "opening a browser session in an organization's section fixes the organization (no organization picker)",
    );
    await evaluate(`document.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}))`);
    await wait(`!document.querySelector('[role="dialog"]')`, "closing the open browser session dialog");
    const browserTab = `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].find((e)=>e.textContent.trim()==="portal")`;
    await evaluate(
        `document.querySelector('[data-organization-tab="browser-sessions"] tbody button[data-title]').click()`,
    );
    await wait(
        `location.pathname==="/organizations/101/browser-sessions"&&!!${browserTab}&&!!document.querySelector('[data-browser-embedded="41"]')`,
        "a takeover from the browsers section opening in the workspace's browser tab",
    );
    await evaluate(`${browserTab}.querySelector('button:not([role=tab])').click()`);
    await wait(`!${browserTab}`, "closing the workspace's browser tab");
    assert.deepEqual(misses, [], "page hierarchy: org-sections");
}
