// Helpers the page hierarchy checks share: going somewhere by a link of the page, and an organization section's ledger.

/** The pages under one item of the sidebar, tabs of the top bar there. */
export const BLOCKS = {
    assets: ["networks", "hosts", "assets", "paths", "resources"],
    jobs: ["surveys", "probes", "exclusions"],
    rules: ["fingerprints", "probe-rules", "expkit"],
    infrastructure: ["nodes", "bridges", "browser-sessions", "docker"],
    system: ["usage", "settings"],
};

/** The navigation helpers of a check. */
export function navigation({ evaluate, wait }) {
    // Every way from page to page is a link: a step of the browser's history in the same document
    const go = async (what, act, arrived) => {
        await evaluate(`(window.__sameDocument=true,0)`);
        await act();
        await wait(`(${arrived})&&window.__sameDocument===true`, what);
    };
    const click = (selector) => () =>
        evaluate(
            `[...document.querySelectorAll(${JSON.stringify(selector)})].find((e)=>e.getClientRects().length>0).click()`,
        );
    // A page by the console's own links: its item of the sidebar, or its block's item and then its tab in the top bar
    const page = (href) => async () => {
        const block = Object.keys(BLOCKS).find((id) => BLOCKS[id].includes(href.split("/").at(-1)));
        if (!block) return click(`[data-left-sidebar] a[href="${href}"]`)();
        const tab = `[data-page-tabs] a[href="${href}"]`;
        if (!(await evaluate(`!!document.querySelector('${tab}')`))) {
            await click(`[data-left-sidebar] [data-nav-block="${block}"] a`)();
            await wait(`!!document.querySelector('${tab}')`, `the tab of ${href}`);
        }
        await click(tab)();
    };
    // A section of organization 101
    const section = (page_) =>
        go(
            `an organization's ${page_}`,
            page(`/organizations/101/${page_}`),
            `location.pathname==="/organizations/101/${page_}"&&!!document.querySelector('[data-organization-tab="${page_}"]')`,
        );
    // The ledger is as long as its rows and scrolls with the page: no box between it and the document scrolls down
    const orgLedger = (kind) =>
        evaluate(`(()=>{
                const table=document.querySelector('[data-organization-tab] [data-table]');
                let nested=0;
                for(let e=table;e&&e!==document.body;e=e.parentElement)
                    if(/auto|scroll/.test(getComputedStyle(e).overflowY)&&e.scrollHeight>e.clientHeight+1)nested++;
                return {
                    heads:[...table.querySelectorAll('thead th')].map((h)=>h.textContent.trim()),
                    orgs:table.querySelectorAll('[data-organization-cell]').length,
                    rows:[...new Set([...table.querySelectorAll('tbody a[href^="/organizations/101/${kind}/"]')].map((a)=>a.getAttribute('href')))].sort(),
                    nested,
                };
            })()`);
    return { go, click, page, section, orgLedger };
}
