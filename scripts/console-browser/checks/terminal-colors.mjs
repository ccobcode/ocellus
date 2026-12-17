// - terminal colors: command output keeps its colors wherever the feed shows it (a tool's output, a notice, a reply's prose and
//   its code blocks), no escape sequence shows as text, and every color reads (4.5:1) in both themes.
import assert from "node:assert/strict";

export default async function ({ evaluate, wait, open, WS, feed, settle }) {
    await open(`${WS}/sessions/1018`);
    await wait(`${feed}?.textContent.includes("result")`, "the reply with colors");
    // Open every fold: the chain first, then the rows inside it
    for (let depth = 0; depth < 3; depth++) {
        await evaluate(`${feed}.querySelectorAll('button[aria-expanded="false"]').forEach((b)=>b.click())`);
        await settle();
    }
    await wait(`${feed}.textContent.includes("c107")`, "the command's output");

    const text = await evaluate(`${feed}.innerText`);
    assert.doesNotMatch(text, /\ufffd|\[[0-9;]*m(?!s)/, "no escape sequence shows as text");
    assert.equal(text.match(/\[2158ms\]/g)?.length, 2, "a duration in brackets is not a color");

    for (const theme of ["light", "ink"]) {
        await evaluate(
            `document.documentElement.dataset.theme=${JSON.stringify(theme)};document.documentElement.dataset.themeKind=${JSON.stringify(theme === "light" ? "light" : "dark")}`,
        );
        await settle();
        const seen = await evaluate(`(()=>{
            const ctx=document.createElement("canvas").getContext("2d",{willReadFrequently:true});
            const rgba=(c)=>{ctx.clearRect(0,0,1,1);ctx.fillStyle=c;ctx.fillRect(0,0,1,1);return [...ctx.getImageData(0,0,1,1).data]};
            const lum=(c)=>{const [r,g,b]=c.map((v)=>{v/=255;return v<=0.04045?v/12.92:((v+0.055)/1.055)**2.4});return 0.2126*r+0.7152*g+0.0722*b};
            const paper=(e)=>{for(;e;e=e.parentElement){const c=rgba(getComputedStyle(e).backgroundColor);if(c[3]===255)return c.slice(0,3)}return [255,255,255]};
            return [...${feed}.querySelectorAll('span[style*="--term-"]')].map((e)=>{
                const a=lum(rgba(getComputedStyle(e).color).slice(0,3)),b=lum(paper(e));
                return {text:e.textContent.trim(),ratio:Math.round((Math.max(a,b)+0.05)/(Math.min(a,b)+0.05)*100)/100};
            });
        })()`);
        const count = (word) => seen.filter((s) => s.text === word).length;
        assert.deepEqual(
            ["touch ~/.hushlogin", "https://a.test/x", '"result"', "c31", "c107"].map(count),
            [2, 1, 1, 1, 1],
            `${theme}: the output, the notice, the prose and the code block are colored`,
        );
        assert.deepEqual(
            seen.filter((s) => s.ratio < 4.5),
            [],
            `${theme}: every terminal color reads`,
        );
    }
}
