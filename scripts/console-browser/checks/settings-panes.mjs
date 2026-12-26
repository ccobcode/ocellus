// - the settings sections with a list beside its detail (skills, memories, teams, roles) share one frame: the list's text
//   starts at the page title's edge, the detail's title, facts, tabs and body at one edge of their own, and what ends a
//   line of the detail (its actions, its rule, its body) ends at the page header's right edge, scrolled or not;
// - the detail's title sits on the first item's line, an item is a name and one line under it, and a single page of items
//   has no pagination;
// - picking an item shows it, a skill of a plugin opens without its name and description repeated in the body, and a search
//   with no match is one message over the whole section;
// - on a phone the detail follows the list and nothing spills;
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open, resize }) {
    const panes = `document.querySelector('[data-main-surface] [data-panes]')`;
    fixture.panes = true;
    fixture.developer = true;
    const probe = `(()=>{
        const px=(v)=>Math.round(v),uniq=(l)=>[...new Set(l)],box=(e)=>e.getBoundingClientRect(),shown=(e)=>e.getClientRects().length>0;
        const text=(e)=>{const w=document.createTreeWalker(e,NodeFilter.SHOW_TEXT);let n;while((n=w.nextNode()))if(n.textContent.trim()&&shown(n.parentElement)){const r=document.createRange();r.selectNodeContents(n);return r.getBoundingClientRect()}};
        const [list,detail]=${panes}.children,head=[...document.querySelectorAll('[data-main-surface] [data-page-header]')].find(shown),top=detail.querySelector('[data-pane-header]');
        const mid=(r)=>(r.top+r.bottom)/2,title=top.querySelector('h2'),rows=[...list.querySelectorAll('[data-list-line-row]')],after=top.nextElementSibling;
        const tabs=after.querySelector('[role=tablist]'),scroller=[after,...after.querySelectorAll('*')].find((e)=>e.className.includes?.('scroll-y'));
        const s=getComputedStyle(scroller),r=box(scroller),inner=r.left+scroller.clientWidth-parseFloat(s.paddingRight);
        const h=box(head),hs=getComputedStyle(head);
        return {rows:rows.length,page:px(text(head.querySelector('h1')).left),items:uniq(rows.map((e)=>px(text(e).left))),
            detail:uniq([title,top.querySelector('dt'),tabs,scroller].filter(Boolean).map((e)=>px(text(e).left))),
            right:px(h.right-parseFloat(hs.paddingRight)),ends:uniq([px(box(top.firstElementChild).right),px(box(top.querySelector('h2+div').lastElementChild).right),px(inner),...(tabs?[px(box(tabs.parentElement).right)]:[])]),
            level:Math.abs(mid(text(title))-mid(text(rows[0]))),heights:uniq(rows.map((e)=>px(box(e.querySelector('[data-list-line-head]')).height))),
            pages:!!list.querySelector('[data-pagination]'),below:box(detail).top>=box(list).bottom-1,spill:document.documentElement.scrollWidth-innerWidth};
    })()`;
    const settled = (n) =>
        `${panes}?.querySelectorAll('[data-list-line-row]').length===${n}&&!!${panes}.querySelector('[data-pane-header]')&&!${panes}.querySelector('.skeleton')`;
    const uneven = [];
    for (const [width, height, mobile] of [
        [1440, 900, false],
        [390, 844, true],
    ]) {
        await resize(width, height, mobile);
        for (const section of ["skills", "memories", "teams", "roles"]) {
            await open(`/settings/${section}`);
            await wait(settled(2), `the ${section} beside their detail`);
            const got = await evaluate(probe);
            if (
                got.items.length !== 1 ||
                got.items[0] !== got.page ||
                got.detail.length !== 1 ||
                got.ends.length !== 1 ||
                got.ends[0] !== got.right ||
                got.heights.length !== 1 ||
                got.pages ||
                got.spill > 0 ||
                got.below !== mobile ||
                (mobile ? got.detail[0] !== got.page : got.level > 1)
            )
                uneven.push(`${section} at ${width}px: ${JSON.stringify(got)}`);
        }
    }
    await resize(1440, 900);
    assert.deepEqual(uneven, [], "a list beside its detail keeps the page's edges");

    await open("/settings/skills?source=plugin");
    await wait(settled(1), "the plugins' skills");
    const detail = `${panes}.children[1]`;
    await wait(`${detail}.innerText.includes("Hand in what the evidence supports.")`, "the skill's text");
    assert.equal(
        await evaluate(`${detail}.innerText.split("How a role hands in its work").length-1`),
        1,
        "the skill's description is in its header only",
    );
    await open("/settings/skills");
    await wait(settled(2), "every skill");
    await evaluate(`${panes}.querySelectorAll('[data-list-line-trigger]')[1].click()`);
    await wait(`${detail}.querySelector('h2').textContent.includes("api-audit")`, "picking an item shows it");
    assert.deepEqual(
        await evaluate(
            `[...${panes}.querySelectorAll('[data-list-line-trigger]')].map((e)=>e.getAttribute("aria-current"))`,
        ),
        [null, "true"],
        "the picked item is the current one",
    );
    await open("/settings/skills?q=zzzz");
    await wait(
        `!${panes}&&document.querySelector('[data-main-surface]').innerText.includes("Clear")`,
        "a search with no match is one message",
    );
    fixture.panes = false;
    fixture.developer = false;
}
