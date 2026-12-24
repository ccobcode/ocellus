// - a host's, an asset's and a resource's detail page: one header line (the kind's mark, the title and the actions), under
//   it the block of the record's facts (only those with a value) and then one row of tabs listing only the sections the
//   record fills with their counts, the first open and one section shown at a time; a table whose columns all have widths
//   is as wide as its columns, the rest of the width left to its right; a resource's list opens it, its facts link its
//   organization, a bare one is its facts and its access, its header holds one action (copying its secret, the rest in
//   its menu) and its secret shows in place only on Show; at 390 nothing overflows the page;
// - a survey job and a probe job open their own detail from the list's title and no row expands in place; the detail's header
//   holds one action (to the job's host or resource), its bands are only what the job filled, and Back
//   returns to the list;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { resourceSecret } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open, resize, checkLayout }) {
    // A resource's detail page, like a host's and an asset's: one header line (mark, title, actions), under it the block
    // of facts (the organization as a link, the source and the times), then one row of tabs listing only the sections its
    // fields fill (access with its extra fields first and open, reachability, scope, source and remark), its secret off
    // the page. A bare resource is its facts and its access. At 390 nothing overflows the page. Misses are reported
    // together.
    {
        const misses = [];
        const expect = (ok, message) => ok || misses.push(message);
        const readDetail = (subject) => `(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const head=main.querySelector('[${subject}]');
            return {
                title:main.querySelector('[data-page-header] h1')?.textContent.trim()??null,
                facts:head?Object.fromEntries([...head.querySelectorAll('dl>div')].map((d)=>[d.querySelector('dt').textContent.trim(),d.querySelector('dd').textContent.trim()])):{},
                links:head?[...head.querySelectorAll('a')].map((a)=>a.getAttribute('href')):[],
                tabs:[...main.querySelectorAll('[data-detail-sections] [role=tab]')].map((b)=>b.innerText.replace(/\\s+/g," ").trim()),
                under:!main.querySelector('[data-page-header] [data-detail-facts]')&&!!main.querySelector('[data-page-header]')?.nextElementSibling?.matches('[data-detail-facts]')&&!!main.querySelector('[data-page-header]')?.nextElementSibling?.nextElementSibling?.matches('[data-detail-sections]'),
                rows:[...main.querySelectorAll('[data-band] a[href]')].map((a)=>a.getAttribute('href')),
                empty:main.querySelectorAll('[data-band-empty]').length,
                text:main.innerText,
                pageOverflow:document.scrollingElement.scrollWidth-document.scrollingElement.clientWidth,
            };
        })()`;
        const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
        const show = (d) =>
            JSON.stringify({
                title: d.title,
                facts: d.facts,
                links: d.links,
                tabs: d.tabs,
                under: d.under,
                rows: d.rows,
            });
        const visit = async (route, subject) => {
            await open(route);
            await wait(`!!document.querySelector('[${subject}]')`, route);
            await sleep(300);
            return evaluate(readDetail(subject));
        };
        for (const [width, height, mobile] of [
            [1440, 900, false],
            [390, 844, true],
        ]) {
            await resize(width, height, mobile);
            const at = `${width}px`;
            const key701 = await visit("/resources/701", "data-detail-facts");
            expect(
                key701.title === "Shop deploy key" && same(key701.links, ["/organizations/101"]),
                `${at}: the resource's subject links its organization (${show(key701)})`,
            );
            expect(
                same(key701.tabs, ["Access", "Reachability", "Scope", "Source", "Remark"]) &&
                    key701.under &&
                    key701.text.includes("SHA256:4h0w0pXl6mZ3d9B1e2Qk") &&
                    !key701.text.includes(resourceSecret),
                `${at}: the resource's facts sit under its header and its tabs right under them: access (with its extra fields), reachability, scope, source and remark, and its secret is not on the page (${show(key701)})`,
            );
            expect(
                key701.pageOverflow <= 1,
                `${at}: no horizontal page overflow on the resource (${key701.pageOverflow}px)`,
            );
            if (mobile) await checkLayout("mobile resource");
            const bare702 = await visit("/resources/702", "data-detail-facts");
            expect(
                same(bare702.tabs, ["Access"]) && bare702.title === "svc-report" && "Created" in bare702.facts,
                `${at}: a bare resource is its facts (with its time) and its access (${show(bare702)})`,
            );
        }
        await resize(1440, 900);
        // The resource's one solid action copies its secret (the title in the heading copies itself and is no action); the access card shows it in place on Show and drops it on Hide
        await open("/resources/701");
        await wait(`!!document.querySelector('[data-resource-access]')`, "the resource page");
        const solid = await evaluate(
            `[...document.querySelectorAll('[data-main-surface] header button:not(h1 button), [data-main-surface] header a:not(dl a)')].filter((b)=>b.getClientRects().length>0&&b.textContent.trim()).map((b)=>b.textContent.trim())`,
        );
        expect(
            JSON.stringify(solid) === JSON.stringify(["Copy secret"]),
            `the resource's header holds one action, the rest in its menu (${JSON.stringify(solid)})`,
        );
        const toggleSecret = `[...document.querySelectorAll('[data-resource-access] button')].find((b)=>b.textContent.trim()==="Show"||b.textContent.trim()==="Hide").click()`;
        await evaluate(toggleSecret);
        await wait(
            `document.querySelector('[data-resource-access]').textContent.includes(${JSON.stringify(resourceSecret)})`,
            "the resource's secret in its access card",
        );
        await evaluate(toggleSecret);
        await wait(
            `!document.querySelector('[data-resource-access]').textContent.includes(${JSON.stringify(resourceSecret)})`,
            "the resource's secret dropped on Hide",
        );
        assert.deepEqual(misses, [], "the resource detail page");
    }

    // A survey job and a probe job: the list's title opens the job's detail, a row expands nothing in place
    {
        const main = `([...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0))`;
        for (const [list, href, subject, bands, solid, text] of [
            [
                "/surveys",
                "/organizations/101/surveys/7101",
                "data-survey-detail",
                ["Result", "Node Tasks", "Remark"],
                ["Open Host"],
                ["203.0.113.10 :443", "scanned=65535", "Quarterly sweep"],
            ],
            [
                "/probes",
                "/organizations/101/probes/7201",
                "data-probe-detail",
                ["Route", "Collectors", "Sensitive Tables", "Buckets", "Backfill"],
                ["Open Resource"],
                ["uid=0(root) on shop-1", "shop.users", "1287", "public-read-list"],
            ],
        ]) {
            await open(list);
            await wait(`${main}?.querySelectorAll('tbody tr').length === 1`, `${list} lists its job`);
            const row = await evaluate(
                `(()=>{const tr=${main}.querySelector('tbody tr');tr.click();return {chevron:!!tr.querySelector('.lucide-chevron-right'),rows:${main}.querySelectorAll('tbody tr').length,at:location.pathname}})()`,
            );
            await sleep(200);
            assert.deepEqual(
                { ...row, rows: await evaluate(`${main}.querySelectorAll('tbody tr').length`) },
                { chevron: false, rows: 1, at: list },
                `${list}: a row has no chevron and clicking it expands nothing`,
            );
            await evaluate(`${main}.querySelector('tbody a[href="${href}"]').click()`);
            await wait(
                `location.pathname==="${href}"&&!!${main}?.querySelector('[${subject}] [data-band]')`,
                `${list}: the job's title opens its detail`,
            );
            const d = await evaluate(`(()=>{const m=${main};return {
                bands:[...m.querySelectorAll('[data-band-head] h2')].map((h)=>h.firstChild.textContent.trim()),
                solid:[...m.querySelectorAll('header button:not(h1 button), header a:not(dl a)')].filter((b)=>b.getClientRects().length>0&&b.textContent.trim()).map((b)=>b.textContent.trim()),
                nav:[...document.querySelectorAll('[data-left-sidebar] a[aria-current="page"], [data-frame-tabs] a[aria-current="page"]')].filter((e)=>e.getClientRects().length>0).map((e)=>e.getAttribute('href')),
                text:m.innerText,
            }})()`);
            assert.deepEqual(
                { bands: d.bands, solid: d.solid, nav: d.nav, text: text.filter((x) => !d.text.includes(x)) },
                { bands, solid, nav: ["/organizations/101", "/organizations/101/recon"], text: [] },
                `${href}: the job's bands, its one action, its organization and the Jobs tab highlighted, and the job's values`,
            );
            await evaluate(`history.back()`);
            await wait(`location.pathname==="${list}"`, `${href}: Back returns to ${list}`);
        }
    }
}
