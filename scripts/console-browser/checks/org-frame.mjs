// - the top of the sidebar and the start of the top bar say whose pages these are, all organizations' or one's; the name in
//   the top bar changes it: the change stays on the same page, or goes to the overview where the other side has no such page;
//   the mark over the sidebar leads home, to the overview of all organizations; the change reaches an organization past the first page of the directory, says
//   when it lists only a part, and leads to the ledger;
// - with an organization chosen the sidebar is that organization's pages, in the places the others' had, a plugin's pages
//   (Motive's) under an item of its own name; it is the same on every page of the organization, the item a record belongs
//   to lit, and the pages under the lit item are the top bar's tabs;
// - its Sessions and Findings count what is behind them (the user's own sessions, the open findings), and an eye on
//   Sessions or Recon says something is running there;
// - what waits for someone on the pages only all organizations have (Docker down, a node offline, an open intake) is one
//   more item at the sidebar's foot, saying each in its hover and opening the most pressing; with nothing there it is gone;
// - Findings, Hosts and Resources are the root ledgers without their organization column (deleting from a row asks first),
//   and what a row opens is a page of the organization, named in the sidebar and the tab's title;
import assert from "node:assert/strict";
import { fixture, organization } from "../fixtures/ocellus.mjs";
import { navigation } from "../navigation.mjs";

