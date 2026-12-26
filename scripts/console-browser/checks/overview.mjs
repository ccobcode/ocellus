// - the overview opens on its readouts, then risk: a tick and a latest row per open finding, each opening that finding, and its token usage
//   band spans the row (no session list); with one session running, the running readout opens that session; with sessions
//   running in many organizations it names one and counts the rest on one line, no taller, and opens the organizations;
// - the overview's bands, empty, loading and with data, at desktop and mobile widths: every band and readout a borderless
//   card (a filled surface), its header 20px inside the card's top, the first row 32px under the page header with no rule
//   between them, 16px between cards down and across, no line in the gutters, three rows of body beside a neighbour and
//   otherwise exactly the content when empty, one quiet row per
//   empty band (its action the next step for the data) and no illustration tiles, loading
//   and empty in the same frames, and from either to data only growth downward (no band shorter, each moved by what grew
//   above it); a band head's controls (the token usage window) sit at the band's right end, outside the title, and every
//   window asks the usage report in a form the server takes;
import assert from "node:assert/strict";
import { setTimeout as sleep } from "node:timers/promises";
import { fixture } from "../fixtures/ocellus.mjs";
import { rejected } from "../server.mjs";

export default async function ({ evaluate, wait, open, resize }) {
    // Under the readouts, risk: one tick per open finding and the latest findings, each opening that finding;
    // the token usage band has the whole row (the overview lists no sessions), as wide as the asset surface below it
    await open("/overview");
    await wait(
        `!!document.querySelector('[data-main-surface] [data-list-line] a[href*="/findings/"]')`,
        "the overview's latest findings",
    );
    const overview = await evaluate(`(()=>{
        const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
        const hrefs=(sel)=>[...main.querySelectorAll(sel)].map((a)=>a.getAttribute('href')).sort();
        const width=(title)=>Math.round([...main.querySelectorAll('[data-band]')].find((b)=>b.querySelector('[data-band-head] h2')?.textContent.startsWith(title))?.getBoundingClientRect().width??-1);
        return {ticks:hrefs('svg a'),latest:hrefs('[data-list-line] a[href*="/findings/"]'),
            sessions:[...main.querySelectorAll('a[href*="/sessions/"]')].filter((a)=>!a.closest('[data-readout]')).length,
            running:[...main.querySelectorAll('a[data-readout][href*="/sessions"]')].map((a)=>a.getAttribute('href')),
            usageSpansRow:width("Token Usage")>0&&width("Token Usage")===width("Asset Surface")};
    })()`);
    const openFindings = [501, 502, 503, 504, 505].map((id) => `/organizations/101/findings/${id}`);
    assert.deepEqual(
        overview,
        { ticks: openFindings, latest: openFindings, sessions: 0, running: ["/sessions/1016"], usageSpansRow: true },
        "the overview draws a tick and a latest row per open finding, each opening it, lists no sessions, opens the one running session from its readout and gives token usage the whole row",
    );

    {
        const readout = `[...document.querySelectorAll('[data-main-surface] [data-readout]')].find((e)=>e.textContent.startsWith("Running Sessions"))`;
        const height = `${readout}.querySelector('[data-running-where]').getBoundingClientRect().height`;
        const one = await evaluate(height);
        const tenants = Array.from({ length: 12 }, (_, i) => ({
            id: 1000 - i,
            name: `Tenant ${1000 - i} with a rather long organization name`,
        }));
        fixture.organizations = tenants;
        fixture.runningIn = tenants.slice(0, 11).map((o) => o.id);
        await open("/overview");
        await wait(`!!${readout}?.querySelector('[data-running-where]')`, "the running readout's organizations");
        assert.deepEqual(
            await evaluate(
                `(()=>{const r=${readout};const w=r.querySelector('[data-running-where]');return [r.getAttribute('href'),w.textContent,w.title.split(" · ").length,${height}]})()`,
            ),
            ["/organizations", "Workspace A+11 more", 12, one],
            "sessions running in many organizations take one line of the readout",
        );
        fixture.runningIn = [];
        fixture.organizations = [];
    }

    // Overview bands（@docs/internals/console.md#分段与空态）：every section is a borderless filled card（its header 20px
    // inside the card's top），the first row 32px under the page header，16px between cards down and across with nothing
    // drawn in the gutters, a band body keeps three rows beside a neighbour, an empty band holds exactly one quiet row and no
    // illustration tile, loading and empty draw the same frames, and data only grows downward. Misses are reported together.
    {
        // Bands are the sections under a title (h2) and the readouts; rules and dividers are measured from rendered
        // borders and 1px pseudo-elements, not class names.
        const measureBands = `(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const box=(el)=>{const r=el.getBoundingClientRect();return {top:r.top,bottom:r.bottom,left:r.left,right:r.right,width:r.width,height:r.height}};
            const ink=(c)=>c&&c!=='transparent'&&!/rgba\\([^)]*,\\s*0\\)$/.test(c);
            const lines=[];
            for(const el of main.querySelectorAll('*')){
                const r=el.getBoundingClientRect();if(!r.width&&!r.height)continue;
                const s=getComputedStyle(el);
                for(const [side,dir] of [['Top','h'],['Bottom','h'],['Left','v'],['Right','v']]){
                    const w=parseFloat(s['border'+side+'Width']);
                    if(!(w>0)||s['border'+side+'Style']==='none'||!ink(s['border'+side+'Color']))continue;
                    if(dir==='h')lines.push({dir,y:side==='Top'?r.top:r.bottom-w,x1:r.left,x2:r.right});
                    else lines.push({dir,x:side==='Left'?r.left:r.right-w,y1:r.top,y2:r.bottom});
                }
                for(const p of ['::before','::after']){
                    const ps=getComputedStyle(el,p);
                    if(ps.content==='none'||ps.display==='none'||ps.position!=='absolute'||!ink(ps.backgroundColor))continue;
                    const w=parseFloat(ps.width),h=parseFloat(ps.height),x=r.left+parseFloat(ps.left),y=r.top+parseFloat(ps.top);
                    if(w<=1.5&&h>8)lines.push({dir:'v',x,y1:y,y2:y+h});
                    else if(h<=1.5&&w>8)lines.push({dir:'h',y,x1:x,x2:x+w});
                }
            }
            const name=(h2)=>{const f=h2.firstChild;return ((f&&f.nodeType!==3?f.firstChild:f)?.textContent??'').trim()};
            // How far down a body has anything drawn: visible text, SVG marks, filled or bordered boxes
            const inkBottom=(root)=>{
                let bottom=root.getBoundingClientRect().top;
                const walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT);
                for(let n;(n=walker.nextNode());){
                    if(!n.textContent.trim()||getComputedStyle(n.parentElement).visibility==='hidden')continue;
                    const range=document.createRange();range.selectNodeContents(n);
                    const r=range.getBoundingClientRect();if(r.height)bottom=Math.max(bottom,r.bottom);
                }
                for(const el of root.querySelectorAll('*')){
                    const r=el.getBoundingClientRect(),s=getComputedStyle(el);
                    if((!r.width&&!r.height)||s.visibility==='hidden')continue;
                    if(el.matches('[data-band-empty]')||el instanceof SVGGeometryElement||ink(s.backgroundColor)||parseFloat(s.borderBottomWidth)>0&&ink(s.borderBottomColor))bottom=Math.max(bottom,r.bottom);
                }
                return bottom;
            };
            const bands=[...main.querySelectorAll('h2')].map((h2)=>{
                const head=h2.closest('header')??h2,section=h2.closest('section')??h2.parentElement;
                const act=section.querySelector('[data-band-empty] :is(a,button)');
                const body=section.querySelector('[data-band-body]');
                return {name:name(h2),head:box(head),section:box(section),
                    body:body&&{...box(body),min:parseFloat(getComputedStyle(body).minHeight)||0,ink:inkBottom(body)-body.getBoundingClientRect().top},
                    empties:section.querySelectorAll('[data-band-empty]').length,
                    action:act?(act.getAttribute('href')??'button'):null};
            });
            const card=(el)=>{const s=getComputedStyle(el);return {fill:ink(s.backgroundColor),edge:['Top','Right','Bottom','Left'].some((d)=>parseFloat(s['border'+d+'Width'])>0&&ink(s['border'+d+'Color']))}};
            for(const b of bands){const h2=[...main.querySelectorAll('h2')].find((x)=>name(x)===b.name);b.card=card(h2.closest('section')??h2.parentElement)}
            const readouts=[...main.querySelectorAll('[data-readout]')].map((el)=>({name:el.firstElementChild.textContent.trim(),head:box(el.firstElementChild),section:box(el),card:card(el)}));
            // An illustration tile: a filled, rounded square of 32px or more (the old centred empty-state block)
            const tiles=[...main.querySelectorAll('*')].filter((el)=>{const r=el.getBoundingClientRect(),s=getComputedStyle(el);
                return r.width>=32&&Math.abs(r.width-r.height)<2&&parseFloat(s.borderTopLeftRadius)>=10&&ink(s.backgroundColor)}).length;
            return {lines,bands,readouts,tiles,header:box(main.querySelector('header'))};
        })()`;
        // What an empty overview says: each band's body as its visible text leaves, the glyphs leading empty rows (an
        // action's arrow belongs to the action), zero totals beside band titles, dashes under readouts, drawn usage
        // charts and the marks in the risk band
        const measureQuiet = `(()=>{
            const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
            const shown=(el)=>el.getClientRects().length>0&&getComputedStyle(el).visibility!=='hidden';
            const leaves=(root)=>{const out=[];const w=document.createTreeWalker(root,NodeFilter.SHOW_TEXT);
                for(let n;(n=w.nextNode());){const s=n.textContent.trim();if(s&&shown(n.parentElement))out.push(s)}return out};
            const name=(h2)=>{const f=h2.firstChild;return ((f&&f.nodeType!==3?f.firstChild:f)?.textContent??'').trim()};
            const bodies={},zeroTotals=[];
            for(const h2 of main.querySelectorAll('[data-band-head] h2')){
                const section=h2.closest('section'),body=section.querySelector('[data-band-body]');
                bodies[name(h2)]=body?leaves(body):[];
                if(leaves(h2).slice(1).join('')==='0')zeroTotals.push(name(h2));
            }
            const risk=[...main.querySelectorAll('[data-band-head] h2')].find((h2)=>name(h2)==='Open Risks')?.closest('section')?.querySelector('[data-band-body]');
            return {bodies,zeroTotals,
                glyphs:[...main.querySelectorAll('[data-band-empty] svg')].filter((g)=>shown(g)&&!g.closest('a,button')).length,
                dashes:[...main.querySelectorAll('[data-readout] *')].filter((e)=>e.childElementCount===0&&shown(e)&&e.textContent.trim()==='—').length,
                charts:[...main.querySelectorAll('[role="img"][aria-label="tokens"]')].filter(shown).length,
                riskMarks:risk?[...risk.querySelectorAll('svg')].filter(shown).length:-1};
        })()`;
        const misses = [];
        const expect = (ok, message) => ok || misses.push(message);
        const near1 = (a, b) => Number.isFinite(a) && Number.isFinite(b) && Math.abs(a - b) <= 1;
        const EMPTY_BANDS = ["Latest Findings", "Token Usage", "Asset Surface"];
        const ALL_BANDS = ["Open Risks", ...EMPTY_BANDS];
        /** The top of a band's card: the card's own box (cards are filled surfaces, not outlines). */
        const ruleOf = (_m, b) => ({ y: b.section.top });
        /** Bands sitting side by side with another band or readout (sharing a top): only these keep a body minimum. */
        const paired = (m) => {
            const cells = [...m.bands, ...m.readouts];
            return new Set(
                m.bands
                    .filter((b) => cells.some((c) => c !== b && near1(c.section.top, b.section.top)))
                    .map((b) => b.name),
            );
        };
        const geometry = (label, m) => {
            const cells = [...m.bands, ...m.readouts];
            for (const want of ALL_BANDS)
                expect(
                    m.bands.some((b) => b.name === want),
                    `${label}: the ${want} band keeps its header`,
                );
            for (const b of cells) {
                const rule = ruleOf(m, b);
                expect(
                    near1(b.head.top - rule.y, 20),
                    `${label}: ${b.name} sits 20px inside its card's top (${Math.round(b.head.top - rule.y)}px)`,
                );
                expect(
                    b.card?.fill && !b.card.edge,
                    `${label}: ${b.name} is a filled card without a border (${JSON.stringify(b.card)})`,
                );
            }
            // The gap above every card: from the lowest card above it over the same columns, or from the page header
            const gaps = cells.map((c) => {
                const over = cells.filter(
                    (o) =>
                        o !== c &&
                        o.section.bottom <= c.section.top + 0.5 &&
                        o.section.right > c.section.left &&
                        o.section.left < c.section.right,
                );
                const top = over.length ? Math.max(...over.map((o) => o.section.bottom)) : m.header.bottom;
                return { gap: Math.round(c.section.top - top), want: over.length ? 16 : 32 };
            });
            expect(
                gaps.length > 0 && gaps.every((g) => near1(g.gap, g.want)),
                `${label}: cards sit 16px apart and the first row 32px under the page header (${gaps.map((g) => g.gap).join(", ")})`,
            );
            // Side by side: equal 16px gutters with nothing drawn in them
            const rows = Object.values(Object.groupBy(cells, (c) => Math.round(c.section.top))).filter(
                (r) => r.length > 1,
            );
            const gutters = [];
            for (const row of rows) {
                const sorted = row.toSorted((x, y) => x.section.left - y.section.left);
                for (const [i, b] of sorted.slice(1).entries()) {
                    const a = sorted[i];
                    const mid = (a.section.right + b.section.left) / 2;
                    gutters.push(Math.round(b.section.left - a.section.right));
                    expect(
                        !m.lines.some(
                            (l) =>
                                l.dir === "v" &&
                                Math.abs(l.x - mid) < (b.section.left - a.section.right) / 2 - 1 &&
                                l.y2 > b.section.top &&
                                l.y1 < b.section.bottom,
                        ),
                        `${label}: nothing is drawn in the gutter between ${a.name} and ${b.name}`,
                    );
                }
            }
            expect(
                gutters.every((g) => near1(g, 16)),
                `${label}: side-by-side cards share one 16px gutter (${gutters.join(", ")})`,
            );
            // No rule between the page header and the first row of cards (the cards' own edges are the only lines)
            const firstTop = Math.min(...cells.map((c) => c.section.top));
            const top = m.lines.filter(
                (l) => l.dir === "h" && l.y >= m.header.top && l.y < firstTop - 0.5 && l.x2 - l.x1 >= 100,
            ).length;
            expect(top === 0, `${label}: no rule between the page header and the first cards (found ${top})`);
            // Three band rows (40px each) of body under every header of bands side by side
            const side = paired(m);
            for (const b of m.bands.filter((x) => side.has(x.name)))
                expect(
                    b.section.bottom - b.head.bottom - 12 >= 119,
                    `${label}: ${b.name} keeps three rows of body beside its neighbour (${Math.round(b.section.bottom - b.head.bottom - 12)}px)`,
                );
        };
        // Same frames (grows false): every band and readout keeps its place and size. Growing (grows true): only downward,
        // no band or readout gets shorter, and each moves down by exactly what the rows above it grew (nothing above moves)
        const sameFrames = (label, from, to, grows) => {
            const cells = (m) => [...m.bands, ...m.readouts];
            const pairs = cells(from).map((b) => [b, cells(to).find((x) => x.name === b.name)]);
            const growth = new Map(pairs.map(([b, c]) => [b, c ? c.section.height - b.section.height : 0]));
            /** What the rows wholly above a band grew: per row (cells sharing a top), its tallest growth. */
            const grownAbove = (b) => {
                const rows = new Map();
                for (const [a] of pairs)
                    if (a.section.bottom <= b.section.top + 0.5) {
                        const row = Math.round(a.section.top);
                        rows.set(row, Math.max(rows.get(row) ?? 0, growth.get(a)));
                    }
                return [...rows.values()].reduce((sum, g) => sum + g, 0);
            };
            for (const [b, c] of pairs) {
                if (!c) {
                    misses.push(`${label}: ${b.name} is missing`);
                    continue;
                }
                if (from.bands.includes(b)) {
                    const rb = ruleOf(from, b);
                    const rc = ruleOf(to, c);
                    expect(
                        rb && rc && near1(b.head.top - rb.y, c.head.top - rc.y),
                        `${label}: ${b.name} keeps its header under its card's top edge`,
                    );
                }
                expect(
                    near1(b.section.left, c.section.left) && near1(b.section.width, c.section.width),
                    `${label}: ${b.name} keeps its column`,
                );
                const dh = Math.round(c.section.height - b.section.height);
                const dy = Math.round(c.section.top - b.section.top);
                const above = Math.round(grows ? grownAbove(b) : 0);
                expect(
                    grows ? dh >= -1 : near1(dh, 0),
                    `${label}: ${b.name} ${grows ? "never gets shorter" : "keeps its height"} (${dh >= 0 ? "+" : ""}${dh}px)`,
                );
                expect(
                    near1(dy, above),
                    `${label}: ${b.name} moves down by what grew above it (${above}px), moved ${dy}px`,
                );
            }
        };
        for (const [width, height, mobile] of [
            [1440, 900, false],
            [390, 844, true],
        ]) {
            const at = `overview at ${width}px`;
            await resize(width, height, mobile);
            fixture.empty = true;
            await open("/overview");
            await sleep(600);
            const empty = await evaluate(measureBands);
            geometry(`empty ${at}`, empty);
            for (const b of empty.bands) {
                const want = EMPTY_BANDS.includes(b.name) ? 1 : 0;
                expect(
                    b.empties === want,
                    `empty ${at}: ${b.name} holds ${want} quiet empty row(s), found ${b.empties}`,
                );
            }
            expect(empty.tiles === 0, `empty ${at}: no illustration tiles (found ${empty.tiles})`);
            // Restraint: a zero is said once (the readouts), an empty band says one sentence and at most one action,
            // empty rows carry no glyph (the closed eye means idle, not empty), an empty chart is not drawn, and the
            // risk band with nothing open is its muted 0 alone
            const quiet = await evaluate(measureQuiet);
            expect(quiet.glyphs === 0, `empty ${at}: empty rows carry no glyph (found ${quiet.glyphs})`);
            expect(
                quiet.zeroTotals.length === 0,
                `empty ${at}: no band title repeats a zero total (${quiet.zeroTotals.join(", ")})`,
            );
            expect(quiet.dashes === 0, `empty ${at}: zero readouts carry no dash (found ${quiet.dashes})`);
            expect(quiet.charts === 0, `empty ${at}: an empty usage chart is not drawn (found ${quiet.charts})`);
            expect(
                quiet.riskMarks === 0 && JSON.stringify(quiet.bodies["Open Risks"]) === '["0"]',
                `empty ${at}: Open Risks is its 0 alone (${JSON.stringify(quiet.bodies["Open Risks"])}, ${quiet.riskMarks} marks)`,
            );
            for (const band of EMPTY_BANDS) {
                const said = quiet.bodies[band] ?? [];
                expect(
                    said.length >= 1 && said.length <= 2,
                    `empty ${at}: ${band} says one sentence and at most one action (${JSON.stringify(said)})`,
                );
            }
            // An empty row's action is the next step for the data at hand: with no organizations, creating one (on the
            // latest findings only), and registering a host for the asset surface
            const actions = Object.fromEntries(empty.bands.map((b) => [b.name, b.action]));
            expect(
                actions["Latest Findings"] === "button" && actions["Asset Surface"] === "/hosts",
                `empty ${at}: each empty row offers the next step for no organizations (${JSON.stringify(actions)})`,
            );
            fixture.hold = true;
            await open("/overview");
            const loading = await evaluate(measureBands);
            fixture.hold = false;
            // Nothing is reserved: an empty body is its drawn content (the quiet row counts), or three rows while it sits
            // beside another band; stacked or alone it has no minimum. Loading draws the same frames (checked below).
            const side = paired(empty);
            for (const b of empty.bands) {
                const want = Math.max(side.has(b.name) ? 120 : 0, b.body?.ink ?? 0);
                expect(
                    b.body && b.body.height <= want + 2,
                    `empty ${at}: ${b.name}'s body holds nothing beyond ${side.has(b.name) ? "three rows or " : ""}its content (${b.body ? `${Math.round(b.body.height)}px for ${Math.round(want)}px` : "no body"})`,
                );
            }
            geometry(`loading ${at}`, loading);
            sameFrames(`loading → empty ${at}`, loading, empty, false);
            fixture.empty = false;
            await open("/overview");
            await wait(
                `!!document.querySelector('[data-main-surface] [data-list-line] a[href*="/findings/"]')`,
                "the overview's latest findings",
            );
            const full = await evaluate(measureBands);
            geometry(`full ${at}`, full);
            sameFrames(`empty → data ${at}`, empty, full, true);
            sameFrames(`loading → data ${at}`, loading, full, true);
        }
        await resize(1440, 900);
        assert.deepEqual(misses, [], "the overview's bands keep one rhythm, quiet empty rows and stable frames");
    }
    // A band head's title line holds the title and its readout; its controls sit at the band's right end, outside the title.
    {
        await open("/overview");
        await wait(`!!document.querySelector('[data-band-head] [aria-pressed]')`, "the token usage window switch");
        const heads = await evaluate(`[...document.querySelectorAll('[data-band-head]')]
            .filter((h)=>h.getClientRects().length>0&&h.querySelector('button'))
            .map((h)=>{
                const controls=[...h.querySelectorAll('button')];
                return {
                    band:h.querySelector('h2')?.textContent.trim().slice(0,24),
                    inTitle:controls.filter((b)=>b.closest('h2')).length,
                    gap:Math.round(h.getBoundingClientRect().right-Math.max(...controls.map((b)=>b.getBoundingClientRect().right))),
                };
            })`);
        assert.ok(heads.length > 0, "the overview has a band head with controls");
        for (const head of heads)
            assert.ok(
                head.inTitle === 0 && head.gap <= 1,
                `a band head's controls sit at the band's right end, outside the title: ${JSON.stringify(head)}`,
            );
        // Every window of the token usage asks the report in a form the server takes (hourly, or by day by default).
        for (const window of ["7d", "30d", "24h"]) {
            await evaluate(
                `[...document.querySelectorAll('[data-band-head] [aria-pressed]')].find((b)=>b.textContent==="${window}").click()`,
            );
            await wait(
                `document.querySelector('[data-band-head] [aria-pressed="true"]')?.textContent==="${window}"`,
                `the token usage window ${window}`,
            );
            await sleep(300);
        }
        assert.deepEqual(rejected, [], "the overview asks the usage report only in forms the server takes");
    }
}
