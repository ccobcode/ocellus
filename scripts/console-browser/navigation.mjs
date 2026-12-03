// Helpers the page hierarchy checks share: the transition a navigation plays, a click on the visible match of a
// selector, an organization section's ledger, and the selectors they read.
import { setTimeout as sleep } from "node:timers/promises";
import { send } from "./chrome.mjs";

export const pill = `[...document.querySelectorAll("[data-main-surface] header button:has(.lucide-arrow-left)")].find((e)=>e.getClientRects().length>0)`;
export const windowTabs = `[...document.querySelectorAll('[data-window-titlebar] .window-tab')].map((e)=>e.textContent.trim())`;

// The transition types of each navigation: the console's own startViewTransition calls are recorded from the first
// script of every document on. window.__onTransition runs once right after the next call, before the browser runs
// that transition's update.
let recording = false;
export async function recordTransitions(sessionId) {
    if (recording) return;
    recording = true;
    await send(
        "Page.addScriptToEvaluateOnNewDocument",
        {
            source: `(()=>{const start=Document.prototype.startViewTransition;if(!start)return;window.__transitions=[];
                    Document.prototype.startViewTransition=function(arg){window.__transitions.push(arg&&typeof arg==="object"&&arg.types?[...arg.types]:[]);
                        const transition=start.call(this,arg),then=window.__onTransition;window.__onTransition=null;if(then)queueMicrotask(then);return transition}})()`,
        },
        sessionId,
    );
}

/** The navigation helpers of a check whose misses go to `expect`. */
export function navigation({ evaluate, wait }, expect) {
    // expected null: a switch between pages of one level, which plays no transition type
    const relation = async (what, act, arrived, expected) => {
        await evaluate(`(window.__transitions=[],0)`);
        await act();
        await wait(arrived, what);
        await sleep(400);
        const types = await evaluate(`window.__transitions`);
        const played =
            expected === null
                ? types.every((t) => t.length === 0)
                : JSON.stringify(types.at(-1)) === JSON.stringify([expected]);
        expect(played, `${what} plays ${expected ?? "no transition"} (got ${JSON.stringify(types)})`);
    };
    const click = (selector) => () =>
        evaluate(
            `[...document.querySelectorAll(${JSON.stringify(selector)})].find((e)=>e.getClientRects().length>0).click()`,
        );
    // The ledger fills the section down to its bottom and scrolls in its own box; the section itself does not scroll
    const orgLedger = (kind) =>
        evaluate(`(()=>{
                const pane=document.querySelector('[data-organization-tab]');
                const table=pane.querySelector('[data-table]');
                return {
                    heads:[...table.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                    orgs:table.querySelectorAll('[data-organization-cell]').length,
                    rows:[...new Set([...table.querySelectorAll('tbody a[href^="/organizations/101/${kind}/"]')].map((a)=>a.getAttribute('href')))].sort(),
                    boxed:Math.abs(pane.getBoundingClientRect().bottom-parseFloat(getComputedStyle(pane).paddingBottom)-table.getBoundingClientRect().bottom)<=1&&pane.scrollHeight<=pane.clientHeight+1,
                };
            })()`);
    return { relation, click, orgLedger };
}
