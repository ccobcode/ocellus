// Helpers the one-value-per-column checks share: where texts start on the main surface, whether values start on one
// line under a header of their own, and waiting for the main surface to show a text.

export const rows = "[data-table] tbody";

/** The alignment helpers of a check whose misses go to `expect`. */
export function alignment({ evaluate, wait }, expect) {
    /** Where each text starts inside `scope` on the main surface: its own text nodes, else (unless `exact`) the text nodes it
     * is part of. */
    const startsOf = (scope, texts, exact = false) =>
        evaluate(`(()=>{
                const main=[...document.querySelectorAll('[data-main-surface]')].find((e)=>e.getClientRects().length>0);
                const nodes=[...main.querySelectorAll(${JSON.stringify(scope)})].flatMap((root)=>{
                    const w=document.createTreeWalker(root,NodeFilter.SHOW_TEXT),out=[];
                    for(let n;(n=w.nextNode());) if(getComputedStyle(n.parentElement).visibility!=='hidden') out.push(n);
                    return out;
                });
                return ${JSON.stringify(texts)}.map((text)=>{
                    const own=nodes.filter((n)=>n.textContent.trim()===text);
                    return (own.length||${exact}?own:nodes.filter((n)=>n.textContent.includes(text))).map((n)=>{
                        const at=n.textContent.indexOf(text),r=document.createRange();
                        r.setStart(n,at);r.setEnd(n,at+text.length);
                        return Math.round(r.getBoundingClientRect().left);
                    });
                });
            })()`);
    /** The values start on one line; with a header, it heads their column, and `onHeader` puts them on its line. */
    const column = async (at, scope, texts, header, onHeader = false) => {
        const found = await startsOf(scope, texts);
        const lefts = found.flat();
        expect(
            found.every((l) => l.length > 0) && Math.max(...lefts) - Math.min(...lefts) <= 1,
            `${at}: ${JSON.stringify(texts)} start on one line (${JSON.stringify(found)})`,
        );
        if (!header) return;
        const [heads] = await startsOf("[data-table] thead", [header], true);
        expect(heads.length > 0, `${at}: "${header}" heads a column of its own`);
        if (onHeader && heads.length > 0)
            expect(
                heads.some((h) => Math.abs(h - lefts[0]) <= 1),
                `${at}: ${JSON.stringify(texts)} start on the line of "${header}" (${heads} vs ${lefts[0]})`,
            );
    };
    const show = (text, what) =>
        wait(
            `[...document.querySelectorAll('[data-main-surface]')].some((m)=>m.getClientRects().length>0&&m.innerText.includes(${JSON.stringify(text)}))`,
            what,
        );

    return { startsOf, column, show };
}
