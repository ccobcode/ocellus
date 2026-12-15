// - a finding's detail page: the findings list opens it, it reads as a document: one page header whose title and facts (the
//   organization among them) line up with the centred column below, the large seal stamped on that column's right end, its
//   bands in that column: the
//   numbered write-up (tables and code blocks in a readable measure, a wide table scrolling inside its own box), boundaries,
//   derivation, affected assets (each opening the asset) and the remark; a finding with none of them shows the write-up band
//   only, holding one quiet row; at 390 nothing overflows the page;
import assert from "node:assert/strict";
import { findings } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open, resize, checkLayout }) {
    // A finding's detail page spans the standard page width: one slim page header in a single row (back, the large seal leading
    // the one-line title, the actions), the facts block with the organization under the header, the bands in order below with the
    // write-up's sections numbered, a table and a code block in it, the affected assets each opening its asset; a finding
    // with nothing written shows the write-up band alone with one quiet row. At 390 the page does not overflow while the wide
    // table scrolls inside its own box. Misses are collected and reported together.
    const misses = [];
    const expect = (ok, message) => ok || misses.push(message);
    const readFinding = `(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const subject=main.querySelector('[data-detail-facts]');
            const head=main.querySelector('[data-page-header]');
            const seal=head&&[...head.querySelectorAll('[title]')].find((e)=>e.title.startsWith('Severity: '));
            const md=main.querySelector('[data-band] .md');
            const wrap=md?.querySelector('table')?.parentElement;
            const r=(el)=>el.getBoundingClientRect();
            const paper=main.querySelector('[data-detail-paper]');
            const scroller=paper?.parentElement;
            const title=head?.querySelector('h1');
            return {
                paper:paper&&subject?{
                    width:Math.round(r(paper).width),
                    room:Math.round(scroller.clientWidth),
                    head:Math.round(r(head).height),
                    titleLines:Math.round(r(title).height/parseFloat(getComputedStyle(title).lineHeight)),
                    factsInHead:!!subject.closest('[data-page-header]'),
                    factsUnderHead:r(subject).top>=r(head).bottom,
                    sealInHead:seal?r(seal).top>=r(head).top&&r(seal).bottom<=r(head).bottom:false,
                    sealLeads:seal?r(seal).right<=r(title).left:false,
                    ruled:[...paper.querySelectorAll('[data-band]')].filter((b)=>getComputedStyle(b).borderTopWidth!=="0px").length,
                }:null,
                seal:seal?{title:seal.title,width:Math.round(r(seal).width),height:Math.round(r(seal).height)}:null,
                headings:[...main.querySelectorAll('h1,h2')].map((h)=>h.textContent.trim()),
                organization:!!subject?.querySelector('a[href="/organizations/101"]'),
                bands:[...main.querySelectorAll('[data-band-head] h2')].map((h)=>h.firstChild.textContent.trim()),
                empty:main.querySelectorAll('[data-band-empty]').length,
                sections:md?[...md.querySelectorAll(':scope>h2')].map((h)=>getComputedStyle(h,'::before').content):[],
                tables:md?md.querySelectorAll('table').length:0,
                code:md?md.querySelectorAll('pre').length:0,
                measure:md?Math.round(r(md).width):0,
                measureCap:md?Math.round(parseFloat(getComputedStyle(md.closest('[data-md-sections]')??md).maxWidth)||0):0,
                tableScroll:wrap?wrap.scrollWidth-wrap.clientWidth:null,
                assets:[...main.querySelectorAll('[data-band] a[href^="/assets/"]')].map((a)=>a.getAttribute('href')),
                pageOverflow:document.scrollingElement.scrollWidth-document.scrollingElement.clientWidth,
            };
        })()`;
    const title = findings[0].title.trim();
    for (const [width, height, mobile] of [
        [1440, 900, false],
        [390, 844, true],
    ]) {
        await resize(width, height, mobile);
        await open("/findings/501");
        await wait(`!!document.querySelector('[data-band] .md table')`, "the finding's write-up");
        const f = await evaluate(readFinding);
        const at = `${width}px`;
        expect(
            f.seal?.title === "Severity: Critical" && f.seal.width >= 40 && f.seal.height >= 40,
            `${at}: the subject leads with the large seal of its severity (${JSON.stringify(f.seal)})`,
        );
        expect(
            f.headings.includes(title),
            `${at}: the page header carries the full title (${JSON.stringify(f.headings)})`,
        );
        expect(
            f.paper &&
                f.paper.width === f.paper.room - 40 &&
                f.paper.titleLines === 1 &&
                (mobile || f.paper.head <= 96) &&
                !f.paper.factsInHead &&
                f.paper.factsUnderHead &&
                f.paper.sealInHead &&
                f.paper.sealLeads &&
                f.paper.ruled === 0,
            `${at}: the finding spans the standard page width under one slim page header whose seal leads the one-line title, its facts in a block under the header (${JSON.stringify(f.paper)})`,
        );
        expect(f.organization, `${at}: the subject links the finding's organization`);
        expect(
            JSON.stringify(f.bands) ===
                JSON.stringify(["Write-up", "Boundaries", "Derivation", "Affected Assets", "Remark"]),
            `${at}: the bands follow the finding's fields (${JSON.stringify(f.bands)})`,
        );
        expect(
            f.sections.length === 4 && f.sections.every((c) => c.startsWith("counter(")),
            `${at}: each section of the write-up is numbered (${JSON.stringify(f.sections)})`,
        );
        expect(f.tables === 1 && f.code === 1, `${at}: the write-up keeps its table and code block`);
        expect(
            f.measure > 0 &&
                f.measureCap > 0 &&
                !!f.paper &&
                f.measure <= f.measureCap &&
                f.measure >= Math.min(f.paper.width, f.measureCap) - 40,
            `${at}: the write-up fills the page width less its section gutter, up to a readable measure (${f.measure}px; paper ${f.paper?.width}px, measure ${f.measureCap}px)`,
        );
        expect(
            JSON.stringify(f.assets) === JSON.stringify(["/assets/9001", "/assets/9002"]),
            `${at}: each affected asset opens its asset (${JSON.stringify(f.assets)})`,
        );
        expect(f.pageOverflow <= 1, `${at}: no horizontal page overflow (${f.pageOverflow}px)`);
        const pinned = await evaluate(`(()=>{
                const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                const head=main.querySelector('[data-page-header]');
                const scroller=head.parentElement;
                scroller.scrollTop=600;
                const offset=Math.round(head.getBoundingClientRect().top-scroller.getBoundingClientRect().top);
                const scrolled=scroller.scrollTop>0;
                scroller.scrollTop=0;
                return {offset,scrolled};
            })()`);
        expect(
            pinned.scrolled && pinned.offset === 0,
            `${at}: the page header stays pinned while the finding scrolls (${JSON.stringify(pinned)})`,
        );
        if (mobile) {
            expect(f.tableScroll > 0, `${at}: the wide table scrolls inside its own box (${f.tableScroll}px)`);
            await checkLayout("mobile finding");
        }
        await open("/findings/502");
        await wait(`!!document.querySelector('[data-detail-facts]')`, "the finding without a write-up");
        const bare = await evaluate(readFinding);
        expect(
            JSON.stringify(bare.bands) === JSON.stringify(["Write-up"]) && bare.empty === 1,
            `${at}: a finding with nothing written shows the write-up band alone with one quiet row (${JSON.stringify(bare.bands)}, ${bare.empty} empty rows)`,
        );
    }
    await resize(1440, 900);
    assert.deepEqual(misses, [], "the finding detail page");
}
