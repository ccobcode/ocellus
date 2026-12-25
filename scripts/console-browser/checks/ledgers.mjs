// - every list page (the console's, an organization's section, a settings section, a Motive pane) lays out its controls one
//   way, each in the slot of its kind (@ocellus/design's LedgerLayout): a page's header holds search, Graph, refresh,
//   other actions and create (last), its filter row the switches on the left and the dropdown filters on the right; an
//   organization's section has its root page's header and filter row, less the organization filter, and a graph's header
//   (GraphHeadRow) is laid out the same; every page of the navigation is in the check's table;
// - a list taken as one page of 200 says so when the server holds more: the organizations ledger and the networks page name
//   how many they list of how many there are, and the sidebar's node badge counts to a lower bound (1+);
// - a list's table fills the page: only its rows scroll, the column heads stay over them (also where the columns are wider
//   than the page) and the pager sits on the window's bottom edge, however few rows there are;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { fixture } from "../fixtures/ocellus.mjs";
import { origin } from "../server.mjs";

export default async function ({ evaluate, wait, open, resize }) {
    // Every list page lays out its controls one way (@docs/internals/console.md; @ocellus/design's LedgerLayout marks each
    // control's place with data-ledger-slot). The header holds, after its title, the search, the asset Graph entry,
    // refresh, one other action, the More menu for the rest and create, last; the filter row under it holds the switches
    // on the left and the dropdown filters (organization first) and a selection's actions on the right. An organization's
    // section is its root page laid out the same way, less the organization filter (and the networks kind tabs: an
    // organization's few planes need no filter); a plugin's pane and a graph's header (GraphHeadRow) keep to the same
    // places. Every control sits in the slot of its kind, and the actions slot shows at most one control. Each page of the
    // navigation (the console's, an organization's tabs, the settings') is in this table, so a new page has to be added: its
    // slots in reading order ("header | row start | row end", a trailing ? marks a slot the fixture may leave empty), or
    // null for a page without a list toolbar.
    const ORG = "/organizations/101";
    const toolbars = {
        "/overview": null,
        "/organizations": "search refresh create",
        "/findings": "search graph refresh create | tabs | organization filters",
        "/usage": "refresh | tabs | organization filters",
        "/sessions": null,
        "/networks": "search graph refresh menu? create | tabs | organization",
        "/hosts": "search graph refresh create | tabs | organization filters?",
        "/assets": "search graph refresh create | tabs | organization filters?",
        "/resources": "search graph refresh create | tabs | organization filters selection?",
        "/paths": "search refresh create | | organization filters",
        "/surveys": "search refresh actions create | tabs | organization",
        "/probes": "search refresh actions | tabs | organization filters",
        "/exclusions": "search refresh actions menu create | tabs | organization filters",
        "/fingerprints": "search refresh create | tabs | filters",
        "/learning/fingerprints": "search refresh create | tabs |",
        "/probe-rules": "search refresh create | tabs | filters",
        "/expkit": "search refresh | tabs | filters?",
        "/learning/expkit": "search refresh create | tabs |",
        "/nodes": "refresh create",
        "/bridges": "search graph refresh create | tabs | organization",
        "/browser-sessions": "search refresh create? | tabs | organization filters?",
        "/docker": "search refresh create | tabs | filters?",
        [ORG]: null,
        [`${ORG}/sessions`]: null,
        "/graph": "actions | tabs | organization",
        [`${ORG}/findings`]: "search graph refresh create | tabs | filters",
        [`${ORG}/usage`]: "refresh | tabs | filters",
        [`${ORG}/networks`]: "search graph refresh menu? create",
        [`${ORG}/hosts`]: "search graph refresh create | tabs | filters?",
        [`${ORG}/assets`]: "search graph refresh create | tabs | filters?",
        [`${ORG}/paths`]: "search refresh create | | filters",
        [`${ORG}/resources`]: "search graph refresh create | tabs | filters selection?",
        [`${ORG}/recon`]: null,
        [`${ORG}/surveys`]: "search refresh actions create | tabs |",
        [`${ORG}/probes`]: "search refresh actions | tabs | filters",
        [`${ORG}/exclusions`]: "search refresh actions menu create | tabs | filters",
        [`${ORG}/bridges`]: "search graph refresh create | tabs |",
        [`${ORG}/browser-sessions`]: "search refresh create | tabs | filters?",
        [`${ORG}/settings`]: null,
        [`${ORG}/plugins/motive/goals`]: "search create | tabs | filters?",
        [`${ORG}/plugins/motive/workbench`]: "search create? | tabs |",
        [`${ORG}/plugins/motive/graph`]: "search actions menu | tabs | filters?",
        "/settings": null,
        "/settings/appearance": null,
        "/settings/notifications": null,
        "/settings/shortcuts": null,
        "/settings/sessions": "| tabs | selection?",
        "/settings/providers": "refresh create",
        "/settings/runtime": null,
        "/settings/sandbox": null,
        "/settings/mcp-servers": "refresh create",
        "/settings/plugins": "refresh create",
        "/settings/automators": null,
        "/settings/teams": "| tabs? |",
        "/settings/roles": "search refresh | tabs |",
        "/settings/memories": "search refresh create | tabs | organization filters?",
        "/settings/skills": "search refresh create | tabs |",
        "/settings/failed-requests": "refresh | tabs | organization filters",
        "/settings/bug-reports": "refresh | tabs | filters",
    };
    // The places in reading order: every page's toolbar keeps to them, whatever its table row says
    const order = {
        head: ["search", "graph", "refresh", "actions", "menu", "create"],
        start: ["tabs"],
        end: ["organization", "filters", "selection"],
    };
    const visible = `(e)=>e.getClientRects().length>0`;
    // The navigation's pages: the console's, an organization's (its own pages, not its sessions) and the settings'
    const route = (href) => {
        const u = new URL(href, origin);
        return decodeURIComponent(u.pathname + u.search);
    };
    const linked = new Set();
    for (const [at, links] of [
        ["/hosts", `[data-left-sidebar] a[href], [data-section-tabs] a[href]`],
        ["/surveys", `[data-section-tabs] a[href]`],
        ["/fingerprints", `[data-section-tabs] a[href]`],
        ["/nodes", `[data-section-tabs] a[href]`],
        [`${ORG}/hosts`, `[data-frame-tabs] a[href], [data-section-tabs] a[href]`],
        [`${ORG}/recon`, `[data-section-tabs] a[href]`],
        [`${ORG}/bridges`, `[data-section-tabs] a[href]`],
        ...["appearance", "providers", "mcp-servers", "teams", "failed-requests"].map((page) => [
            `/settings/${page}`,
            `[data-frame-tabs] a[href], [data-section-tabs] a[href]`,
        ]),
    ]) {
        await open(at);
        await wait(`[...document.querySelectorAll('${links}')].some(${visible})`, `the sidebar of ${at}`);
        const hrefs = await evaluate(
            `[...document.querySelectorAll('${links}')].filter(${visible}).map((a)=>a.getAttribute('href'))`,
        );
        for (const href of hrefs) linked.add(route(href));
    }
    assert.deepEqual(
        [...linked].filter((r) => !(r in toolbars)),
        [],
        "every page of the navigation is in the toolbar table (add a new page with its slots, or null)",
    );

    const read = `(()=>{
            const shown=${visible};
            const main=[...document.querySelectorAll('[data-main-surface]')].filter(shown).pop();
            if(!main)return null;
            const head=[...main.querySelectorAll('[data-page-header]')].find(shown);
            const row=[...main.querySelectorAll('[data-filter-row]')].find(shown);
            // A slot counts when it holds something on screen (a slot is display: contents, its children are the boxes)
            const slots=(el)=>el?[...el.querySelectorAll('[data-ledger-slot]')]
                .filter((s)=>[...s.querySelectorAll('*')].some(shown)).map((s)=>s.dataset.ledgerSlot):[];
            const misplaced=[];
            for(const zone of [head,row].filter(Boolean)){
                const title=zone.querySelector('h1');
                for(const el of zone.querySelectorAll('input:not([type=checkbox]):not([type=file]):not([type=hidden]),fieldset,[data-slot=select-trigger],[role=combobox],button,a')){
                    if(!shown(el))continue;
                    // a switch's or a select's own parts, a search's clear button
                    if(!el.matches('fieldset')&&el.closest('fieldset'))continue;
                    if(!el.matches('[data-slot=select-trigger],[role=combobox]')&&el.closest('[data-slot=select-trigger],[role=combobox]'))continue;
                    if(el.matches('button')&&el.closest('form'))continue;
                    // what comes before a header's title is not the toolbar's
                    if(title&&title.compareDocumentPosition(el)&Node.DOCUMENT_POSITION_PRECEDING)continue;
                    // nor are the links to the pages beside this one
                    if(el.closest('[data-section-tabs]'))continue;
                    const slot=el.closest('[data-ledger-slot]')?.dataset.ledgerSlot??'';
                    const kind=el.matches('input')?'search':el.matches('fieldset')?'switch':el.matches('[data-slot=select-trigger],[role=combobox]')?'select':el.getAttribute('data-variant')==='default'?'solid':'action';
                    const ok={search:['search'],switch:['tabs'],select:['organization','filters'],solid:['create','selection']}[kind]?.includes(slot)??slot!=='';
                    if(!ok)misplaced.push(kind+' in '+(slot||'no slot')+': '+(el.getAttribute('aria-label')||el.textContent).trim().slice(0,30));
                }
            }
            // one other action stays out, the rest go into the More menu
            const crowded=[head,row].filter(Boolean).flatMap((zone)=>[...zone.querySelectorAll('[data-ledger-slot="actions"]')])
                .map((s)=>[...s.querySelectorAll('button,a')].filter(shown).length).filter((n)=>n>1);
            return {
                head:slots(head),
                start:slots(row?.querySelector('[data-filter-row-start]')),
                end:slots(row?.querySelector('[data-filter-row-end]')),
                misplaced,
                crowded,
            };
        })()`;
    // The observed slots match the table's: in its order, every slot without ? there
    const matches = (seen, spec) => {
        let i = 0;
        for (const token of spec.split(/\s+/).filter(Boolean)) {
            const name = token.replace(/\?$/, "");
            if (seen[i] === name) i++;
            else if (!token.endsWith("?")) return false;
        }
        return i === seen.length;
    };
    const inOrder = (seen, places) =>
        seen.every((s, i) => places.includes(s) && (i === 0 || places.indexOf(seen[i - 1]) < places.indexOf(s)));
    const wrong = [];
    for (const [path, spec] of Object.entries(toolbars)) {
        if (spec === null) continue;
        fixture.realMotive = path.includes("/plugins/motive/");
        await open(path);
        const [head = "", start = "", end = ""] = spec.split("|");
        const fits = (seen) => {
            if (!seen) return false;
            return (
                matches(seen.head, head) &&
                matches(seen.start, start) &&
                matches(seen.end, end) &&
                inOrder(seen.head, order.head) &&
                inOrder(seen.start, order.start) &&
                inOrder(seen.end, order.end) &&
                seen.misplaced.length === 0 &&
                seen.crowded.length === 0
            );
        };
        // the page's data (and a plugin's bundle) arrive after the frame: look again until it fits or time is up
        let seen = null;
        for (let i = 0; i < 50 && !fits(seen); i++) {
            if (i) await sleep(100);
            seen = await evaluate(read);
        }
        if (!fits(seen)) wrong.push(`${path}: ${JSON.stringify(seen)} (expected "${spec}")`);
    }
    fixture.realMotive = false;
    assert.deepEqual(wrong, [], "every list page lays its toolbar out one way, each control in the slot of its kind");
    // A header with more secondary actions than one keeps to one line at 1440px: the exclusions' test target stays out,
    // batch import goes into More
    await resize(1440, 900);
    await open("/exclusions");
    await wait(
        `!![...document.querySelectorAll('[data-main-surface] [data-page-header] [data-ledger-slot="menu"] button')].find(${visible})`,
        "the exclusions header",
    );
    const exclusionsHead = await evaluate(`(()=>{
            const shown=${visible};
            const head=[...document.querySelectorAll('[data-main-surface] [data-page-header]')].find(shown);
            const mids=[head.querySelector('[data-section-tabs]'),...head.querySelectorAll('input,button,a')].filter((e)=>shown(e)&&!e.closest('[data-section-tabs] a'))
                .map((e)=>{const r=e.getBoundingClientRect();return (r.top+r.bottom)/2;});
            return {
                spread:Math.round(Math.max(...mids)-Math.min(...mids)),
                actions:[...head.querySelectorAll('[data-ledger-slot="actions"] button')].filter(shown).map((b)=>b.textContent.trim()),
            };
        })()`);
    assert.ok(
        exclusionsHead.spread <= 4 && JSON.stringify(exclusionsHead.actions) === JSON.stringify(["Test Target"]),
        `the exclusions header fits one line at 1440px, one secondary action out and the rest in More (${JSON.stringify(exclusionsHead)})`,
    );

    // Every page is named once: the lit link of its group's row is the title, on the left edge of the text under it, and
    // going between the group's pages moves neither the row nor the list below it. All of them, and the pages that stand
    // alone, write their title in one style on one line and a line under it, so the content starts at one height
    const heads = new Map();
    const headOf = async (page) => {
        const head = await evaluate(`(()=>{
            const head=document.querySelector('[data-main-surface] [data-page-header]'),row=head.querySelector('[data-section-tabs]');
            const title=row?.querySelector('[aria-current]')??head.querySelector('h1'),s=getComputedStyle(title),box=title.getBoundingClientRect();
            const note=head.querySelector('[data-page-description]'),bar=document.querySelector('[data-topbar]').getBoundingClientRect().bottom;
            return [s.fontSize,s.fontWeight,Math.round((row??title).getBoundingClientRect().left),Math.round((box.top+box.bottom)/2-bar),note?.textContent.trim()?note.offsetHeight:0,Math.round(head.getBoundingClientRect().bottom-bar)].join(" ")})()`);
        heads.set(head, [...(heads.get(head) ?? []), page]);
    };
    for (const group of [
        "/hosts",
        "/surveys",
        "/fingerprints",
        "/nodes",
        "/settings/appearance",
        "/settings/providers",
        "/settings/mcp-servers",
        "/settings/teams",
        "/settings/failed-requests",
        "/organizations/101/hosts",
        "/organizations/101/recon",
        "/organizations/101/bridges",
    ]) {
        await open(group);
        await wait(`!!document.querySelector('[data-section-tabs]')`, `${group}: the group's links`);
        const pages = await evaluate(
            `[...document.querySelectorAll('[data-section-tabs] a')].map((a)=>a.getAttribute('href'))`,
        );
        const tops = [];
        for (const page of pages) {
            await evaluate(`document.querySelector('[data-section-tabs] a[href="${page}"]').click()`);
            await wait(
                `location.pathname==="${page}"&&!!document.querySelector('[data-page-header] [data-section-tabs] a[aria-current="page"][href="${page}"]')`,
                `${page} from its group's row`,
            );
            const got = await evaluate(`(()=>{
                const head=document.querySelector('[data-page-header]'),row=head.querySelector('[data-section-tabs]');
                const name=row.querySelector('[aria-current]').firstChild.textContent;
                return {named:[...document.querySelectorAll('[data-main-surface] h1,[data-main-surface] h2')].filter((h)=>h.getClientRects().length>0&&h.offsetWidth>1&&h.textContent.trim()===name).length,
                    left:row.getBoundingClientRect().left-head.getBoundingClientRect().left,top:Math.round(row.getBoundingClientRect().top),height:head.offsetHeight}})()`);
            assert.deepEqual(
                [got.named, got.left],
                [0, 0],
                `${page} is named by its link alone, on the text's left edge`,
            );
            tops.push(`${got.top} ${got.height}`);
            await headOf(page);
        }
        assert.equal(new Set(tops).size, 1, `${group}: the header keeps its place and height (${tops})`);
    }
    // In a narrower window, or a wider font, the search box gives way before the actions leave the title's line
    await resize(1366, 900);
    const narrow = [];
    for (const page of ["/networks", "/hosts", "/assets", "/paths", "/resources"]) {
        await open(page);
        await wait(`!!document.querySelector('[data-page-header] [data-section-tabs]')`, `${page} at 1366px`);
        narrow.push(await evaluate(`document.querySelector('[data-page-header]').offsetHeight`));
    }
    assert.equal(new Set(narrow).size, 1, `the asset pages share one header height at 1366px (${narrow})`);
    await resize(1440, 900);
    for (const page of [
        "/organizations",
        "/findings",
        "/usage",
        "/graph",
        "/organizations/101/findings",
        "/organizations/101/usage",
        "/organizations/101/settings",
        "/organizations/101/graph",
    ]) {
        await open(page);
        await wait(`!!document.querySelector('[data-main-surface] [data-page-header] h1')`, `${page}: its header`);
        await headOf(page);
    }
    assert.equal(heads.size, 1, `every page has one kind of title row (${JSON.stringify([...heads])})`);

    // A list taken as one page of 200 (the organizations ledger, the private networks behind the merge entries, the active
    // nodes behind the sidebar badge) says so when the server holds more: the ledgers name how many they list of how
    // many there are, and the node badge is a lower bound
    fixture.capped = true;
    const notice = async (path, what) => {
        await open(path);
        await wait(`!![...document.querySelectorAll('[data-cap-notice]')].find(${visible})`, what);
        return evaluate(`[...document.querySelectorAll('[data-cap-notice]')].find(${visible}).textContent`);
    };
    assert.equal(
        await notice("/organizations", "the organizations ledger's cap notice"),
        "Listing the first 1 of 201 organizations. Search from the command palette to open the others.",
        "the organizations ledger says it lists one page of the organizations the server holds",
    );
    assert.equal(
        await notice("/networks", "the networks page's cap notice"),
        "Merge entries only count the first 2 of 201 private networks. Filter by organization for exact entries.",
        "the networks page says its merge entries count one page of the private networks",
    );
    await open("/nodes");
    await wait(
        `!![...document.querySelectorAll('[data-left-sidebar] [data-nav-badge="warning"]')].find(${visible})`,
        "the nodes badge",
    );
    const nodesBadge =
        await evaluate(`(()=>{const b=[...document.querySelectorAll('[data-left-sidebar] [data-nav-badge="warning"]')].find(${visible});
        return {href:b.closest('a').getAttribute('href'),value:b.querySelector('[aria-hidden]').textContent,hint:b.title}})()`);
    assert.deepEqual(
        nodesBadge,
        {
            href: "/nodes",
            value: "1+",
            hint: "At least 1 node offline, awaiting upgrade or not connected (nodes beyond the first 1 are not counted)",
        },
        "the nodes badge counts the one page of active nodes and says it is a lower bound",
    );
    fixture.capped = false;

    // A list's table fills the page: its rows scroll in their own box, down and sideways, under column heads that stay,
    // and the pager sits on the window's bottom edge. Few rows leave the room between them and the pager empty; an empty
    // list has no pager and its note takes the room
    const table = `(()=>{
        const main=[...document.querySelectorAll('[data-main-surface]')].find(${visible});
        const box=main.querySelector('[data-table-frame]'),pager=main.querySelector('[data-pagination]');
        const y=(e,side)=>Math.round(e.getBoundingClientRect()[side]);
        return {page:document.scrollingElement.scrollHeight-innerHeight,bar:y(document.querySelector('[data-topbar]'),'bottom'),
            head:y(main.querySelector('[data-page-header]'),'top'),top:y(box,'top'),bottom:y(box,'bottom'),
            heads:y(box.querySelector('thead th'),'top'),last:y(box.querySelector('tbody tr:last-child')??box,'bottom'),
            pager:pager&&[y(pager,'top'),innerHeight-y(pager,'bottom')],over:box.scrollHeight-box.clientHeight,wide:box.scrollWidth-box.clientWidth}})()`;
    const box = `[...document.querySelectorAll('[data-main-surface]')].find(${visible}).querySelector('[data-table-frame]')`;
    fixture.realMotive = true;
    for (const [path, width, height, sideways, down] of [
        ["/findings", 1440, 900, false, false],
        ["/findings", 1440, 420, false, true],
        ["/findings", 1000, 460, true, true],
        ["/hosts", 1440, 900, true, false],
        ["/organizations/101/findings", 1440, 440, false, true],
        ["/organizations/101/plugins/motive/goals", 1440, 900, false, false],
        ["/organizations/101/plugins/motive/workbench", 1440, 900, false, false],
        ["/findings", 390, 500, true, true],
    ]) {
        const at = `${path} at ${width}x${height}`;
        await resize(width, height, width < 768);
        await open(path);
        await wait(`!!${box}?.querySelector('thead th')`, `${at}: its table`);
        await evaluate(`${box}.scrollTo(0,0)`);
        const rest = await evaluate(table);
        assert.ok(
            rest.page <= 0 && rest.heads === rest.top,
            `${at}: the page itself does not scroll (${JSON.stringify(rest)})`,
        );
        assert.ok(
            rest.pager ? rest.pager[1] === 0 && Math.abs(rest.pager[0] - rest.bottom) <= 1 : height - rest.bottom === 0,
            `${at}: the pager is on the window's bottom edge, right under the rows' box (${JSON.stringify(rest)})`,
        );
        assert.deepEqual([rest.wide > 0, rest.over > 0], [sideways, down], `${at}: which ways the rows scroll`);
        await evaluate(`${box}.scrollTo(9999,9999)`);
        await sleep(100);
        const end = await evaluate(table);
        assert.deepEqual(
            [end.head, end.top, end.heads, end.pager],
            [rest.head, rest.top, rest.heads, rest.pager],
            `${at}: scrolled to the end, the header, the column heads and the pager are where they were`,
        );
        if (down)
            assert.ok(end.last <= end.bottom, `${at}: the last row is in sight at the end (${JSON.stringify(end)})`);
    }
    fixture.realMotive = false;
    await resize(1440, 900);
}
