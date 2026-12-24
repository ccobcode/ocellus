// - an organization's pages share one row of tabs, in order: Overview, Sessions, Findings, Assets, Recon, Infrastructure,
//   Usage, a tab per plugin named after it (Motive), Settings; a tab of several pages opens its first and the page's header
//   holds the links to the others, the console's own order; the row is the same on every page of the organization, a record's
//   included;
// - the console's own groups work the same way: Assets, Jobs, Rules and Infrastructure hold their pages in the header's link row;
// - its Sessions and Findings tabs count what is behind them (the user's own sessions, the open findings), and an eye beside
//   Sessions or Recon says something is running there;
// - with more organizations than the sidebar lists, it lists the ones last entered, in the directory's order, the one on
//   screen always among them, and a searchable list that shows only a part says so;
// - Findings, Hosts and Resources are the root ledgers without their organization column (deleting from a row asks first),
//   and what a row opens is a page of the organization, named in the breadcrumb and the tab's title;
import assert from "node:assert/strict";
import { fixture, organization } from "../fixtures/ocellus.mjs";
import { navigation } from "../navigation.mjs";

export default async function ({ evaluate, wait, open }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { go, click, section, orgLedger } = navigation({ evaluate, wait });
    const ORG = "/organizations/101";
    const links = (row) =>
        `[...document.querySelectorAll('${row} a')].filter((a)=>a.getClientRects().length>0).map((a)=>[(a.firstElementChild?.matches('[data-label]')?a.firstElementChild:a.firstChild).textContent.trim(),a.getAttribute('href')])`;
    const onlyOn = (row) =>
        `[...document.querySelectorAll('${row} a[aria-current="page"]')].filter((a)=>a.getClientRects().length>0).map((a)=>a.getAttribute('href')).join()`;
    // The console's groups: the header's link row holds the group's pages, in the sidebar's order of work
    for (const [route, pages] of [
        [
            "/hosts",
            [
                ["Networks", "/networks"],
                ["Hosts", "/hosts"],
                ["Assets", "/assets"],
                ["Paths", "/paths"],
                ["Resources", "/resources"],
            ],
        ],
        [
            "/surveys",
            [
                ["Surveys", "/surveys"],
                ["Probes", "/probes"],
                ["Exclusions", "/exclusions"],
            ],
        ],
        [
            "/fingerprints",
            [
                ["Fingerprints", "/fingerprints"],
                ["Probe Rules", "/probe-rules"],
                ["ExpKit", "/expkit"],
                ["Fingerprint Intakes", "/learning/fingerprints"],
                ["Expkit Intakes", "/learning/expkit"],
            ],
        ],
        [
            "/nodes",
            [
                ["Nodes", "/nodes"],
                ["Bridges", "/bridges"],
                ["Browsers", "/browser-sessions"],
                ["Docker", "/docker"],
            ],
        ],
    ]) {
        await open(route);
        await wait(`!!document.querySelector('[data-section-tabs]')`, `${route}: the group's links`);
        const got = await evaluate(links("[data-main-surface] [data-section-tabs]"));
        expect(
            JSON.stringify(got) === JSON.stringify(pages) &&
                (await evaluate(onlyOn("[data-main-surface] [data-section-tabs]"))) === route,
            `${route}: the header links the group's pages, itself lit (${JSON.stringify(got)})`,
        );
    }
    await open(ORG);
    await wait(`!!document.querySelector('[data-frame-tabs] a[href*="/plugins/motive/"]')`, "Motive's tab");
    const TABS = [
        ["Overview", ORG],
        ["Sessions", `${ORG}/sessions`],
        ["Findings", `${ORG}/findings`],
        ["Assets", `${ORG}/hosts`],
        ["Recon", `${ORG}/recon`],
        ["Infrastructure", `${ORG}/bridges`],
        ["Usage", `${ORG}/usage`],
        ["Motive", `${ORG}/plugins/motive/goals`],
        ["Settings", `${ORG}/settings`],
    ];
    for (const [route, lit, pages] of [
        [ORG, ORG, []],
        [`${ORG}/hosts`, `${ORG}/hosts`, ["networks", "hosts", "assets", "paths", "resources"]],
        [`${ORG}/recon`, `${ORG}/recon`, ["recon", "surveys", "probes", "exclusions"]],
        [`${ORG}/bridges`, `${ORG}/bridges`, ["bridges", "browser-sessions"]],
        [`${ORG}/resources/701`, `${ORG}/hosts`, []],
        [`${ORG}/graph`, `${ORG}/hosts`, []],
    ]) {
        await open(route);
        await wait(
            `document.querySelectorAll('[data-frame-tabs] a').length===${TABS.length}${pages.length ? `&&!!document.querySelector('[data-section-tabs]')` : ""}`,
            `${route}: the organization's tabs`,
        );
        const tabs = await evaluate(links("[data-frame-tabs]"));
        expect(
            JSON.stringify(tabs) === JSON.stringify(TABS) && (await evaluate(onlyOn("[data-frame-tabs]"))) === lit,
            `${route}: the organization's tabs are the same, ${lit} lit (${JSON.stringify(tabs)})`,
        );
        const own = (await evaluate(links("[data-main-surface] [data-section-tabs]"))).map(([, href]) => href);
        expect(
            JSON.stringify(own) === JSON.stringify(pages.map((page) => `${ORG}/${page}`)),
            `${route}: the header links the tab's pages (${JSON.stringify(own)})`,
        );
    }
    // The tabs count what is behind them: the user's own sessions and the open findings; an eye says what is running
    const marks = (tab) =>
        evaluate(`(()=>{const a=document.querySelector('[data-frame-tabs] a[href="${ORG}/${tab}"]');
            const count=a.querySelector('[data-tab-count]'),live=a.querySelector('[data-tab-live]');
            return [count?.firstElementChild.textContent??null,count?.title??null,live?.title??null]})()`);
    const counted = `document.querySelectorAll('[data-frame-tabs] [data-tab-count]').length===2`;
    await open(ORG);
    await wait(`${counted}&&!!document.querySelector('[data-frame-tabs] [data-tab-live]')`, "the tabs' numbers");
    const still = Object.fromEntries(
        await Promise.all(["sessions", "findings", "hosts", "recon"].map(async (tab) => [tab, await marks(tab)])),
    );
    expect(
        JSON.stringify(still) ===
            JSON.stringify({
                sessions: ["2", "2 sessions", null],
                findings: ["5", "5 open findings", null],
                hosts: [null, null, null],
                recon: [null, null, "1 job running"],
            }),
        `the organization's tabs count their sessions and open findings, Recon shows the running job (${JSON.stringify(still)})`,
    );
    fixture.advancing = true;
    await open(ORG);
    await wait(
        `${counted}&&!!document.querySelector('[data-frame-tabs] a[href="${ORG}/sessions"] [data-tab-live]')`,
        "the eye on the Sessions tab",
    );
    const working = await marks("sessions");
    expect(
        JSON.stringify(working) === JSON.stringify(["2", "2 sessions", "2 sessions working"]),
        `the Sessions tab keeps its count while sessions work (${JSON.stringify(working)})`,
    );
    fixture.advancing = false;
    // 206 organizations, the directory holding 200: the sidebar lists eight and the way to all of them
    fixture.organizations = Array.from({ length: 205 }, (_, i) => ({
        id: 1000 - i,
        key: `org-${1000 - i}`,
        name: `Tenant ${1000 - i}`,
        description: "",
        workspace_id: 1000 - i,
        created_at: organization.created_at,
        updated_at: organization.updated_at,
    }));
    const listed = () =>
        evaluate(`(()=>{const links=[...document.querySelectorAll('[data-left-sidebar] [data-organization-links] a')];
            return {names:links.map((a)=>a.textContent.trim()),on:links.filter((a)=>a.getAttribute('aria-current')).map((a)=>a.textContent.trim())}})()`);
    const sidebarOf = async (route, on, names, what) => {
        await open(route);
        await wait(`document.querySelectorAll('[data-left-sidebar] [data-organization-links] a').length===9`, what);
        const got = await listed();
        expect(
            JSON.stringify(got) === JSON.stringify({ names: [...names, "All 206"], on: on ? [on] : [] }),
            `${what} (${JSON.stringify(got)})`,
        );
    };
    await evaluate(`localStorage.removeItem("ocellus-recent-organizations")`);
    const newest = ["Workspace A", ...Array.from({ length: 7 }, (_, i) => `Tenant ${1000 - i}`)];
    await sidebarOf("/hosts", null, newest, "with none entered yet, the sidebar lists the first eight");
    // Tenant 796 is past the 200 the directory loads
    const entered = [...newest.slice(0, 7), "Tenant 796"];
    await sidebarOf(
        "/organizations/796/hosts",
        "Tenant 796",
        entered,
        "an organization past the loaded page is listed, lit, and the other rows stay",
    );
    expect(
        (await evaluate(`document.querySelector('[data-breadcrumb]').textContent`)).includes("Tenant 796"),
        "the breadcrumb names an organization past the loaded page",
    );
    await sidebarOf(
        "/organizations/900/hosts",
        "Tenant 900",
        [...newest.slice(0, 7), "Tenant 900"],
        "an entered organization takes the place of one never entered",
    );
    await sidebarOf(
        "/hosts",
        null,
        [...newest.slice(0, 7), "Tenant 900"],
        "the entered organization stays listed, in the directory's order",
    );
    // The switch in the breadcrumb takes one page of options: it says there are more, and typing finds the rest
    await open("/organizations/900/hosts");
    await wait(`!!document.querySelector('[data-breadcrumb] [role="combobox"]')`, "the organization switch");
    await evaluate(`document.querySelector('[data-breadcrumb] [role="combobox"]').click()`);
    const status = `document.querySelector('[cmdk-list] [role="status"]')?.textContent`;
    await wait(`${status}==="First 20 of 206"`, "the switch says it lists a part");
    await evaluate(`(()=>{const el=document.querySelector('[cmdk-input]');
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(el,"Tenant 796");
        el.dispatchEvent(new Event("input",{bubbles:true}))})()`);
    await wait(
        `[...document.querySelectorAll('[cmdk-item]')].map((e)=>e.textContent.trim()).join()==="Tenant 796"&&!${status}`,
        "typing finds an organization past the first page",
    );
    fixture.organizations = [];
    await evaluate(`localStorage.removeItem("ocellus-recent-organizations")`);
    await open(ORG);
    await wait(`!!document.querySelector('[data-frame-tabs] a[href="${ORG}/findings"]')`, "the organization's tabs");
    // An organization's sections are the root ledgers without their organization column, each row opening its record
    // under the organization
    await section("findings");
    await wait(
        `!!document.querySelector('[data-organization-tab] tbody a[href="${ORG}/findings/501"]')`,
        "its findings",
    );
    const orgFindings = await orgLedger("findings");
    expect(
        JSON.stringify(orgFindings.heads) ===
            JSON.stringify(["Title", "Severity", "Category", "Status", "Updated", "Actions"]) &&
            orgFindings.orgs === 0 &&
            orgFindings.nested === 0 &&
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
    await wait(`!document.querySelector('[role="alertdialog"],[role="dialog"]')`, "the delete confirmation closes");
    await section("hosts");
    await wait(`!!document.querySelector('[data-organization-tab] tbody a[href^="${ORG}/hosts/"]')`, "its hosts");
    const orgHosts = await orgLedger("hosts");
    expect(
        orgHosts.heads[0] === "Host" && orgHosts.orgs === 0 && orgHosts.rows.length === 2 && orgHosts.nested === 0,
        `the hosts section is the hosts ledger, each host opening under the organization (${JSON.stringify(orgHosts)})`,
    );
    await section("hosts", "resources");
    await wait(
        `!!document.querySelector('[data-organization-tab] tbody a[href="${ORG}/resources/701"]')`,
        "its resources",
    );
    const orgResources = await orgLedger("resources");
    expect(
        JSON.stringify(orgResources.heads) ===
            JSON.stringify(["Username", "Kind", "Address", "Title", "Status", "Updated", "Actions"]) &&
            orgResources.orgs === 0 &&
            orgResources.nested === 0 &&
            JSON.stringify(orgResources.rows) ===
                JSON.stringify(["/organizations/101/resources/701", "/organizations/101/resources/702"]),
        `the resources section is the ledger without its organization column (${JSON.stringify(orgResources)})`,
    );
    // What a row opens is a page of the organization: its own address, its list one step up in the breadcrumb
    await go(
        "a resource of the organization",
        click(`[data-organization-tab] tbody a[href="${ORG}/resources/701"]`),
        `location.pathname==="${ORG}/resources/701"&&!!document.querySelector('[data-detail-facts]')`,
    );
    await go(
        "the resource's list in the breadcrumb",
        click(`[data-breadcrumb] a[href="${ORG}/resources"]`),
        `location.pathname==="${ORG}/resources"&&!!document.querySelector('[data-organization-tab="resources"] [data-table]')`,
    );
    assert.deepEqual(misses, [], "page hierarchy: org-frame");
}