export default async function ({ evaluate, wait, open }) {
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const { go, click, section, orgLedger } = navigation({ evaluate, wait });
    const ORG = "/organizations/101";
    const nav = "[data-left-sidebar] nav";
    const PANES = ["workbench", "graph"].map((key) => `plugins/motive/${key}`);
    const NAMES = [
        ...["Overview", "Sessions", "Findings", "Recon"],
        ...["Assets", "Jobs", "Motive", "Infra", "Manage"],
    ];
    const BLOCKS = [
        ["", "sessions", "findings", "recon"],
        ["networks", "hosts", "assets", "paths", "resources"],
        ["surveys", "probes", "exclusions"],
        PANES,
        ["bridges", "browser-sessions"],
        ["usage", "settings"],
    ].map((block) => block.map((page) => (page ? `${ORG}/${page}` : ORG)));
    await open(ORG);
    await wait(`!!document.querySelector('${nav} a[href*="/plugins/motive/"]')`, "Motive's pages");
    for (const [route, lit] of [
        [ORG, ORG],
        ...BLOCKS.flat()
            .slice(2)
            .map((page) => [page, page]),
        [`${ORG}/resources/701`, `${ORG}/resources`],
        [`${ORG}/surveys/7101`, `${ORG}/surveys`],
        [`${ORG}/graph`, `${ORG}/hosts`],
        [`${ORG}/plugins/motive/node/t1`, `${ORG}/${PANES[0]}`],
    ]) {
        await open(route);
        await wait(
            `!!document.querySelector('${nav} a[href*="/plugins/motive/"]')`,
            `${route}: the organization's pages`,
        );
        const got =
            await evaluate(`(()=>{const own='[data-nav-block]:not([data-nav-block="pending"]) a',nav=document.querySelector('${nav}'),view=nav.getBoundingClientRect();
            const hrefs=(root,sel)=>[...root.querySelectorAll(sel)].map((a)=>a.getAttribute('href'));
            return {names:[...nav.querySelectorAll(own+" .truncate")].map((e)=>e.textContent),items:hrefs(nav,own),on:hrefs(nav,'a[aria-current="page"]'),
                seen:[...nav.querySelectorAll('a[aria-current="page"]')].every((a)=>{const r=a.getBoundingClientRect();return r.top>=view.top&&r.bottom<=view.bottom}),
                tabs:hrefs(document,'[data-page-tabs] a'),lit:hrefs(document,'[data-page-tabs] a[aria-current="page"]'),
                rows:document.querySelectorAll('[data-frame-tabs]').length}})()`);
        const [lead, ...rest] = BLOCKS;
        const block = route === lit ? rest.find((pages) => pages.includes(lit)) : undefined;
        const want = {
            names: NAMES,
            items: [...lead, ...rest.map((pages) => (pages.includes(lit) ? lit : pages[0]))],
            on: [lit],
            seen: true,
            tabs: block ?? [],
            lit: block ? [lit] : [],
            rows: 0,
        };
        expect(
            JSON.stringify(got) === JSON.stringify(want),
            `${route}: the organization's sidebar, ${lit} lit and in view, the pages beside it in the top bar (${JSON.stringify(got)})`,
        );
    }
    // The sidebar counts the user's own sessions and the open findings; an eye says what is running
    const marks = `Object.fromEntries([...document.querySelectorAll('${nav} a')].flatMap((a)=>{const m=a.querySelector('[data-nav-badge]');
        return m?[[a.getAttribute('href').replace('${ORG}/',''),[m.dataset.navBadge,m.querySelector('[aria-hidden]:not(svg)')?.textContent??null,m.title]]]:[]}))`;
    const still = {
        sessions: ["count", "2", "2 sessions"],
        findings: ["count", "5", "5 open findings"],
        recon: ["live", null, "1 job running"],
        "/docker": ["danger", "!", "Docker Engine unavailable"],
    };
    await open(ORG);
    await wait(`JSON.stringify(${marks})===${JSON.stringify(JSON.stringify(still))}`, "the sidebar's marks");
    fixture.advancing = true;
    await open(ORG);
    const working = { ...still, sessions: ["live", null, "2 sessions\n2 sessions working"] };
    await wait(`JSON.stringify(${marks})===${JSON.stringify(JSON.stringify(working))}`, "the eye on Sessions");
    fixture.advancing = false;
    const foot = `document.querySelector('${nav} [data-nav-block="pending"] a')`;
    fixture.openIntakes = true;
    await open(ORG);
    await wait(`${foot}?.querySelector('[data-nav-badge]').title.split("\\n").length===3`, "three things pending");
    expect(
        JSON.stringify(
            await evaluate(`(()=>{const a=${foot},r=a.getBoundingClientRect(),v=a.closest('nav').getBoundingClientRect();
                return [a.getAttribute('href'),a.querySelector('.truncate').textContent,a.querySelector('[data-nav-badge]').title.split("\\n"),Math.round(v.bottom-r.bottom)]})()`),
        ) ===
            JSON.stringify([
                "/docker",
                "Pending",
                ["Docker · Docker Engine unavailable", "Fingerprints · 1 intake open", "ExpKit · 1 intake open"],
                0,
            ]),
        "the foot of an organization's sidebar lists what is pending outside it, the failure first",
    );
    fixture.openIntakes = false;
    await go("the page it opens", click(`${nav} [data-nav-block="pending"] a`), `location.pathname==="/docker"`);
    expect(await evaluate(`!${foot}`), "all organizations' own sidebar has the marks on its items instead");
    // 206 organizations, the directory holding 200
    fixture.organizations = Array.from({ length: 205 }, (_, i) => ({
        id: 1000 - i,
        key: `org-${1000 - i}`,
        name: `Tenant ${1000 - i}`,
        description: "",
        workspace_id: 1000 - i,
        created_at: organization.created_at,
        updated_at: organization.updated_at,
    }));
    // Tenant 796 is past the 200 the directory loads
    const scope = "[data-topbar] [data-scope]";
    const tile = "[data-left-sidebar] [data-scope]";
    // The sessions page goes on to the first session of its list
    const scoped = (path, name) =>
        `document.querySelector('${tile}')?.dataset.scope===${JSON.stringify(/^\/organizations\/(\d+)/.exec(path)?.[1] ?? "0")}&&location.pathname.replace(/(\\/sessions)\\/\\d+$/,"$1")===${JSON.stringify(path)}&&document.querySelector('${scope} .truncate')?.textContent===${JSON.stringify(name)}`;
    await open("/organizations/796/hosts");
    await wait(
        `${scoped("/organizations/796/hosts", "Tenant 796")}&&document.title==="Hosts · Tenant 796 · Ocellus"`,
        "the sidebar and the title name an organization past the loaded page",
    );
    // One page of options: the list says there are more, and typing finds the rest
    const rows = `[...document.querySelectorAll('[cmdk-item] .truncate')]`;
    const pick = async (name) => {
        await evaluate(`document.querySelector('${scope}').click()`);
        await wait(`${rows}.some((e)=>e.textContent===${JSON.stringify(name)})`, `${name} in the switch`);
        await evaluate(`${rows}.find((e)=>e.textContent===${JSON.stringify(name)}).click()`);
        await wait(`!document.querySelector('[cmdk-item]')`, "the switch closes");
    };
    await open("/organizations/900/hosts");
    await wait(`!!document.querySelector('${scope}')`, "the switch");
    await evaluate(`document.querySelector('${tile}').click()`);
    await wait(scoped("/overview", "All organizations"), "the mark over the sidebar leads home from an organization");
    await open("/organizations/900/hosts");
    await wait(`!!document.querySelector('${scope}')`, "the switch");
    expect(
        await evaluate(
            `!document.querySelector('[data-topbar] [role="combobox"],[data-left-sidebar] [role="combobox"]')`,
        ),
        "there is no other control to change the organization",
    );
    await evaluate(`document.querySelector('${scope}').click()`);
    const status = `document.querySelector('[cmdk-list] [role="status"]')?.textContent`;
    await wait(`${status}==="First 20 of 206"`, "the switch says it lists a part");
    expect(
        await evaluate(`${rows}[0].textContent==="All organizations"`),
        "the switch opens with all organizations first",
    );
    await evaluate(`(()=>{const el=document.querySelector('[cmdk-input]');
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(el,"Tenant 796");
        el.dispatchEvent(new Event("input",{bubbles:true}))})()`);
    await wait(
        `${rows}.map((e)=>e.textContent).join()==="Tenant 796"&&!${status}`,
        "typing finds an organization past the first page, and lists organizations only",
    );
    await evaluate(`document.querySelector('[cmdk-item]').click()`);
    await wait(
        scoped("/organizations/796/hosts", "Tenant 796"),
        "the switch opens the other organization on the same page",
    );
    fixture.organizations = [];
    // [where one is, what is picked, where that leads]: the same page, a record's list, or the overview
    for (const [from, name, to] of [
        [`${ORG}/hosts`, "All organizations", "/hosts"],
        [`${ORG}/findings/501`, "All organizations", "/findings"],
        [`${ORG}/sessions`, "All organizations", "/sessions"],
        [`${ORG}/graph`, "All organizations", "/graph"],
        [`${ORG}/recon`, "All organizations", "/overview"],
        [`${ORG}/settings`, "All organizations", "/overview"],
        [`${ORG}/${PANES[0]}`, "All organizations", "/overview"],
        ["/usage", "Workspace A", `${ORG}/usage`],
        ["/sessions", "Workspace A", `${ORG}/sessions`],
        ["/settings/appearance", "Workspace A", ORG],
        ["/fingerprints", "Workspace A", ORG],
    ]) {
        await open(from);
        await wait(`!!document.querySelector('${scope}')`, `${from}: the switch`);
        await pick(name);
        await wait(scoped(to, name), `${from}: ${name} opens ${to}`);
    }
    // The items stand in the same places on both sides, so a change of organization moves nothing under the pointer
    const places = `[...document.querySelectorAll('${nav} [data-nav-block]:not([data-nav-block="pending"]) a, [data-page-tabs] a')].map((a)=>{const r=a.getBoundingClientRect();return a.closest('nav').matches('[data-page-tabs]')?Math.round(r.top):[Math.round(r.top),Math.round(r.left)].join()})`;
    await open("/hosts");
    await wait(`!!document.querySelector('${nav} a[href="/hosts"]')`, "the sidebar of all organizations");
    const all = await evaluate(places);
    await pick("Workspace A");
    await wait(
        `${scoped(`${ORG}/hosts`, "Workspace A")}&&!!document.querySelector('${nav} a[href="${ORG}/hosts"]')&&!!document.querySelector('${nav} a[href*="/plugins/motive/"]')`,
        "hosts",
    );
    const one = await evaluate(places);
    expect(JSON.stringify(all) === JSON.stringify(one), `the items stay in place (${JSON.stringify([all, one])})`);
    await evaluate(`document.querySelector('${scope}').click()`);
    const manage = `[...document.querySelectorAll('[data-slot="popover-content"] a[href="/organizations"]')][0]`;
    await wait(`!!${manage}`, "the way to the ledger");
    await evaluate(`${manage}.click()`);
    await wait(scoped("/organizations", "All organizations"), "the switch leads to the organizations ledger");
    await open(ORG);
    await wait(`!!document.querySelector('${nav} a[href="${ORG}/findings"]')`, "the organization's sidebar");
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
    await section("resources");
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
