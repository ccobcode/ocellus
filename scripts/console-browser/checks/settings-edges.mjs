// - every settings page sits in one and the same column, centered under the top bar and narrower than a wide window, and
//   keeps that column's edges, on a desktop and on a phone: what scrolls under the page header spans the header's own
//   width, a section's control sits on its title's line and ends at the right edge, and so does the field of every
//   setting row; no control, an open provider's included, reaches past the column (a borderless button's padding may);
import assert from "node:assert/strict";
import { fixture } from "../fixtures/ocellus.mjs";

export default async function ({ evaluate, wait, open, resize }) {
    const uneven = [];
    fixture.teamModels = true;
    fixture.panes = true;
    fixture.developer = true;
    for (const [width, height, mobile] of [
        [1920, 1080, false],
        [1440, 900, false],
        [390, 844, true],
    ]) {
        await resize(width, height, mobile);
        const columns = new Set();
        for (const [section, ready] of [
            ["appearance", "[role=combobox]"],
            ["notifications", "[role=switch]"],
            ["shortcuts", "dl"],
            ["providers", "[data-model-priority]"],
            ["runtime", "form input"],
            ["sandbox", "form input"],
            ["mcp-servers", "p"],
            ["plugins", "[data-list-line]"],
            ["sessions", "[data-list-line]"],
            ["skills", "[data-panes]"],
            ["memories", "[data-panes]"],
            ["teams", "[data-panes]"],
            ["roles", "[data-panes]"],
            ["automators", "[data-list-line]"],
            ["failed-requests", "[data-list-line]"],
            ["bug-reports", "[data-page-header]"],
        ]) {
            await open(`/settings/${section}`);
            await wait(`!!document.querySelector('[data-main-surface] ${ready}')`, `the ${section} settings`);
            if (section === "providers") {
                await evaluate(`document.querySelector('[data-main-surface] [data-list-line-trigger]').click()`);
                await wait(
                    `!!document.querySelector('[data-main-surface] [data-list-line-content] input')`,
                    "its form",
                );
            }
            const got = await evaluate(`(()=>{
                const shown=(e)=>e.getClientRects().length>0;
                const header=[...document.querySelectorAll('[data-main-surface] [data-page-header]')].find(shown),page=header.parentElement;
                const inner=(e)=>{const r=e.getBoundingClientRect(),s=getComputedStyle(e),l=r.left+e.clientLeft;
                    return [l+parseFloat(s.paddingLeft),l+e.clientWidth-parseFloat(s.paddingRight)].map(Math.round)};
                const column=inner(header),scroll=[...page.children].filter((e)=>e!==header&&shown(e)).at(-1);
                const right=(e)=>Math.round(e.getBoundingClientRect().right),mid=(e)=>{const r=e.getBoundingClientRect();return (r.top+r.bottom)/2};
                const heads=[...scroll.querySelectorAll('[data-band-head]')].filter((h)=>shown(h)&&h.children.length>1);
                const main=document.querySelector('[data-main-surface]').getBoundingClientRect();
                return {column,content:inner(scroll),off:Math.round(main.right)-column[1]-(column[0]-Math.round(main.left)),spill:document.documentElement.scrollWidth>innerWidth,
                    heads:heads.filter((h)=>{const c=h.lastElementChild.lastElementChild,s=getComputedStyle(c);
                        return right(c)!==column[1]||s.borderRightWidth==='0px'||Math.abs(mid(h.firstElementChild)-mid(c))>1}).map((h)=>h.textContent),
                    fields:[...scroll.querySelectorAll('[data-setting-row]')].filter((r)=>right(r.lastElementChild)!==column[1]).map((r)=>r.textContent.slice(0,40)),
                    over:[...scroll.querySelectorAll('button,input,textarea')].filter((e)=>shown(e)&&right(e)>column[1]+8).map((e)=>e.textContent||e.ariaLabel),
                    rows:scroll.querySelectorAll('[data-setting-row]').length};
            })()`);
            columns.add(String(got.column));
            const rows = { appearance: 4, runtime: 16, sandbox: 5 }[section] ?? 0;
            if (
                String(got.content) !== String(got.column) ||
                Math.abs(got.off) > 1 ||
                got.spill ||
                got.heads.length ||
                got.fields.length ||
                got.over.length ||
                got.rows !== rows
            )
                uneven.push(`${section} at ${width}px: ${JSON.stringify(got)}`);
        }
        const [left, right] = [...columns][0].split(",");
        if (columns.size !== 1 || (!mobile && right - left > width - 200))
            uneven.push(`the columns at ${width}px: ${JSON.stringify([...columns])}`);
    }
    fixture.teamModels = false;
    fixture.panes = false;
    fixture.developer = false;
    await resize(1440, 900);
    assert.deepEqual(uneven, [], "every settings page sits in one centered column and keeps its edges");
}
